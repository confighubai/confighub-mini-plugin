package promote

import (
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Rollback is cub mini rollback: what a change order changed on a variant,
// taken back, and nothing else. The hub's own demote restores the variant to
// before the change order, which also takes away whatever was changed there
// after it, such as a fix made the next day. This sets back only the values the
// change order's promotion changed, and only where the variant still has the
// value it brought; a value changed since is kept, and named. The values are
// set back without being kept as the variant's own, so the next release still
// reaches it, and the change order is given up with the reason.
func Rollback(cub string, args []string) error {
	flags := words.NewFlags("rollback")
	order := flags.String("change-order", "", "the change order to take back, as BASE/NAME")
	reason := flags.String("reason", "", "why; recorded with each value set back, and on the change order (required)")
	descAlias := flags.String("change-desc", "", "")
	dry := flags.Bool("dry-run", false, "say what would be set back and kept, and change nothing")
	upload := flags.String("upload", "", "undo one upload that still waits, as BASE/NAME: its values set back in the base and in each copy that took them, and the change order given up")
	var pos []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		pos, rest = append(pos, rest[0]), rest[1:]
	}
	if err := applyReasonAlias(reason, descAlias, "--reason", "--change-desc"); err != nil {
		return err
	}
	if *upload != "" {
		return rollbackUpload(cub, pos, *upload, *reason, *dry)
	}
	if *order == "" && len(pos) == 1 && !strings.Contains(pos[0], "/") && (strings.TrimSpace(*reason) != "" || *dry) {
		// An app named alone: its production copy, and the change that came
		// to it last by a change order, which only an approval brings there.
		c, err := hubClient(cub)
		if err != nil {
			return err
		}
		live := pos[0] + "-live"
		last, err := lastOrderInto(c, live)
		if err != nil {
			return err
		}
		fmt.Printf("The last change approved into %s is %s.\n", live, last)
		pos[0], *order = live, last
	}
	base, name, ok := strings.Cut(*order, "/")
	switch {
	case len(pos) != 1 || !ok || name == "":
		return fmt.Errorf("say which app, or which variant and which change order: cub mini rollback APP --reason WHY, or cub mini rollback SPACE --change-order BASE/NAME --reason WHY")
	case strings.TrimSpace(*reason) == "" && !*dry:
		return fmt.Errorf("say why, so that whoever reads it later knows: --reason \"...\"")
	}
	space := pos[0]
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return err
	}
	type step struct {
		unit, toolchain string
		v               journal.Value
	}
	var back, kept, left []string
	var steps []step
	found := false
	for _, r := range units {
		u := object(r, "Unit")
		slug, toolchain := cubclient.String(u, "Slug"), cubclient.String(u, "ToolchainType")
		revs, err := rows(c, "revision", "list", slug, "--space", space, "--change-order", base+"/"+name)
		if err != nil || len(revs) == 0 {
			continue
		}
		first, last := 0, 0
		for _, rv := range revs {
			n := int(number(object(rv, "Revision"), "RevisionNum"))
			if first == 0 || n < first {
				first = n
			}
			if n > last {
				last = n
			}
		}
		if first < 2 {
			continue
		}
		found = true
		file := settingsFileFor(slug, toolchain)
		if file == "" {
			left = append(left, fmt.Sprintf("%s (%s: cub variant demote takes it back whole)", slug, toolchain))
			continue
		}
		before, err1 := c.Run("revision", "data", slug, strconv.Itoa(first-1), "--space", space)
		after, err2 := c.Run("revision", "data", slug, strconv.Itoa(last), "--space", space)
		now, err3 := c.Run("unit", "data", "--space", space, slug)
		if err1 != nil || err2 != nil || err3 != nil {
			return fmt.Errorf("%s/%s could not be read as it was: %v", space, slug, firstErr(err1, err2, err3))
		}
		b, _ := journal.Flat(file, before)
		a, _ := journal.Flat(file, after)
		n, _ := journal.Flat(file, now)
		for _, v := range journal.Compare(b, a) {
			if strings.HasPrefix(v.Path, "configHub.") {
				continue
			}
			switch {
			case v.Old == "":
				left = append(left, fmt.Sprintf("%s: %s, which it added", slug, v.Path))
			case n[v.Path] != v.New:
				kept = append(kept, fmt.Sprintf("%s: %s is %s now, changed after it", slug, v.Path, orEmpty(n[v.Path])))
			default:
				back = append(back, fmt.Sprintf("%s: %s %s → %s", slug, v.Path, v.New, v.Old))
				steps = append(steps, step{slug, toolchain, v})
			}
		}
	}
	if !found {
		return fmt.Errorf("%s has nothing from change order %s/%s: it was not promoted there", space, base, name)
	}
	sort.Strings(back)
	sort.Strings(kept)
	say := func(head string, lines []string) {
		if len(lines) == 0 {
			return
		}
		fmt.Println(head)
		for _, l := range lines {
			fmt.Printf("  %s\n", l)
		}
	}
	// A copy behind an approval takes a rollback as it takes any change: the
	// values go back in the base, and a change order waits for the person, so
	// that production changes only once a person approves that revision.
	workflow, werr := approvalWorkflow(c, space)
	if werr != nil {
		return fmt.Errorf("nothing was set back: whether %s takes a change only with a person's yes could not be read: %v", space, werr)
	}
	if workflow != "" && strings.HasSuffix(base, "-file-proposals") && strings.TrimSuffix(base, "-file-proposals")+"-live" == space {
		restore := map[string]string{}
		for _, st := range steps {
			if st.toolchain != "AppConfig/Env" {
				left = append(left, fmt.Sprintf("%s: %s, which is not a settings file a proposal for production's own values can hold", st.unit, st.v.Path))
				continue
			}
			restore[st.v.Path] = st.v.Old
		}
		return rollbackFileOrder(c, space, base, name, strings.TrimSpace(*reason), restore, kept, left, *dry)
	}
	if workflow != "" {
		var bsteps []baseStep
		for _, st := range steps {
			bsteps = append(bsteps, baseStep{unit: st.unit, toolchain: st.toolchain, path: st.v.Path, from: st.v.New, to: st.v.Old})
		}
		return rollbackByOrder(c, space, base, name, workflow, strings.TrimSpace(*reason), bsteps, kept, left, *dry)
	}
	if *dry {
		say(fmt.Sprintf("Would set back on %s:", space), back)
	} else {
		desc := fmt.Sprintf("Rolled back %s/%s: %s", base, name, strings.TrimSpace(*reason))
		for _, s := range steps {
			fn := "set-string-path"
			if s.toolchain != "AppConfig/Env" {
				if s.v.Old == "true" || s.v.Old == "false" {
					fn = "set-bool-path"
				} else if _, err := strconv.ParseInt(s.v.Old, 10, 64); err == nil {
					fn = "set-int-path"
				}
			}
			// Not kept as the variant's own: the next release still reaches it.
			if _, err := c.Run("function", "set", "--space", space, "--unit", s.unit, "--toolchain", s.toolchain, "--change-desc", desc,
				"--", fn, "*", s.v.Path, s.v.Old); err != nil {
				return fmt.Errorf("setting %s back on %s/%s: %w", s.v.Path, space, s.unit, hubError(err))
			}
		}
		say(fmt.Sprintf("Set back on %s, each with the reason:", space), back)
	}
	say("Kept, changed after it:", kept)
	say("Not taken back:", left)
	if len(back) == 0 && len(left) == 0 {
		fmt.Printf("Nothing to set back: %s has none of the values %s/%s brought.\n", space, base, name)
	}
	if *dry {
		return nil
	}
	if out, err := c.Run("changeorder", "get", name, "--space", base, "-o", "json"); err == nil && !strings.Contains(string(out), `"Aborted"`) {
		if _, err := c.Run("changeorder", "update", name, "--space", base, "--aborted-reason", strings.TrimSpace(*reason)); err == nil {
			fmt.Printf("Change order %s/%s given up: %s\n", base, name, strings.TrimSpace(*reason))
		}
	}
	fmt.Printf("How %s came to be what it is now: cub mini receipts %s\n", space, space)
	return nil
}

// lastOrderInto is the change order, as BASE/NAME, that brought live its
// newest revision to come by a change order: each Unit's newest such
// revision, as the hub records the order on it. Where the Units' newest
// differ, or a revision names more than one order, it does not choose, and
// says which to name.
func lastOrderInto(c cubclient.Client, live string) (string, error) {
	units, err := rows(c, "unit", "list", "--space", live)
	if err != nil {
		return "", fmt.Errorf("%s could not be read: %v", live, hubError(err))
	}
	found := map[string]bool{}
	for _, r := range units {
		slug := cubclient.String(unwrapped(r, "Unit"), "Slug")
		revs, err := rows(c, "revision", "list", slug, "--space", live)
		if err != nil {
			return "", fmt.Errorf("%s/%s's revisions could not be read: %v", live, slug, hubError(err))
		}
		newest, ids := 0, []string(nil)
		for _, rv := range revs {
			rev := unwrapped(rv, "Revision")
			n := int(number(rev, "RevisionNum"))
			if o := keys(rev["ChangeOrders"]); len(o) > 0 && n > newest {
				newest, ids = n, o
			}
		}
		for _, id := range ids {
			found[id] = true
		}
	}
	if len(found) == 0 {
		return "", fmt.Errorf("nothing came to %s by a change order, so there is no approved change to roll back. Nothing was changed", live)
	}
	orders, err := rows(c, "changeorder", "list")
	if err != nil {
		return "", err
	}
	var named []string
	for _, r := range orders {
		co := unwrapped(r, "ChangeOrder")
		if found[cubclient.String(co, "ChangeOrderID")] {
			named = append(named, cubclient.String(co, "SpaceSlug")+"/"+cubclient.String(co, "Slug"))
		}
	}
	sort.Strings(named)
	switch {
	case len(found) > 1:
		return "", fmt.Errorf("the last changes approved into %s are more than one, and it is not guessed which to roll back. Nothing was changed. Name one: cub mini rollback %s --change-order BASE/NAME --reason WHY, where BASE/NAME is one of %s", live, live, strings.Join(named, ", "))
	case len(named) == 0:
		return "", fmt.Errorf("the change order that last came to %s is one this hub no longer lists. Nothing was changed", live)
	}
	return named[0], nil
}

// baseStep is one value a rollback sets back: in which Unit, from the value
// the change order brought to what it replaced.
type baseStep struct {
	unit, toolchain, path, from, to string
}

// rollbackByOrder takes back, on a copy behind an approval, what a change
// order brought it: each value is set back in the base, where it is still
// what the order brought, and a change order asks for the base to reach the
// copy, as an upload asks. The copy does not change until the person
// approves that order.
func rollbackByOrder(c cubclient.Client, space, base, name, workflow, reason string, steps []baseStep, kept, left []string, dry bool) error {
	component := strings.TrimSuffix(base, "-base")
	desc := fmt.Sprintf("Roll back %s/%s on %s: %s", base, name, space, reason)
	var lines, said []string
	var wrote []uploadWrite
	reads := map[string]map[string]string{}
	for _, st := range steps {
		held, ok := reads[st.unit]
		if !ok {
			values, _, err := unitValues(c, base, st.unit)
			if err != nil {
				return err
			}
			held, reads[st.unit] = values, values
		}
		now, has := held[st.path]
		switch {
		case has && now == st.to:
			// The base has the old value already: the order brings it.
		case !has || now != st.from:
			left = append(left, fmt.Sprintf("%s: %s is %s in %s, changed after the change order, so a change order would not bring %s back", st.unit, st.path, orEmpty(now), base, st.to))
			continue
		case !dry:
			fn := "set-string-path"
			if st.toolchain != "AppConfig/Env" {
				if st.to == "true" || st.to == "false" {
					fn = "set-bool-path"
				} else if _, err := strconv.ParseInt(st.to, 10, 64); err == nil {
					fn = "set-int-path"
				}
			}
			if _, err := c.Run("function", "set", "--space", base, "--unit", st.unit, "--toolchain", st.toolchain, "--change-desc", desc,
				"--", fn, "*", st.path, st.to); err != nil {
				return fmt.Errorf("setting %s back in %s/%s: %w", st.path, base, st.unit, hubError(err))
			}
			wrote = append(wrote, uploadWrite{space: base, unit: st.unit, path: st.path, from: st.from, to: st.to})
		}
		lines = append(lines, proposalLine(st.unit, proposed{path: st.path, from: st.from, to: st.to}))
		said = append(said, fmt.Sprintf("%s: %s → %s", st.path, st.from, st.to))
	}
	show := func(head string, l []string) {
		if len(l) == 0 {
			return
		}
		fmt.Println(head)
		for _, x := range l {
			fmt.Printf("  %s\n", x)
		}
	}
	show("Kept, changed after it:", kept)
	show("Not taken back:", left)
	if len(lines) == 0 {
		fmt.Printf("Nothing to set back: %s has none of the values %s/%s brought where a change order could bring them back. %s did not change.\n", space, base, name, copyWord(component, space))
		return nil
	}
	if dry {
		fmt.Printf("Without --dry-run, this sets back in the shared settings (%s), with the reason, and asks for it to reach %s:\n  %s\n", base, space, strings.Join(said, "\n  "))
		fmt.Printf("%s would keep its current settings until you approve the change.\n\nNothing has been changed.\n", copyWord(component, space))
		return nil
	}
	fmt.Printf("Set back in the shared settings (%s), with the reason: %s\n  %s\n", base, reason, strings.Join(said, "\n  "))
	if _, err := proposeUpload(c, component, space, workflow, desc, lines, "", wrote); err != nil {
		return fmt.Errorf("%v. The shared settings (%s) hold the values set back above, and %s did not change; staging takes them at its next promotion", err, base, space)
	}
	return nil
}

// rollbackFileOrder takes back a change to production's own values, which
// came by a file proposal (cub mini upload of production's own file, or cub
// mini set --variant live): those values are production's alone, so no
// shared settings hold them to set back. The values it replaced are proposed
// for production's own again, as a file proposal of their own, which waits
// for the person. Nothing is written anywhere else first, so a proposal that
// cannot be made leaves nothing behind.
func rollbackFileOrder(c cubclient.Client, space, base, name, reason string, restore map[string]string, kept, left []string, dry bool) error {
	app := strings.TrimSuffix(space, "-live")
	show := func(head string, l []string) {
		if len(l) == 0 {
			return
		}
		fmt.Println(head)
		for _, x := range l {
			fmt.Printf("  %s\n", x)
		}
	}
	show("Kept, changed after it:", kept)
	show("Not taken back:", left)
	if len(restore) == 0 {
		fmt.Printf("Nothing to set back: production has none of the values %s/%s brought. Production did not change.\n", base, name)
		return nil
	}
	now, _, err := unitValues(c, space, "app")
	if err != nil {
		return err
	}
	var said []string
	for _, k := range sortedKeys(restore) {
		said = append(said, fmt.Sprintf("%s: %s → %s", k, orEmpty(now[k]), restore[k]))
	}
	if dry {
		fmt.Printf("Without --dry-run, this proposes production's own values as they were before %s/%s, with the reason, as a change that waits for you:\n  %s\n\nNothing has been changed.\n", base, name, strings.Join(said, "\n  "))
		return nil
	}
	desc := fmt.Sprintf("Roll back %s/%s on %s: %s", base, name, space, reason)
	order, err := ProposeFileSettings(c, app, restore, desc)
	if err != nil {
		if order != "" {
			return fmt.Errorf("the rollback was not proposed in full: %v. Production did not change. Refuse the half-made proposal with: %s mini refuse %s --reason \"Not made in full\"", hubError(err), personCub(), order)
		}
		return fmt.Errorf("the rollback could not be proposed: %v. Nothing was set back, and production did not change", hubError(err))
	}
	if order == "" {
		fmt.Printf("Nothing to set back: production holds the values %s/%s replaced already.\n", base, name)
		return nil
	}
	fmt.Printf("Proposed to set back production's own values, with the reason: %s\n  %s\n", reason, strings.Join(said, "\n  "))
	fmt.Printf("\nProduction keeps its current settings until you approve this change. To see the change and approve it:\n  %s mini approve %s\n", personCub(), order)
	return nil
}

// settingsFileFor is a name the record reads a settings Unit's values by, for
// its toolchain, or "" for one it does not.
func settingsFileFor(unit, toolchain string) string {
	switch toolchain {
	case "AppConfig/Env":
		return unit + ".env"
	case "AppConfig/TOML":
		return unit + ".toml"
	case "AppConfig/YAML":
		return unit + ".yaml"
	case "AppConfig/JSON":
		return unit + ".json"
	case "AppConfig/Properties":
		return unit + ".properties"
	case "AppConfig/INI":
		return unit + ".ini"
	}
	return ""
}

func number(m map[string]any, key string) float64 {
	f, _ := m[key].(float64)
	return f
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// rollbackUpload undoes one upload that still waits for approval, in one step.
// An upload sets its values in the base and, at once, in each copy that takes
// a change without waiting, then asks for the rest with a change order, which
// records each value it wrote and what that value replaced. This sets back
// each of those, where it is still what the upload wrote, to what it
// replaced, without keeping it as the copy's own, so that nothing pins it;
// and gives the order up with the reason. A value changed since is kept and
// named, as is a value the upload wrote as a copy's own, which stays the
// copy's: a copy that kept its own value never took the upload's.
func rollbackUpload(cub string, pos []string, upload, reason string, dry bool) error {
	base, name, ok := strings.Cut(upload, "/")
	switch {
	case len(pos) != 1 || !ok || name == "":
		return fmt.Errorf("say which app and which upload: cub mini rollback APP --upload BASE/NAME --reason WHY")
	case strings.TrimSpace(reason) == "" && !dry:
		return fmt.Errorf("say why, so that whoever reads it later knows: --reason \"...\"")
	}
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	waiting, _, err := gatherWaiting(c)
	if err != nil {
		return err
	}
	var order *waitingOrder
	for i := range waiting {
		if waiting[i].base == base && waiting[i].name == name {
			order = &waiting[i]
		}
	}
	if order == nil {
		return fmt.Errorf("%s waits for no one: it was approved or closed already. To take back what it changed in a copy: cub mini rollback SPACE --change-order %s --reason WHY", upload, upload)
	}
	if len(order.proposes) == 0 {
		return fmt.Errorf("%s is not an upload: it does not say what it proposes, so its values cannot be set back", upload)
	}
	if !order.recorded {
		return fmt.Errorf("%s does not record what it wrote in each copy, so it cannot be undone in one step without guessing. Nothing was changed. Give it up with %s mini refuse %s --reason WHY, and set each value back with cub mini set", upload, personCub(), upload)
	}
	desc := fmt.Sprintf("Undid upload %s: %s", upload, strings.TrimSpace(reason))
	var back, kept, left []string
	type read struct {
		toolchain string
		values    map[string]string
	}
	reads := map[string]read{}
	for _, w := range order.wrote {
		switch {
		case w.own:
			left = append(left, fmt.Sprintf("%s: %s=%s in %s, which the upload set as that copy's own, from its own file; it stays the copy's", w.unit, w.path, w.to, w.space))
			continue
		case resourceOf(w.path) != "":
			left = append(left, fmt.Sprintf("%s: %s in %s, a field of a resource; set it back with cub mini set", w.unit, w.path, w.space))
			continue
		case w.added:
			left = append(left, fmt.Sprintf("%s: %s in %s, which it added", w.unit, w.path, w.space))
			continue
		}
		key := w.space + "/" + w.unit
		r, ok := reads[key]
		if !ok {
			values, toolchain, err := unitValues(c, w.space, w.unit)
			if err != nil {
				return err
			}
			r = read{toolchain, values}
			reads[key] = r
		}
		cur, has := r.values[w.path]
		switch {
		case !has || cur != w.to:
			kept = append(kept, fmt.Sprintf("%s: %s is %s in %s, which is not what the upload wrote (%s)", w.unit, w.path, orEmpty(cur), w.space, w.to))
		case dry:
			back = append(back, fmt.Sprintf("%s: %s %s → %s in %s", w.unit, w.path, w.to, w.from, w.space))
		default:
			fn := "set-string-path"
			if structured([]string{r.toolchain}) {
				if w.from == "true" || w.from == "false" {
					fn = "set-bool-path"
				} else if _, err := strconv.ParseInt(w.from, 10, 64); err == nil {
					fn = "set-int-path"
				}
			}
			if _, err := c.Run("function", "set", "--space", w.space, "--unit", w.unit, "--toolchain", r.toolchain, "--change-desc", desc, "--", fn, "*", w.path, w.from); err != nil {
				return fmt.Errorf("setting %s back in %s: %w", w.path, w.space, hubError(err))
			}
			back = append(back, fmt.Sprintf("%s: %s %s → %s in %s", w.unit, w.path, w.to, w.from, w.space))
		}
	}
	say := func(head string, lines []string) {
		if len(lines) > 0 {
			fmt.Println(head)
			for _, l := range lines {
				fmt.Printf("  %s\n", l)
			}
		}
	}
	if dry {
		say("Would set back:", back)
	} else {
		say("Set back, each with the reason:", back)
	}
	say("Kept, changed after it:", kept)
	say("Not taken back:", left)
	if dry {
		return nil
	}
	if _, err := c.Run("changeorder", "update", name, "--space", base, "--aborted-reason", strings.TrimSpace(reason)); err != nil {
		return fmt.Errorf("the values are set back, but giving up %s failed: %w", upload, hubError(err))
	}
	fmt.Printf("Change order %s given up: %s\n", upload, strings.TrimSpace(reason))
	return nil
}

// unitValues is one Unit's values as the hub holds them, read as its own
// toolchain reads them, and that toolchain.
func unitValues(c cubclient.Client, space, unit string) (map[string]string, string, error) {
	u, err := c.Object("Unit", "unit", "get", "--space", space, unit)
	if err != nil {
		return nil, "", fmt.Errorf("%s/%s could not be read: %v", space, unit, hubError(err))
	}
	toolchain := cubclient.String(u, "ToolchainType")
	data, err := c.Run("unit", "data", unit, "--space", space)
	if err != nil {
		return nil, "", fmt.Errorf("%s/%s could not be read: %v", space, unit, hubError(err))
	}
	if !strings.HasPrefix(toolchain, "AppConfig/") {
		values, _ := journal.Flat(unit+".yaml", data)
		return values, toolchain, nil
	}
	return settingsValues(toolchain, unit, data), toolchain, nil
}
