package promote

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// tryPrefix is what a try's variant name starts with, so that tries can be
// told from the copies the app runs.
const tryPrefix = "try-"

var tryName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

func ValidTryName(name string) bool { return tryName.MatchString(name) }

// PrepareTry ensures an isolated copy exists before the owner's setup grants
// the new proposer access to the app's open copies.
func PrepareTry(cub, app, name string) error {
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	tries, err := listTries(c, app)
	if err != nil {
		return err
	}
	for _, copy := range tries {
		if copy.Name == name {
			return nil
		}
	}
	return makeTry(c, app, name, "staging", false)
}

// Try is "cub mini try APP NAME": a copy of an app's staging, or of its live
// with --from live, of its own, made in seconds for one try, and the two ways
// out of it. The copy, APP-try-NAME, is a variant of the copy it was made from,
// so cub mini set --variant try-NAME changes it and nothing else. With --keep,
// what it holds differently goes where a change goes: set in the base with
// the reason, taken by staging now, and waiting for live's approval; then the
// copy is removed. With --drop, the copy is removed, and what it held is said.
// Staging and live are not touched by making, changing or dropping a try.
// Every step is an ordinary cub command.
func Try(cub string, args []string) error {
	flags := words.NewFlags("try")
	from := flags.String("from", "staging", "the copy to start from: staging, or live")
	at := savedSelectorFlag(flags, "at")
	keep := flags.Bool("keep", false, "what the copy holds differently goes to staging now and waits for live's approval; the copy is removed")
	drop := flags.Bool("drop", false, "remove the copy, saying what it held")
	reason := flags.String("change-desc", "", "why, recorded with each value kept; required with --keep")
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
	switch {
	case len(pos) != 2:
		return fmt.Errorf("say which app and what to call the try: cub mini try APP NAME [--from staging|live] [--keep --change-desc WHY | --drop]")
	case *at != "" && (*from != "live" || *keep || *drop):
		return fmt.Errorf("use --at only to make a new try with --from live")
	case !ValidTryName(pos[1]):
		return fmt.Errorf("%q cannot name a try: use lowercase letters, digits and dashes, starting with a letter", pos[1])
	case *keep && *drop:
		return fmt.Errorf("--keep or --drop, not both")
	case *keep && strings.TrimSpace(*reason) == "":
		return fmt.Errorf("say why it is kept, so that whoever reads it later knows: --change-desc \"...\"")
	}
	app, name := pos[0], pos[1]
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	tries, err := listTries(c, app)
	if err != nil {
		return err
	}
	space := app + "-" + tryPrefix + name
	var found *tryCopy
	for i := range tries {
		if tries[i].Slug == space {
			found = &tries[i]
		}
	}
	switch {
	case *keep:
		if found == nil {
			return fmt.Errorf("%s has no try named %s; cub mini tries %s lists them", app, name, app)
		}
		return keepTry(cub, c, app, *found, strings.TrimSpace(*reason))
	case *drop:
		if found == nil {
			return fmt.Errorf("%s has no try named %s; cub mini tries %s lists them", app, name, app)
		}
		return dropTry(c, *found)
	case found != nil:
		return fmt.Errorf("%s exists already, made from %s %s. cub mini tries %s shows what it holds; cub mini try %s %s --drop removes it", space, found.From, ago(time.Since(found.Made)), app, app, name)
	}
	if *at != "" {
		return makeSavedTry(c, app, name, *at)
	}
	return makeTry(c, app, name, *from, true)
}

// Tries is "cub mini tries APP": each try of the app, how old it is, what it
// was made from and what it holds differently.
func Tries(cub string, args []string) error {
	flags := words.NewFlags("tries")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	if len(flags.Args()) != 1 {
		return fmt.Errorf("say which app: cub mini tries APP")
	}
	app := flags.Args()[0]
	c, err := hubClient(cub)
	if err != nil {
		return err
	}
	tries, err := listTries(c, app)
	if err != nil {
		return err
	}
	if len(tries) == 0 {
		fmt.Printf("%s has no tries. cub mini try %s NAME makes one, a copy of staging of its own.\n", app, app)
		return nil
	}
	count := "1 try"
	if len(tries) != 1 {
		count = fmt.Sprintf("%d tries", len(tries))
	}
	fmt.Printf("%s has %s:\n", app, count)
	for _, t := range tries {
		diffs, err := tryDiffs(c, t)
		if err != nil {
			return err
		}
		fmt.Printf("  %-30s from %s, %s; holds %s\n", t.Slug, t.From, ago(time.Since(t.Made)), heldLine(diffs, t.From))
	}
	fmt.Printf("Keep one: cub mini try %s NAME --keep --change-desc WHY. Drop one: cub mini try %s NAME --drop.\n", app, app)
	return nil
}

// A tryCopy is one try: its Space, its name, the copy it was made from and
// when it was made.
type tryCopy struct {
	Slug, Name, From string
	Made             time.Time
}

// listTries finds the app's tries: the Spaces of its Component whose variant
// name starts with try-, with the copy each was made from.
func listTries(c cubclient.Client, app string) ([]tryCopy, error) {
	listed, baseID, err := ownSpaces(c, app)
	if err != nil {
		return nil, err
	}
	if baseID == "" {
		return nil, fmt.Errorf("%s is not an app here: there is no %s-base", app, app)
	}
	slugs := map[string]string{}
	for _, r := range listed {
		sp := object(r, "Space")
		slugs[cubclient.String(sp, "SpaceID")] = cubclient.String(sp, "Slug")
	}
	var out []tryCopy
	for _, r := range listed {
		sp := object(r, "Space")
		variant := cubclient.String(object(sp, "Labels"), "Variant")
		if !strings.HasPrefix(variant, tryPrefix) || !strings.HasPrefix(cubclient.String(sp, "Slug"), app+"-") {
			continue
		}
		made, _ := time.Parse(time.RFC3339Nano, cubclient.String(sp, "CreatedAt"))
		out = append(out, tryCopy{
			Slug: cubclient.String(sp, "Slug"),
			Name: strings.TrimPrefix(variant, tryPrefix),
			From: slugs[cubclient.String(object(sp, "Annotations"), "UpstreamSpaceID")],
			Made: made,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Made.After(out[j].Made) })
	return out, nil
}

// makeTry makes the copy, and says how to change it and the two ways out.
// The time it took is printed: the copy exists in seconds, which is the point.
func makeTry(c cubclient.Client, app, name, from string, explain bool) error {
	if from != "staging" && from != "live" {
		return fmt.Errorf("--from is staging or live")
	}
	if settingsFormat(c, app) == "kustomize" {
		return fmt.Errorf("%s holds manifests, adopted from a Kustomize repository, which a try does not take yet; cub variant create %s%s %s-%s makes a copy of its own", app, tryPrefix, name, app, from)
	}
	source := app + "-" + from
	if _, err := c.Run("space", "get", source); err != nil {
		return fmt.Errorf("%s has no %s copy to try from", app, from)
	}
	started := time.Now()
	if _, err := c.Run("variant", "create", tryPrefix+name, source); err != nil {
		return fmt.Errorf("could not make a copy of %s: %v", source, hubError(err))
	}
	took := time.Since(started)
	space := app + "-" + tryPrefix + name
	if !explain {
		return nil
	}
	journal.CountFlow("M28")
	fmt.Printf("Made %s from %s in %.1f s: a copy of its own, holding what %s holds now.\n", space, source, took.Seconds(), from)
	fmt.Printf("  Change it:  cub mini set %s KEY=VALUE --variant %s%s --change-desc WHY\n", app, tryPrefix, name)
	fmt.Printf("  See it:     cub mini tries %s, what differs; cub mini copies %s --to DIR, each copy as a file\n", app, app)
	fmt.Printf("  Keep it:    cub mini try %s %s --keep --change-desc WHY   (staging now; live once you approve)\n", app, name)
	fmt.Printf("  Drop it:    cub mini try %s %s --drop\n", app, name)
	fmt.Printf("Nothing of it reaches staging or live until you keep it.\n")
	return nil
}

// A tryChange is one value a try holds differently from the copy it was made
// from. Was is empty for a value the try added; Now is empty for one it took out.
type tryChange struct {
	Key, Was, Now string
	// Unit is the Unit that holds it, in the try or, for a value taken out, in the source.
	Unit string
}

// tryDiffs is what the try holds differently from the copy it was made from, now.
func tryDiffs(c cubclient.Client, t tryCopy) ([]tryChange, error) {
	mine, err := heldIn(c, t.Slug)
	if err != nil {
		return nil, err
	}
	theirs, err := heldIn(c, t.From)
	if err != nil {
		return nil, err
	}
	return diffHeld(mine.values, theirs.values), nil
}

// diffHeld compares what a try holds with what its source holds, by path,
// leaving out the hub's own lines.
func diffHeld(mine, theirs map[string]held) []tryChange {
	var out []tryChange
	seen := map[string]bool{}
	for k, m := range mine {
		seen[k] = true
		if strings.HasPrefix(k, "configHub.") {
			continue
		}
		t, ok := theirs[k]
		switch {
		case !ok:
			out = append(out, tryChange{Key: k, Now: m.value, Unit: m.unit})
		case t.value != m.value:
			out = append(out, tryChange{Key: k, Was: t.value, Now: m.value, Unit: m.unit})
		}
	}
	for k, t := range theirs {
		if !seen[k] && !strings.HasPrefix(k, "configHub.") {
			out = append(out, tryChange{Key: k, Was: t.value, Unit: t.unit})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// heldLine says what a try holds differently from its source, in one line.
func heldLine(diffs []tryChange, from string) string {
	if len(diffs) == 0 {
		return "nothing " + from + " does not"
	}
	var parts []string
	for _, d := range diffs {
		switch {
		case d.Was == "":
			parts = append(parts, fmt.Sprintf("%s=%s, which %s does not have", d.Key, d.Now, from))
		case d.Now == "":
			parts = append(parts, fmt.Sprintf("no %s, where %s has %s", d.Key, from, d.Was))
		default:
			parts = append(parts, fmt.Sprintf("%s=%s where %s has %s", d.Key, d.Now, from, d.Was))
		}
	}
	return strings.Join(parts, ", ")
}

// dropTry removes the copy and says what it held: once it is gone, the hub
// has no record of it, so this line is the record.
func dropTry(c cubclient.Client, t tryCopy) error {
	diffs, err := tryDiffs(c, t)
	if err != nil {
		return err
	}
	if _, err := c.Run("variant", "delete", t.Slug); err != nil {
		return fmt.Errorf("could not remove %s: %v", t.Slug, hubError(err))
	}
	fmt.Printf("Dropped %s, made from %s %s. It held %s.\n", t.Slug, t.From, ago(time.Since(t.Made)), heldLine(diffs, t.From))
	fmt.Printf("Staging and live are as they were.\n")
	return nil
}

// keepTry takes what the try holds differently where a change to the app
// goes, as cub mini copies --from takes an edit: staging's own now, and the
// base's with a change order that waits for live's approval; then the try is
// removed. A value the try took out, or a field of a resource, cannot be set
// that way and is named.
func keepTry(cub string, c cubclient.Client, app string, t tryCopy, reason string) error {
	diffs, err := tryDiffs(c, t)
	if err != nil {
		return err
	}
	if len(diffs) == 0 {
		fmt.Printf("Nothing to keep: %s holds what %s holds. cub mini try %s %s --drop removes it.\n", t.Slug, t.From, app, t.Name)
		return nil
	}
	var kept, left, lines []string
	var wrote []uploadWrite
	_, hasStaging := c.Run("space", "get", app+"-staging")
	for _, d := range diffs {
		switch {
		case d.Now == "":
			left = append(left, fmt.Sprintf("%s, taken out in the copy; cub mini set does not take a value out", d.Key))
			continue
		case resourceOf(d.Key) != "":
			left = append(left, fmt.Sprintf("%s, a field of a resource; set it with cub mini set %s FUNCTION ARG... --variant base --change-desc WHY", d.Key, app))
			continue
		}
		variants := []string{"base"}
		if hasStaging == nil {
			variants = append(variants, "staging")
		}
		for _, v := range variants {
			before, _, _ := unitValues(c, app+"-"+v, d.Unit)
			if err := setOnly(cub, []string{app, d.Key + "=" + d.Now, "--variant", v, "--unit", d.Unit, "--change-desc", reason}); err != nil &&
				!strings.Contains(err.Error(), "breaks the rules") {
				return fmt.Errorf("the hub did not take %s for %s-%s: %w", d.Key, app, v, err)
			}
			had, ok := before[d.Key]
			wrote = append(wrote, uploadWrite{space: app + "-" + v, unit: d.Unit, path: d.Key, from: had, added: !ok, to: d.Now, own: v != "base"})
		}
		kept = append(kept, d.Key+"="+d.Now)
		lines = append(lines, proposalLine(d.Unit, proposed{path: d.Key, from: d.Was, to: d.Now}))
	}
	if len(kept) == 0 {
		fmt.Printf("Nothing kept: %s\n", strings.Join(left, "; "))
		return nil
	}
	fmt.Printf("Kept, with the reason: %s", strings.Join(kept, ", "))
	if hasStaging == nil {
		fmt.Printf("; staging has it now, as its own, and the base has it")
	} else {
		fmt.Printf("; the base has it")
	}
	fmt.Println(".")
	for _, l := range left {
		fmt.Printf("  Not taken: %s\n", l)
	}
	// Live takes it only once the person approves, as cub mini upload asks.
	if wf, err := approvalWorkflow(c, app+"-live"); err == nil && wf != "" {
		if _, err := proposeUpload(c, app, app+"-live", wf, reason, lines, "", wrote); err != nil {
			return err
		}
	}
	if _, err := c.Run("variant", "delete", t.Slug); err != nil {
		return fmt.Errorf("kept, but could not remove %s: %v", t.Slug, hubError(err))
	}
	fmt.Printf("%s dropped: what it held is kept above.\n", t.Slug)
	return nil
}
