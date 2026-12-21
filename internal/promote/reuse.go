package promote

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// upgradeFromStarter is cub mini upgrade APP: an app takes its starter's
// newest approved version in one command. The pattern its base follows is
// caught up first, exactly as adopting the app again would do it; then every
// app made from that pattern takes it, staging at once and production as a
// change order that waits for each app's owner. The pattern is shared, so the
// version reaches each of those apps, not only the one named, and that is
// said.
func upgradeFromStarter(c cubclient.Client, app, reason string, dry bool) error {
	_, err := takeStarter(c, app, reason, dry, nil)
	return err
}

// takeStarter is upgradeFromStarter. leave names the apps, by base Space, that
// the person may not change: they are left out and said to wait for their
// owners. It returns what it carried, so that a caller can say it.
func takeStarter(c cubclient.Client, app, reason string, dry bool, leave map[string]bool) (upgraded, error) {
	var done upgraded
	named, version, ok := starter.Connected(c, app)
	if !ok {
		fmt.Printf("%s was not made from a starter, so it has no starter version to take. Nothing was changed. A change to the pattern it follows reaches it by cub mini upgrade SPACE/UNIT --change-desc WHY.\n", app)
		return done, nil
	}
	all, err := approvedStarters(c)
	if err != nil {
		return done, err
	}
	m := starterNamed(all, named)
	if m == nil {
		return done, fmt.Errorf("%s was made from the starter %s, which neither this hub nor %s holds an approved version of; nothing was changed", app, named, startersSetting)
	}
	if m.Wires.Delivery.Controller != "" {
		// Such a starter's defaults are annotations on the app's resources,
		// which only the app's folder says the whole of.
		fmt.Printf("%s holds manifests, and its starter %s sets annotations on them, which adopt writes from the app's folder: cub mini adopt DIR --name %s. Nothing was changed.\n", app, named, app)
		return done, nil
	}
	plan := &starter.Plan{Starter: m}
	if order := starter.ConnectedOrder(c, app); order != nil {
		for name := range order {
			if b := starterNamed(all, name); name != named && b != nil {
				plan.Under = &starter.Plan{Starter: b}
			}
		}
	}
	upstream := starter.Upstream(m)
	ps, pu, _ := strings.Cut(upstream, "/")
	p, err := c.Object("Unit", "unit", "get", "--space", ps, pu)
	if err != nil {
		return done, fmt.Errorf("%s has no pattern %s to take its starter from: %w", app, upstream, hubError(err))
	}
	base, follows := baseFollowing(c, app, cubclient.String(p, "UnitID"))
	if !follows {
		fmt.Printf("%s's base does not follow %s, the pattern of its starter %s, so it takes no version of it. Nothing was changed.\n", app, upstream, named)
		return done, nil
	}
	behind := func(s *starter.Manifest, had int) bool {
		if s.Hub == nil {
			return s.Version > had
		}
		t, err := starter.CatchUp(c, s, starter.Upstream(s), true)
		return err == nil && t.From < s.Version
	}
	patternBehind := behind(m, version)
	if plan.Under != nil {
		patternBehind = patternBehind || behind(plan.Under.Starter, starter.ConnectedOrder(c, app)[plan.Under.Starter.Starter])
	}
	appBehind := cubclient.Number(base, "UpstreamRevisionNum") < cubclient.Number(p, "HeadRevisionNum")
	if !patternBehind && !appBehind {
		fmt.Printf("%s holds the starter %s, version %d, the newest approved, and has taken all of %s. Nothing was changed.\n", app, named, m.Version, upstream)
		return done, nil
	}
	if reason == "" {
		reason = fmt.Sprintf("Take the starter %s, version %d", named, m.Version)
	}
	others := appsFollowing(c, cubclient.String(p, "UnitID"))
	if version < m.Version {
		fmt.Printf("%s was made from the starter %s, version %d; the newest approved is version %d.\n", app, named, version, m.Version)
	} else {
		fmt.Printf("%s is on the starter %s, version %d, and has not taken all of %s yet.\n", app, named, m.Version, upstream)
	}
	if len(others) > 1 {
		fmt.Printf("%s is shared: every app made from it takes this, not only %s: %s.\n", upstream, app, strings.Join(others, ", "))
	}
	if dry {
		if patternBehind {
			if plan.Under != nil {
				if err := catchUp(c, plan.Under.Starter, true); err != nil {
					return done, err
				}
			}
			if err := catchUp(c, m, true); err != nil {
				return done, err
			}
		}
		fmt.Println("Each one's staging would take it at once, and each one's production would get a change order that waits for its owner's approval.")
		fmt.Println("With --dry-run nothing was changed.")
		return done, nil
	}
	if patternBehind {
		if _, err := connectAgain(c, plan, app, named, version, false, true); err != nil {
			return done, err
		}
	}
	var patterns []string
	if plan.Under != nil {
		patterns = append(patterns, starter.Upstream(plan.Under.Starter))
	}
	for _, target := range append(patterns, upstream) {
		got, err := upgradePattern(c, target, reason, false, true, carry{on: true, leave: leave})
		if err == nil {
			got, err = carryOnward(c, got, reason, leave)
		}
		done.staged, done.asked = append(done.staged, got.staged...), append(done.asked, got.asked...)
		if err != nil {
			return done, fmt.Errorf("%s holds version %d of %s now, and carrying it on to the apps stopped: %w. Run cub mini upgrade %s again to finish", upstream, m.Version, named, err, app)
		}
	}
	sayApprove(c, done.asked)
	return done, nil
}

// carryOnward carries a change the apps in got took on to each app made from
// one of them, with cub mini adopt --pattern, and on from those, the same way:
// staging at once, production behind its owner's approval.
func carryOnward(c cubclient.Client, got upgraded, reason string, leave map[string]bool) (upgraded, error) {
	seen := map[string]bool{}
	queue := append([]string{}, got.staged...)
	for len(queue) > 0 {
		app := queue[0]
		queue = queue[1:]
		if seen[app] {
			continue
		}
		seen[app] = true
		u, err := c.Object("Unit", "unit", "get", "--space", app+"-base", "app")
		if err != nil {
			continue
		}
		followers := appsFollowing(c, cubclient.String(u, "UnitID"))
		if len(followers) == 0 || len(followers) == 1 && followers[0] == app {
			continue
		}
		more, err := upgradePattern(c, app+"-base/app", reason, false, true, carry{on: true, leave: leave})
		got.staged, got.asked = append(got.staged, more.staged...), append(got.asked, more.asked...)
		if err != nil {
			return got, err
		}
		queue = append(queue, more.staged...)
	}
	return got, nil
}

// sayApprove gives the approve line for each change order that now waits for
// its owner: by the copy it is for, or by its own name where an earlier order
// for that copy waits too, since the copy alone would then name more than one.
func sayApprove(c cubclient.Client, asked []waits) {
	if len(asked) == 0 {
		return
	}
	sort.Slice(asked, func(i, j int) bool { return asked[i].space+asked[i].order < asked[j].space+asked[j].order })
	open := openOrdersFor(c)
	fmt.Println("Production takes it only once its owner approves. To read and approve each:")
	for _, w := range asked {
		name := w.space
		if open[w.space] > 1 {
			name = w.order
		}
		fmt.Printf("  %s mini approve %s\n", personCub(), name)
	}
	// One answer can cover them where they are the same change, which a
	// person learns here, at the moment several wait.
	if len(asked) > 1 {
		fmt.Printf("Or answer once for all %d, in a terminal of your own: %s mini approve\n", len(asked), personCub())
	}
}

// openOrdersFor counts the change orders still open for each Space.
func openOrdersFor(c cubclient.Client) map[string]int {
	out := map[string]int{}
	slugs := map[string]string{}
	if spaces, err := rows(c, "space", "list"); err == nil {
		for _, r := range spaces {
			sp := object(r, "Space")
			slugs[cubclient.String(sp, "SpaceID")] = cubclient.String(sp, "Slug")
		}
	}
	orders, err := rows(c, "changeorder", "list")
	if err != nil {
		return out
	}
	for _, r := range orders {
		co := object(r, "ChangeOrder")
		if co == nil {
			co = r
		}
		if state := cubclient.String(co, "State"); state != "New" && state != "InProgress" {
			continue
		}
		ids, _ := co["InScopeSpaceIDs"].([]any)
		for _, id := range ids {
			if s, ok := id.(string); ok && slugs[s] != "" {
				out[slugs[s]]++
			}
		}
	}
	return out
}

// approvedStarters is every starter adopt would choose from with no folder:
// the hub's approved versions, then a folder CUB_MINI_STARTERS names, or the
// package's own, for a name the hub holds no version of. A variable, so that
// a test can give the starters without a hub's records of their approval.
var approvedStarters = readApprovedStarters

func readApprovedStarters(c cubclient.Client) ([]*starter.Manifest, error) {
	setting := os.Getenv(startersSetting)
	folder, fromPackage := setting, false
	if setting == "" || setting == startersOnValue {
		folder, fromPackage = packageStarters(), true
	}
	var files []*starter.Manifest
	if folder != "" {
		files, _ = starter.LoadDir(folder)
	}
	var hub []*starter.Manifest
	if state, err := starter.ReadHub(c); err == nil {
		var aerr error
		if hub, _, aerr = state.Accepted(); aerr != nil {
			return nil, aerr
		}
	}
	combine := starter.Combine
	if fromPackage {
		combine = starter.CombinePackage
	}
	all, _, err := combine(hub, files)
	return all, err
}

func starterNamed(all []*starter.Manifest, name string) *starter.Manifest {
	for _, m := range all {
		if m.Starter == name {
			return m
		}
	}
	return nil
}

// baseFollowing is the Unit of an app's base that follows the given Unit.
func baseFollowing(c cubclient.Client, app, upstreamID string) (map[string]any, bool) {
	found, err := rows(c, "unit", "list", "--space", app+"-base")
	if err != nil {
		return nil, false
	}
	for _, r := range found {
		u := object(r, "Unit")
		if cubclient.String(u, "UpstreamUnitID") == upstreamID {
			return u, true
		}
	}
	return nil, false
}

// appsFollowing is the apps whose base follows a Unit, by name, sorted.
func appsFollowing(c cubclient.Client, unitID string) []string {
	found, err := rows(c, "unit", "list", "--space", "*", "--where", "UpstreamUnitID = '"+unitID+"'")
	if err != nil {
		return nil
	}
	slugs := map[string]string{}
	if spaces, err := rows(c, "space", "list"); err == nil {
		for _, r := range spaces {
			sp := object(r, "Space")
			slugs[cubclient.String(sp, "SpaceID")] = cubclient.String(sp, "Slug")
		}
	}
	var out []string
	for _, r := range found {
		if app, ok := strings.CutSuffix(slugs[cubclient.String(object(r, "Unit"), "SpaceID")], "-base"); ok {
			out = append(out, app)
		}
	}
	sort.Strings(out)
	return dedupe(out)
}
