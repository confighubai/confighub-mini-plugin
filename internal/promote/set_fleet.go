package promote

import (
	"fmt"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// allPairs says every word is KEY=VALUE, as several settings set together
// are. A function's arguments never all are: its name comes first.
func allPairs(list []string) bool {
	for _, a := range list {
		if k, _, ok := strings.Cut(a, "="); !ok || k == "" || strings.ContainsAny(k, " /") {
			return false
		}
	}
	return true
}

// pairsRequest is cub mini set with several KEY=VALUE, once the copy it is
// for has been found.
type pairsRequest struct {
	component, space                 string
	pairs                            []string
	variants                         []made
	listed                           []map[string]any
	toolchains                       []string
	reason, unit, variant, changeset string
	dry, fleet, propose              bool
}

// setPairs sets several settings with one reason: each is set and kept as
// cub mini set sets one, recorded with that reason, and a copy behind an
// approval that follows the base is asked for all of them in one change
// order, so its owner approves them together.
func setPairs(cub string, c cubclient.Client, r pairsRequest) error {
	if r.unit == "" && len(r.listed) > 1 {
		var names []string
		for _, l := range r.listed {
			names = append(names, cubclient.String(object(l, "Unit"), "Slug"))
		}
		sort.Strings(names)
		return fmt.Errorf("%s has %s (%s); say which file the settings are in with --unit", r.space, words.Count(len(r.listed), "settings file"), strings.Join(names, ", "))
	}
	for _, t := range r.toolchains {
		if !strings.HasPrefix(t, "AppConfig/") {
			return fmt.Errorf("KEY=VALUE is for settings files; %s holds %s", r.space, t)
		}
	}
	one := func(pair string) []string {
		a := []string{r.component, pair, "--change-desc", r.reason}
		for _, f := range [][2]string{{"--unit", r.unit}, {"--variant", r.variant}, {"--changeset", r.changeset}} {
			if f[1] != "" {
				a = append(a, f[0], f[1])
			}
		}
		if r.dry {
			a = append(a, "--dry-run")
		}
		return a
	}
	if wf, err := approvalWorkflow(c, r.space); err == nil && wf != "" {
		// Each is proposed as cub mini set proposes one for a gated copy.
		for _, p := range r.pairs {
			if err := set(cub, one(p), r.propose); err != nil {
				return err
			}
		}
		return nil
	}
	gates, unitSlug, before, err := gatesFor(c, r.component, r.space, r.variants, r.listed, r.unit, r.propose, true)
	if err != nil {
		return err
	}
	if unitSlug == "" {
		unitSlug = firstOf(r.unit, cubclient.String(object(r.listed[0], "Unit"), "Slug"))
	}
	if before == nil {
		if before, _, err = unitValues(c, r.space, unitSlug); err != nil {
			return err
		}
	}
	for _, p := range r.pairs {
		if err := set(cub, one(p), false); err != nil {
			return err
		}
	}
	if r.dry {
		if r.fleet {
			sayWouldCarry(c, r.component, r.listed)
		}
		return nil
	}
	after, _, err := unitValues(c, r.space, unitSlug)
	if err != nil {
		return err
	}
	var kvs []keyValue
	for _, p := range r.pairs {
		k, v, _ := strings.Cut(p, "=")
		if before[k] != v && after[k] == v {
			kvs = append(kvs, keyValue{k, v})
		}
	}
	if len(kvs) == 0 {
		sayNothingCarried(r.fleet)
		return nil
	}
	asked, err := proposeSet(c, r.component, gates, unitSlug, kvs, before, r.reason)
	if err != nil {
		return err
	}
	if r.fleet {
		return carrySetting(c, r.component, r.variants, r.listed, r.reason, asked)
	}
	return nil
}

func sayNothingCarried(fleet bool) {
	if fleet {
		fmt.Println("Nothing changed in the base, so nothing was carried on.")
	}
}

// sayWouldCarry is what --fleet would carry, said by --dry-run.
func sayWouldCarry(c cubclient.Client, component string, listed []map[string]any) {
	var others []string
	for _, l := range listed {
		for _, app := range appsFollowing(c, cubclient.String(object(l, "Unit"), "UnitID")) {
			if app != component {
				others = append(others, app)
			}
		}
	}
	sort.Strings(others)
	others = dedupe(others)
	fmt.Printf("With --fleet, %s-staging would take it at once", component)
	if len(others) > 0 {
		fmt.Printf(", and so would the staging of each app made from %s: %s", component, strings.Join(others, ", "))
	}
	fmt.Println(". Each production would get a change order that waits for its owner's approval.")
}

// carrySetting carries a change just made in an app's base on at once: each
// of the app's own copies that waits for no approval, such as staging, takes
// it now, and each app made from this one takes it by the same upgrade as
// cub mini upgrade --fleet, its staging now and its production as a change
// order behind its owner's approval, and so does each app made from one of
// those. asked is the app's own copies behind an
// approval that cub mini set has asked for already.
func carrySetting(c cubclient.Client, component string, variants []made, listed []map[string]any, reason string, asked []waits) error {
	var units []string
	for _, l := range listed {
		units = append(units, "'"+cubclient.String(object(l, "Unit"), "Slug")+"'")
	}
	var took []string
	for _, v := range variants {
		if wf, err := approvalWorkflow(c, v.Slug); err != nil || wf != "" {
			continue
		}
		if _, err := c.Run("unit", "update", "--patch", "--space", v.Slug, "--where", "Slug IN ("+strings.Join(units, ", ")+")", "--upgrade", "--change-desc", reason); err != nil {
			return fmt.Errorf("the base has the change, and %s could not take it: %w. cub mini promote %s takes it", v.Slug, hubError(err), v.Slug)
		}
		took = append(took, v.Slug)
	}
	if len(took) > 0 {
		fmt.Printf("%s took it now.\n", strings.Join(took, ", "))
	}
	all := append([]waits{}, asked...)
	for _, l := range listed {
		got, err := upgradePattern(c, component+"-base/"+cubclient.String(object(l, "Unit"), "Slug"), reason, false, true, carry{on: true})
		if err == nil {
			got, err = carryOnward(c, got, reason, nil)
		}
		all = append(all, got.asked...)
		if err != nil {
			return fmt.Errorf("the base has the change, and carrying it on to the apps made from %s stopped: %w", component, err)
		}
	}
	sayApprove(c, all)
	return nil
}
