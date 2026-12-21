package promote

import (
	"fmt"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// protectedPaths is what a Unit keeps as its own: the paths a later version
// of what it is made from does not overwrite.
func protectedPaths(c cubclient.Client, space, unit string) (map[string]bool, error) {
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return nil, hubError(err)
	}
	u, err := c.Object("Unit", "unit", "get", "--space", space, unit)
	if err != nil {
		return nil, hubError(err)
	}
	return unitProtectedPaths(c, cubclient.String(sp, "SpaceID"), space, cubclient.String(u, "UnitID"), unit, u)
}

// lagLines are the settings a copy follows from the base and holds
// differently, one line a value as a change order carries it: what the copy
// would take if it were promoted now. A value the copy keeps as its own is
// left out, since a promotion keeps it too. Only settings files are read; a
// Kubernetes resource's fields are not.
func lagLines(c cubclient.Client, component, space string) ([]string, error) {
	base := component + "-base"
	units, err := rows(c, "unit", "list", "--space", base)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, r := range units {
		u := object(r, "Unit")
		slug := cubclient.String(u, "Slug")
		if !strings.HasPrefix(cubclient.String(u, "ToolchainType"), "AppConfig/") {
			continue
		}
		want, _, err := unitValues(c, base, slug)
		if err != nil {
			return nil, err
		}
		have, _, err := unitValues(c, space, slug)
		if err != nil {
			continue
		}
		own, err := protectedPaths(c, space, slug)
		if err != nil {
			return nil, err
		}
		for _, k := range sortedKeys(want) {
			if v, ok := have[k]; (ok && v == want[k]) || own[k] {
				continue
			}
			lines = append(lines, proposalLine(slug, proposed{path: k, from: have[k], to: want[k]}))
		}
	}
	return lines, nil
}

// orderWaitsFor says a change order in the base is still on its way to a
// copy: approving it takes the copy to what the base holds then, so a copy
// behind the base with one waiting is not left behind.
func orderWaitsFor(c cubclient.Client, base, space string) (bool, error) {
	sp, err := c.Object("Space", "space", "get", space)
	if err != nil {
		return false, hubError(err)
	}
	id := cubclient.String(sp, "SpaceID")
	orders, err := rows(c, "changeorder", "list", "--space", base)
	if err != nil {
		return false, err
	}
	for _, r := range orders {
		co := object(r, "ChangeOrder")
		if co == nil {
			co = r
		}
		if s := cubclient.String(co, "State"); s != "New" && s != "InProgress" {
			continue
		}
		for _, v := range list(co, "InScopeSpaceIDs") {
			if text(v) == id {
				return true, nil
			}
		}
	}
	return false, nil
}

// behind is a copy behind an approval that follows values of the base it
// does not have yet, with nothing asking for them.
type behind struct {
	space, workflow string
	lines           []string
}

// behindBase lists an app's copies behind an approval that lag the base
// with no change order on its way to them, whatever put the base ahead:
// a plain cub write, or a change whose order was refused.
func behindBase(c cubclient.Client, component string) ([]behind, error) {
	_, variants, err := componentSpaces(c, component)
	if err != nil {
		return nil, err
	}
	heads := map[string]int{}
	if units, err := rows(c, "unit", "list", "--space", component+"-base"); err == nil {
		for _, r := range units {
			u := object(r, "Unit")
			heads[cubclient.String(u, "Slug")] = cubclient.Number(u, "HeadRevisionNum")
		}
	}
	var out []behind
	for _, v := range variants {
		if !takesLess(c, v.Slug, heads) {
			continue
		}
		wf, err := approvalWorkflow(c, v.Slug)
		if err != nil || wf == "" {
			continue
		}
		if waits, err := orderWaitsFor(c, component+"-base", v.Slug); err != nil || waits {
			continue
		}
		lines, err := lagLines(c, component, v.Slug)
		if err != nil {
			return nil, err
		}
		if len(lines) > 0 {
			out = append(out, behind{space: v.Slug, workflow: wf, lines: lines})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].space < out[j].space })
	return out, nil
}

// behindSaid is one copy left behind the base, said plainly, with the one
// command that asks for it.
func behindSaid(component string, b behind) string {
	var plain []string
	for _, l := range b.lines {
		plain = append(plain, plainLine(maskedLine(l)))
	}
	return fmt.Sprintf("%s is behind the shared settings (%s-base), and no change asks for it:\n  %s\nTo propose it, which waits for the person's approval: cub mini promote %s\n",
		copyWord(component, b.space), component, strings.Join(plain, "\n  "), b.space)
}

// proposeBehind asks for each copy behind an approval that lags the base,
// with a change order that carries what it would take, as an upload asks.
func proposeBehind(c cubclient.Client, component, reason string, dry bool) (int, error) {
	// What a copy lags by is looked for besides what was asked: a key that
	// cannot read it is not stopped by that, and nothing is proposed.
	list, err := behindBase(c, component)
	if err != nil {
		return 0, nil
	}
	for _, b := range list {
		var plain []string
		for _, l := range b.lines {
			plain = append(plain, plainLine(maskedLine(l)))
		}
		fmt.Printf("%s is behind the shared settings (%s-base), and no change asked for it:\n  %s\n", copyWord(component, b.space), component, strings.Join(plain, "\n  "))
		if dry {
			fmt.Printf("Without --dry-run, this asks for it with a change order that waits for the person's approval.\n")
			continue
		}
		if reason == "" {
			reason = "Bring " + b.space + " to the shared settings it follows"
		}
		if _, err := proposeUpload(c, component, b.space, b.workflow, reason, b.lines, "", nil); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// promoteGated is cub mini promote of a copy behind an approval with no
// change order named: it asks for what the copy lags the base by, and says
// so when an order is already on its way or there is nothing to ask for.
func promoteGated(c cubclient.Client, component, space, reason string, dry bool) error {
	wf, err := approvalWorkflow(c, space)
	if err != nil {
		return err
	}
	// Nothing is promoted here, so a promotion asked for is refused, with
	// what to do; only proposing what the copy lags by is not.
	if waits, err := orderWaitsFor(c, component+"-base", space); err != nil {
		return err
	} else if waits {
		return fmt.Errorf("nothing was promoted: %s takes a change only once approved, and a change order is already on its way to it; approving it brings what the shared settings hold then. cub mini waiting shows it", space)
	}
	lines, err := lagLines(c, component, space)
	if err != nil {
		return err
	}
	if len(lines) == 0 {
		if !baseIsSettings(c, component) {
			// What a copy of Kubernetes resources lags by is not read here.
			return fmt.Errorf("%s takes a change only once approved: ask with a change order under workflows/%s", space, wf)
		}
		fmt.Printf("%s has what the shared settings give it, apart from what it keeps as its own; nothing to propose.\n", copyWord(component, space))
		return nil
	}
	b := behind{space: space, workflow: wf, lines: lines}
	var plain []string
	for _, l := range lines {
		plain = append(plain, plainLine(maskedLine(l)))
	}
	fmt.Printf("%s takes a change only once a person approves it. It would take from the shared settings (%s-base):\n  %s\n", copyWord(component, space), component, strings.Join(plain, "\n  "))
	if dry {
		fmt.Println("Without --dry-run, this asks for it with a change order that waits for the person's approval.\n\nNothing has been changed.")
		return nil
	}
	if reason == "" {
		reason = "Bring " + space + " to the shared settings it follows"
	}
	_, err = proposeUpload(c, component, b.space, b.workflow, reason, b.lines, "", nil)
	return err
}

// behindIn is what waiting says of the apps it shows: each copy behind an
// approval left behind the base with nothing asking for it.
func behindIn(c cubclient.Client, spaces []map[string]any, only string) string {
	var out strings.Builder
	var apps []string
	for _, sp := range spaces {
		slug := cubclient.String(sp, "Slug")
		if strings.HasSuffix(slug, "-base") && cubclient.String(sp, "ComponentID") != "" {
			if app := strings.TrimSuffix(slug, "-base"); only == "" || app == only {
				apps = append(apps, app)
			}
		}
	}
	sort.Strings(apps)
	for _, app := range apps {
		list, err := behindBase(c, app)
		if err != nil {
			continue
		}
		for _, b := range list {
			out.WriteString(behindSaid(app, b))
		}
	}
	return out.String()
}

// baseIsSettings says every Unit of an app's base is a settings file, the
// kind lagLines reads.
func baseIsSettings(c cubclient.Client, component string) bool {
	units, err := rows(c, "unit", "list", "--space", component+"-base")
	if err != nil || len(units) == 0 {
		return false
	}
	for _, r := range units {
		if !strings.HasPrefix(cubclient.String(object(r, "Unit"), "ToolchainType"), "AppConfig/") {
			return false
		}
	}
	return true
}

// takesLess says a copy has not yet taken some revision of the base: one of
// its Units was last made from an earlier revision than the base's head. One
// that has taken them all cannot lag, and is not read further, so that
// waiting stays quick on a hub of many apps.
func takesLess(c cubclient.Client, space string, heads map[string]int) bool {
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return true
	}
	for _, r := range units {
		u := object(r, "Unit")
		if head, ok := heads[cubclient.String(u, "Slug")]; ok && cubclient.Number(u, "UpstreamRevisionNum") < head {
			return true
		}
	}
	return false
}
