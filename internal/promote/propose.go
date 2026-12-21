package promote

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// A change order made by an upload carries what the upload asked for in its
// description, after this marker, line by line as cub mini waiting shows a
// change, so that what the person reads of it is what the agent sent, not
// what the base holds by the time it is read. The description, not an
// annotation: cub takes an annotation's value only up to the next "=" or ",",
// and a value has either.
const proposesMarker = "\n\nProposes:\n"

// wroteMarker starts what an upload wrote at once, in the base and in each
// copy that takes a change without waiting, each value with what that copy
// held before: what cub mini rollback --upload sets back, and nothing else.
// What the proposal shows as the old value is what the folder last matched,
// which another upload may have changed since; this is what the hub held.
const wroteMarker = "\n\nWrote at once, each with what it replaced:\n"

// uploadWrite is one value an upload wrote: in which Space and Unit, what
// was there before and what it wrote. own is a value written as that copy's
// own, from its own file, which undoing the upload leaves to the copy.
type uploadWrite struct {
	space, unit, path, from, to string
	// added says the key was not there before, as against there and empty.
	added, own bool
}

func (w uploadWrite) String() string {
	from := strconv.Quote(w.from)
	if w.added {
		from = "(not set)"
	}
	s := fmt.Sprintf("%s/%s: %s %s → %s", w.space, w.unit, w.path, from, strconv.Quote(w.to))
	if w.own {
		s += " (its own)"
	}
	return s
}

var wroteLine = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*)/([A-Za-z0-9._-]+): (\S+) ("(?:[^"\\]|\\.)*"|\(not set\)) → ("(?:[^"\\]|\\.)*")( \(its own\))?$`)

// splitWrote reads what an upload wrote from its change order's description;
// recorded says whether the description carries it at all.
func splitWrote(description string) (wrote []uploadWrite, recorded bool) {
	_, block, ok := strings.Cut(description, wroteMarker)
	if !ok {
		return nil, false
	}
	for _, l := range strings.Split(block, "\n") {
		m := wroteLine.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		added := m[4] == "(not set)"
		from, err1 := "", error(nil)
		if !added {
			from, err1 = strconv.Unquote(m[4])
		}
		to, err2 := strconv.Unquote(m[5])
		if err1 != nil || err2 != nil {
			continue
		}
		wrote = append(wrote, uploadWrite{space: m[1], unit: m[2], path: m[3], from: from, to: to, added: added, own: m[6] != ""})
	}
	return wrote, true
}

// splitProposes takes a change order's description apart: the reason, and
// the lines of what its upload proposed, if it carries them.
func splitProposes(description string) (string, []string) {
	description, _, _ = strings.Cut(description, wroteMarker)
	reason, lines, ok := strings.Cut(description, proposesMarker)
	if !ok {
		return strings.TrimSpace(description), nil
	}
	var out []string
	for _, l := range strings.Split(lines, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return strings.TrimSpace(reason), out
}

// FileChange is one value an upload stored in a copy, or asked for there.
type FileChange struct{ Copy, Key, From, To string }

// FileOutcome is what an upload of a folder's files did: what each copy took
// at once, what waits for the person, and under which change orders. A hook
// says it in one line; the person's own upload prints the whole account.
type FileOutcome struct {
	Stored, Proposed []FileChange
	Orders           []string
	OwnerSetup       bool
}

// outcome collects what the upload in progress does. A command runs one
// upload in its process, so one is enough.
var outcome *FileOutcome

// UploadOutcome is Upload, giving back what it did as well as printing it.
func UploadOutcome(cub string, args []string) (FileOutcome, error) {
	o := &FileOutcome{}
	outcome = o
	defer func() { outcome = nil }()
	err := Upload(cub, args)
	return *o, err
}

func stored(copy, key, from, to string) {
	if outcome != nil {
		outcome.Stored = append(outcome.Stored, FileChange{copy, key, from, to})
	}
}

func asked(copy, key, from, to, order string) {
	if outcome == nil {
		return
	}
	outcome.Proposed = append(outcome.Proposed, FileChange{copy, key, from, to})
	if order != "" && !slices.Contains(outcome.Orders, order) {
		outcome.Orders = append(outcome.Orders, order)
	}
}

// proposed is one value an upload asks for: from what the folder last had to
// what its file says now. Crossed is what the copy holds now when someone
// changed the key since the folder last matched it, so the person is told.
type proposed struct {
	path, from, to, crossed string
	inLast                  bool
}

// proposedValues is the rule cub mini upload proposes by. The folder's note
// says what its files last matched in the hub, so:
//
//   - a value that still says what the folder last matched is not this
//     folder's change: nothing is proposed, and the copy keeps whatever it
//     holds now, another upload's value included;
//   - a value that differs is proposed, from what the folder last had to what
//     it says now, unless the copy holds that already;
//   - when the copy holds something other than what the folder last had,
//     someone changed the key since: the folder's value is still proposed,
//     and the crossing is said.
//
// Without a note, every value the copy holds differently is proposed, from
// what the copy holds now, as a folder adopted before the note existed has.
func proposedValues(values, last map[string]string, known bool, held map[string]held) []proposed {
	var out []proposed
	for _, p := range sortedKeys(values) {
		v := values[p]
		h, ok := held[p]
		if ok && h.value == v {
			continue
		}
		if !known {
			out = append(out, proposed{path: p, from: h.value, to: v})
			continue
		}
		was, inLast := last[p]
		switch {
		case inLast && was == v:
			continue
		case inLast && ok && h.value != was:
			out = append(out, proposed{path: p, from: was, to: v, crossed: h.value, inLast: true})
		case inLast:
			out = append(out, proposed{path: p, from: was, to: v, inLast: true})
		default:
			out = append(out, proposed{path: p, from: h.value, to: v})
		}
	}
	return out
}

// proposalLine is one proposed value as cub mini waiting shows a change: a
// settings key as its line of the file, KEY=old → KEY=new; a path in a
// resource as PATH old → new.
func proposalLine(unit string, p proposed) string {
	if resourceOf(p.path) != "" {
		if p.from == "" {
			return fmt.Sprintf("%s: %s %s added", unit, p.path, p.to)
		}
		return fmt.Sprintf("%s: %s %s → %s", unit, p.path, p.from, p.to)
	}
	if p.from == "" {
		return fmt.Sprintf("%s: %s=%s added", unit, p.path, p.to)
	}
	return fmt.Sprintf("%s: %s=%s → %s=%s", unit, p.path, p.from, p.path, p.to)
}

// crossingNote says, for the order's description and the upload's output,
// which proposed keys someone else changed since the folder last matched the
// copy, and what the upload still asks for.
func crossingNote(copy string, crossed []proposed) string {
	if len(crossed) == 0 {
		return ""
	}
	var parts []string
	for _, p := range crossed {
		parts = append(parts, fmt.Sprintf("%s was %s when these files last matched %s and is %s there now, changed by someone else since; this asks for %s", p.path, p.from, copy, p.crossed, p.to))
	}
	return strings.Join(parts, ". ")
}

// noteDirOf is the folder an upload's note lives in: the first folder named,
// or the folder of the first file.
func noteDirOf(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	if st, err := os.Stat(paths[0]); err == nil && st.IsDir() {
		return paths[0]
	}
	return filepath.Dir(paths[0])
}

// proposeFiles sets in a gated Component's base each value its files changed,
// with the reason, and asks for each gated copy with a change order that
// carries what was proposed. A copy that is not gated, such as staging, has
// each value set in it at once, as cub mini try --keep and cub mini copies
// --from set it, except a value it holds as its own, which it keeps; it is
// not promoted, since the Component takes a promotion only under a change
// order, and the only orders open in the base are headed for the gated
// copies, this upload's and earlier ones still waiting for the person.
// What counts as changed is proposedValues' rule, against the
// folder's note of what its files last matched. A file that is one
// environment's own, .env.staging or staging.tfvars, is compared with that
// copy and set as that copy's own. Live's own file is compared with live:
// what it changes is live's own, which a promotion from the base cannot
// change, so it is named with the command that changes live with the
// person's say, and nothing is set for it. A resource the base does not
// have, or a value taken out, cannot be asked for value by value: it is
// named, and nothing is changed. A dry run works out the same changes, reading
// only, and says what they would propose, in the lines the change order would
// carry; it sets nothing, writes no note and asks for no copy.
func proposeFiles(cub string, c cubclient.Client, component string, paths, variants []string, reason string, dry bool) error {
	return proposeFilesWithSource(cub, c, component, paths, variants, reason, dry, nil)
}

func proposeFilesWithSource(cub string, c cubclient.Client, component string, paths, variants []string, reason string, dry bool, provenance *proposalSource) error {
	base := component + "-base"
	holds := map[string]heldValues{}
	heldOf := func(space string) (heldValues, error) {
		if h, ok := holds[space]; ok {
			return h, nil
		}
		h, err := heldIn(c, space)
		if err == nil {
			holds[space] = h
		}
		return h, err
	}
	have, err := heldOf(base)
	if err != nil {
		return err
	}
	files, err := filesIn(paths)
	if err != nil {
		return err
	}
	noteDir := noteDirOf(paths)
	note, hasNote := journal.ReadAdoptedNote(noteDir)
	known := hasNote && len(note.Last) > 0
	if !known {
		note = journal.AdoptedNote{Name: component, Last: map[string]map[string]string{}}
	}
	type source struct{ file, kind string }
	given := map[string]map[string]string{}
	sources := map[string]map[string]source{}
	seen, leftOut := map[string]bool{}, map[string]bool{}
	var livesOwn, unseen []string
	liveEdits := map[string]string{}
	liveObserved := map[string]string{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		values, ok := journal.Flat(f, data)
		if !ok {
			continue
		}
		kind := journal.Kind(f, data)
		if !madeFrom(f, kind, values, have, note) {
			continue
		}
		// An environment's own file goes to its copy; a shared file goes to
		// the base.
		variant := "base"
		if copy := copyOfFile(f); copy != "" {
			if !slices.Contains(variants, component+"-"+copy) {
				// An agent's key is not shown staging, so its own file cannot
				// be compared with it; read as the base's, its values would
				// replace the base's own.
				unseen = append(unseen, fmt.Sprintf("%s, %s-%s's own", filepath.Base(f), component, copy))
				continue
			}
			variant = copy
		}
		if variant == "live" {
			held, err := heldOf(component + "-live")
			if err != nil {
				return err
			}
			for key, value := range values {
				if !secretSetting(key, value) {
					liveObserved[key] = value
				}
			}
			for _, change := range proposedValues(values, note.Last["live"], known, held.values) {
				if secretSetting(change.path, change.to) {
					leftOut[change.path] = true
					continue
				}
				liveEdits[change.path] = change.to
				livesOwn = append(livesOwn, change.path+"="+change.to)
			}
			continue
		}
		if given[variant] == nil {
			given[variant], sources[variant] = map[string]string{}, map[string]source{}
		}
		for p, v := range values {
			if variant == "base" {
				seen[p] = true
			}
			if secretSetting(p, v) {
				// A secret's value does not go into settings, as adopt leaves it out.
				leftOut[p] = true
				continue
			}
			given[variant][p], sources[variant][p] = v, source{f, kind}
		}
	}
	type change struct {
		proposed
		file, kind, variant, unit, hubHas string
		// hubHad says the copy had the key at all: an empty value is a value.
		hubHad bool
	}
	var changes []change
	var refused []string
	var copies []string
	for v := range given {
		copies = append(copies, v)
	}
	sort.Strings(copies)
	for _, variant := range copies {
		held := have
		if variant != "base" {
			if held, err = heldOf(component + "-" + variant); err != nil {
				return err
			}
		}
		for _, p := range proposedValues(given[variant], note.Last[variant], known, held.values) {
			src := sources[variant][p.path]
			h, ok := held.values[p.path]
			ch := change{proposed: p, file: src.file, kind: src.kind, variant: variant, hubHas: h.value, hubHad: ok}
			switch {
			case ok:
				ch.unit = h.unit
			case held.resources[resourceOf(p.path)] != "":
				ch.unit = held.resources[resourceOf(p.path)]
			case resourceOf(p.path) == "" && held.settings != "":
				ch.unit = held.settings
			default:
				refused = append(refused, p.path+" (a resource "+component+"-"+variant+" does not have)")
				continue
			}
			changes = append(changes, ch)
		}
	}
	for p, h := range have.values {
		if !seen[p] && resourceOf(p) != "" && fileHasResource(files, resourceOf(p)) {
			refused = append(refused, p+" (taken out of the file; "+h.unit+" still has it)")
		}
	}
	sort.Strings(refused)
	if len(refused) > 0 {
		return fmt.Errorf("nothing was proposed: %s can be asked for only value by value, and these cannot be:\n  %s\nAsk a person who may change %s to upload this version", component, strings.Join(refused, "\n  "), component)
	}
	if len(leftOut) > 0 {
		names := sortedSet(leftOut)
		fmt.Printf("ConfigHub did not keep %s: %s like a password or a token. Have the app read it from a file, and name the file in a setting such as %s_FILE.\n", strings.Join(names, ", "), words.Agree(len(names), "its value looks", "their values look"), names[0])
	}
	if len(unseen) > 0 {
		fmt.Printf("Not proposed: %s. This key cannot read that copy, so nothing from that file is proposed or put in the shared settings.\n", strings.Join(unseen, "; "))
	}
	if uploadAskedID != "" && len(liveEdits) > 0 {
		// A request covers the values it names. What production's own file
		// says about other settings is not what was asked for: it is left
		// alone, as an upload without a request leaves what it does not
		// propose, instead of stopping the upload.
		// What the request names is read from the request: a setting the
		// shared file already has is not among the changes, and is still the
		// request's when production's own file changes it.
		named := map[string]bool{}
		for _, ch := range changes {
			named[ch.path] = true
		}
		if r, ok := gatherRequestFacts(c, []string{RequestsSpace(component)}).requests[uploadAskedID]; ok {
			for k := range r.MaySet {
				named[k] = true
			}
		}
		var unrelated []string
		var keep []string
		for _, own := range livesOwn {
			key, _, _ := strings.Cut(own, "=")
			if !named[key] {
				delete(liveEdits, key)
				unrelated = append(unrelated, key)
				continue
			}
			keep = append(keep, own)
		}
		livesOwn = keep
		if len(unrelated) > 0 {
			sort.Strings(unrelated)
			fmt.Printf("Left alone: production's own file says something different for %s. That is not part of what was asked for, so nothing was proposed for it.\n", strings.Join(unrelated, ", "))
		}
	}
	if len(liveEdits) > 0 {
		_, review, _ := fileNames(component)
		if policy, e := c.Object("ChangeWorkflow", "changeworkflow", "get", review, "--space", "workflows"); e == nil && str(policy, "Annotations", filePolicySource) != "" {

			if err := currentFilePolicy(c, component); err != nil {
				return err
			}
			if !fileSetter(c, component) {
				// Not one env file: each value is proposed as cub mini set
				// proposes production's own value, one order a value.
				held, err := heldOf(component + "-live")
				if err != nil {
					return err
				}
				for _, key := range sortedKeys(liveEdits) {
					args := []string{component, key + "=" + liveEdits[key], "--variant", "live", "--change-desc", reason}
					if u := held.values[key].unit; u != "" {
						args = append(args, "--unit", u)
					}
					if dry {
						args = append(args, "--dry-run")
					}
					if err := Set(cub, args); err != nil {
						return err
					}
				}
			} else if dry {
				fmt.Printf("Without --dry-run, this would propose new values for production's own %s. Production would keep its current values until you approve them.\n", strings.Join(sortedKeys(liveEdits), ", "))
			} else {
				order, err := ProposeFileSettings(c, component, liveEdits, reason)
				if err != nil {
					return err
				}
				if order != "" {
					fmt.Print(fileProposalSaid(sortedKeys(liveEdits), order))
					held, _ := heldOf(component + "-live")
					for _, key := range sortedKeys(liveEdits) {
						asked("live", key, held.values[key].value, liveEdits[key], order)
					}
				}
			}

			if !dry {
				note.Last["live"] = liveObserved
			}
			livesOwn = nil
		}
	}
	if len(livesOwn) > 0 {
		if outcome != nil {
			outcome.OwnerSetup = true
		}
		fmt.Printf("Production keeps its own settings, and a change to the shared settings does not reach them. Its own file now says %s. Production takes that only as a change you approve. To propose it:\n  cub mini set %s %s --variant live --change-desc WHY\n", strings.Join(livesOwn, ", "), component, livesOwn[0])
	}
	if !known && hasNote {
		writes := "This upload writes that record now."
		if dry {
			writes = "Without --dry-run, this upload writes that record."
		}
		fmt.Printf("%s has no record of what these files last matched in ConfigHub, so every value that differs from %s is proposed. %s\n", filepath.Join(noteDir, journal.AdoptedFile), component, writes)
	}
	if len(changes) == 0 {
		if len(liveEdits) > 0 && len(livesOwn) == 0 && !dry {
			return writeNote(noteDir, note, given, known)
		}
		fmt.Printf("Nothing to propose: the shared settings of %s already have the values in your files.\n", component)
		// The base may still be ahead of a copy behind an approval, with
		// nothing asking for it, as when it was set with plain cub.
		if _, err := proposeBehind(c, component, "", dry); err != nil {
			return err
		}
		if dry {
			fmt.Println("\nNothing has been changed.")
			return nil
		}
		return writeNote(noteDir, note, given, known)
	}
	if uploadAskedID != "" {
		if len(liveEdits) > 0 {
			return fmt.Errorf("nothing was changed: these files change what live keeps as its own, which a request does not cover yet; propose that without --asked-by")
		}
		asked := map[string]string{}
		for _, ch := range changes {
			asked[ch.path] = ch.to
		}
		v, err := checkAskedUpload(c, component, uploadAskedID, asked)
		if err != nil {
			return err
		}
		uploadAsked = v
		fmt.Printf("Asked by %s, request %s: it covers what these files change, %s.\n", v.asker, v.request.ID, formatMaySet(asked))
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].variant != changes[j].variant {
			return changes[i].variant < changes[j].variant
		}
		return changes[i].path < changes[j].path
	})
	// Which copies wait for the person, under which workflow, and which take
	// a change to the base now.
	var gated, open []string
	workflows := map[string]string{}
	for _, v := range variants {
		if wf, err := approvalWorkflow(c, v); err == nil && wf != "" {
			gated, workflows[v] = append(gated, v), wf
		} else {
			open = append(open, v)
		}
	}
	var lines, said, own, taken []string
	var crossed []proposed
	var wrote []uploadWrite
	quietSet = true
	defer func() { quietSet = false }()
	// Every value is tried against the hub before the first is written, so a
	// value the hub refuses stops the upload with nothing changed. What is
	// written after that and then fails is put back, so that no upload leaves
	// a base changed with no change order to approve.
	if !dry {
		for _, ch := range changes {
			args, why := journal.SetArgsTo(journal.KeepFile{File: filepath.Base(ch.file), Path: ch.file, Kind: ch.kind}, journal.Value{Path: ch.path, Old: ch.hubHas, New: ch.to})
			if why != "" {
				return fmt.Errorf("nothing was changed: %s cannot be set (%s)", ch.path, why)
			}
			if err := setOnly(cub, append(append([]string{component}, args...), "--variant", ch.variant, "--unit", ch.unit, "--change-desc", reason, "--dry-run")); err != nil {
				return fmt.Errorf("nothing was changed: the hub would not take %s in %s-%s: %w", ch.path, component, ch.variant, err)
			}
		}
	}
	var undo []func() error
	fail := func(err error) error {
		if len(undo) == 0 {
			return err
		}
		var stuck []string
		for i := len(undo) - 1; i >= 0; i-- {
			if e := undo[i](); e != nil {
				stuck = append(stuck, e.Error())
			}
		}
		if len(stuck) > 0 {
			return fmt.Errorf("%w; putting back what this upload had already written failed too: %s", err, strings.Join(stuck, "; "))
		}
		return fmt.Errorf("%w; what this upload had already written was put back, so nothing was changed", err)
	}
	// putBack sets a value back to what the hub had before this upload, in
	// the copy it was written to. A value that was not set before cannot be
	// taken out by setting, and is named.
	putBack := func(ch change, space, variant string) func() error {
		return func() error {
			if !ch.hubHad {
				return fmt.Errorf("%s was not set in %s before, and is still %s", ch.path, space, ch.to)
			}
			args, why := journal.SetArgsTo(journal.KeepFile{File: filepath.Base(ch.file), Path: ch.file, Kind: ch.kind}, journal.Value{Path: ch.path, Old: ch.to, New: ch.hubHas})
			if ch.hubHas == "" && ch.kind != "Kubernetes" {
				// A setting that was there and empty is put back empty.
				args, why = []string{ch.path + "="}, ""
			}
			if why != "" {
				return fmt.Errorf("%s in %s: %s", ch.path, space, why)
			}
			return setOnly(cub, append(append([]string{component}, args...), "--variant", variant, "--unit", ch.unit, "--change-desc", "Put back: the upload that set "+ch.path+" did not finish"))
		}
	}
	for _, ch := range changes {
		args, why := journal.SetArgsTo(journal.KeepFile{File: filepath.Base(ch.file), Path: ch.file, Kind: ch.kind}, journal.Value{Path: ch.path, Old: ch.hubHas, New: ch.to})
		if why != "" {
			return fail(fmt.Errorf("nothing more was proposed: %s cannot be set (%s)", ch.path, why))
		}
		if !dry {
			if err := setOnly(cub, append(append([]string{component}, args...), "--variant", ch.variant, "--unit", ch.unit, "--change-desc", reason)); err != nil {
				return fail(fmt.Errorf("setting %s in %s-%s: %w", ch.path, component, ch.variant, err))
			}
			undo = append(undo, putBack(ch, component+"-"+ch.variant, ch.variant))
			wrote = append(wrote, uploadWrite{space: component + "-" + ch.variant, unit: ch.unit, path: ch.path, from: ch.hubHas, added: !ch.hubHad, to: ch.to, own: ch.variant != "base"})
		}
		switch {
		case ch.variant == "base":
			lines = append(lines, proposalLine(ch.unit, ch.proposed))
			said = append(said, plainChange(ch.proposed))
			if ch.crossed != "" {
				crossed = append(crossed, ch.proposed)
			}
			for _, space := range open {
				held, err := heldOf(space)
				if err != nil {
					return err
				}
				// A value the copy's own file sets, such as .env.staging, now or
				// when the files last matched the hub, is its own even when it
				// equals the base's.
				copy := strings.TrimPrefix(space, component+"-")
				_, inFile := given[copy][ch.path]
				_, noted := note.Last[copy][ch.path]
				h, inCopy := held.values[ch.path]
				if inFile || noted || h.value != ch.hubHas {
					// The copy's own value, which a change to the base does
					// not reach either: a promotion would keep it too.
					taken = append(taken, fmt.Sprintf("%s keeps its own %s=%s, so this change does not reach it.", copyWord(component, space), ch.path, h.value))
					continue
				}
				if dry {
					taken = append(taken, fmt.Sprintf("%s would have %s=%s at once, from %s.", copyWord(component, space), ch.path, ch.to, filepath.Base(ch.file)))
					continue
				}
				if err := setOnly(cub, append(append([]string{component}, args...), "--variant", strings.TrimPrefix(space, component+"-"), "--unit", ch.unit, "--change-desc", reason)); err != nil {
					return fail(fmt.Errorf("the base has %s, and setting it in %s: %w", ch.path, space, err))
				}
				undo = append(undo, putBack(ch, space, strings.TrimPrefix(space, component+"-")))
				wrote = append(wrote, uploadWrite{space: space, unit: ch.unit, path: ch.path, from: h.value, added: !inCopy, to: ch.to})
				taken = append(taken, fmt.Sprintf("%s has %s=%s now, from %s.", copyWord(component, space), ch.path, ch.to, filepath.Base(ch.file)))
				stored(copy, ch.path, h.value, ch.to)
			}
		case dry:
			own = append(own, fmt.Sprintf("%s would have its own %s=%s, from %s.", copyWord(component, component+"-"+ch.variant), ch.path, ch.to, filepath.Base(ch.file)))
		default:
			own = append(own, fmt.Sprintf("%s has its own %s=%s now, from %s.", copyWord(component, component+"-"+ch.variant), ch.path, ch.to, filepath.Base(ch.file)))
			stored(ch.variant, ch.path, ch.hubHas, ch.to)
		}
	}
	if dry {
		return sayUpload(component, gated, said, own, taken, crossingNote(base, crossed))
	}
	for _, line := range own {
		fmt.Println(line)
	}
	if len(lines) == 0 {
		return writeNote(noteDir, note, given, known)
	}
	if n := crossingNote(base, crossed); n != "" {
		fmt.Printf("Changed by someone else since these files last matched %s: %s.\n", base, n)
	}
	fmt.Printf("Changed the shared settings (%s), with the reason: %s\n  %s\n", base, strings.TrimSpace(reason), strings.Join(said, "\n  "))
	for _, line := range taken {
		fmt.Println(line)
	}
	var made []string
	for _, v := range gated {
		order, err := proposeUploadWithSource(c, component, v, workflows[v], reason, lines, crossingNote(base, crossed), wrote, provenance)
		if err != nil {
			// An order already made for another copy would still carry this
			// upload's values to approve once they are put back: it is given
			// up first, so that nothing of the upload is left to approve.
			for _, m := range made {
				ob, on, _ := strings.Cut(m, "/")
				if _, aerr := c.Run("changeorder", "update", on, "--space", ob, "--aborted-reason", "The upload that made it did not finish; its values were put back"); aerr != nil {
					err = fmt.Errorf("%w; giving up %s failed too: %v", err, m, hubError(aerr))
				}
			}
			return fail(err)
		}
		made = append(made, order)
		for _, ch := range changes {
			if ch.variant == "base" {
				asked(strings.TrimPrefix(v, component+"-"), ch.path, ch.hubHas, ch.to, order)
			}
		}
	}
	// The folder's note is written last: an upload that stopped before its
	// change order existed must propose the same values again.
	return writeNote(noteDir, note, given, known)
}

// sayUpload is a dry run's account of an upload from a folder of settings
// files: what it would change in the shared settings, what each copy would
// have as its own, what each copy that takes changes now would have, and
// which copies would wait for the person.
func sayUpload(component string, gated, said, own, taken []string, crossing string) error {
	base := component + "-base"
	if len(said) > 0 {
		fmt.Printf("Without --dry-run, this would change the shared settings (%s) and propose the change:\n  %s\n", base, strings.Join(said, "\n  "))
	}
	for _, line := range own {
		fmt.Println(line)
	}
	if crossing != "" {
		fmt.Printf("Changed by someone else since these files last matched %s: %s.\n", base, crossing)
	}
	for _, line := range taken {
		fmt.Println(line)
	}
	if len(said) > 0 {
		for _, g := range gated {
			fmt.Printf("%s would keep its current settings until you approve the change.\n", copyWord(component, g))
		}
	}
	fmt.Println("\nNothing has been changed.")
	return nil
}

// plainChange is one proposed change as a person reads it: KEY: old → new.
func plainChange(p proposed) string {
	from := p.from
	if from == "" {
		from = "(not set)"
	}
	return fmt.Sprintf("%s: %s → %s", p.path, from, p.to)
}

// copyWord is how a person names one of an app's copies: Staging and
// Production for the copies adopt makes, the shared settings for the base,
// and the Space's own name for any other.
func copyWord(component, space string) string {
	switch strings.TrimPrefix(space, component+"-") {
	case "staging":
		return "Staging"
	case "live":
		return "Production"
	case "base":
		return "The shared settings"
	}
	return space
}

// sayProposal is a dry run's account of an upload to a gated Component: what
// it would set in the base, line by line as the change order would carry it
// and cub mini waiting would show it, what each copy would have as its own,
// what each copy that takes changes now would have, and which copies would
// wait for the person.
func sayProposal(component string, gated, lines, own, taken []string, crossing string) error {
	base := component + "-base"
	if len(lines) > 0 {
		fmt.Printf("Would set in %s, with the reason, and propose:\n  %s\n", base, strings.Join(lines, "\n  "))
	}
	for _, line := range own {
		fmt.Println(line)
	}
	if crossing != "" {
		fmt.Printf("Changed by someone else since these files last matched %s: %s.\n", base, crossing)
	}
	for _, line := range taken {
		fmt.Println(line)
	}
	if len(lines) > 0 && len(gated) > 0 {
		fmt.Printf("%s %s it only once approved: a change order in %s would wait for that, to see and approve with cub mini approve.\n", strings.Join(gated, ", "), words.Agree(len(gated), "takes", "take"), base)
	}
	fmt.Println("\nNothing has been changed.")
	return nil
}

// writeNote keeps in the folder's note what its files match in the hub from
// now on: the values the files give. A key the files no longer give is
// forgotten, so that a later file giving it again proposes it as new.
func writeNote(dir string, note journal.AdoptedNote, given map[string]map[string]string, known bool) error {
	if dir == "" {
		return nil
	}
	for copy, values := range given {
		note.Last[copy] = values
	}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		return fmt.Errorf("the note of what the files match, %s, could not be written: %w", filepath.Join(dir, journal.AdoptedFile), err)
	}
	return nil
}

// orderName names an upload's change order by the time and a few random
// letters, so that two uploads in one second, as two agents make, never ask
// for one name.
func orderName(now time.Time) string {
	const letters = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = letters[int(b[i])%len(letters)]
	}
	return "upload-" + now.UTC().Format("20060102-150405") + "-" + string(b)
}

// nameTaken says whether the hub refused a change order because its name, or
// the tags made from it, is in use already.
func nameTaken(err error) bool {
	return err != nil && strings.Contains(err.Error(), "409")
}

// proposeUpload asks for the base's new version to reach a gated copy, with a
// change order that waits for the person's approval, and says how to give it.
// The order carries what was proposed, line by line, and a note of any key
// someone else changed since the folder last matched the base.
func proposeUpload(c cubclient.Client, component, space, workflow, reason string, proposes []string, crossing string, wrote []uploadWrite) (string, error) {
	return proposeUploadWithSource(c, component, space, workflow, reason, proposes, crossing, wrote, nil)
}

func proposeUploadWithSource(c cubclient.Client, component, space, workflow, reason string, proposes []string, crossing string, wrote []uploadWrite, source *proposalSource) (string, error) {
	base := component + "-base"
	if reason == "" {
		reason = "A later version of " + component
	}
	description := reason
	if crossing != "" {
		description = strings.TrimRight(reason, ". ") + ". " + crossing
	}
	if uploadAsked != nil {
		description += "\n\n" + askedLine(uploadAsked.request.ID, uploadAsked.asker)
	}
	if len(proposes) > 0 {
		description += proposesMarker + strings.Join(proposes, "\n")
	}
	if len(wrote) > 0 {
		var ws []string
		for _, w := range wrote {
			ws = append(ws, w.String())
		}
		description += wroteMarker + strings.Join(ws, "\n")
	}
	description = appendProposalSource(description, source)
	args := []string{"changeorder", "create", "--space", base, "", "--in-scope-space", space, "--change-workflow", "workflows/" + workflow, "--description", description}
	var name string
	var err error
	for try := 0; try < 3; try++ {
		name = orderName(time.Now())
		args[4] = name
		if _, err = c.Run(args...); err == nil || !nameTaken(err) {
			break
		}
	}
	if err != nil {
		return "", fmt.Errorf("the new version is in %s, but asking for it to reach %s failed: %w", base, space, hubError(err))
	}
	if proposeQuietly {
		return base + "/" + name, nil
	}
	fmt.Printf("\n%s keeps its current settings until you approve this change. To see the change and approve it:\n%s", copyWord(component, space), approveForPerson(base, name))
	return base + "/" + name, nil
}

// proposeQuietly has proposeUpload make its order and say nothing, for a
// caller that reads what the order would change before it says anything.
var proposeQuietly bool

// personCub is cub as the person runs it in a terminal of their own: the
// launcher cub mini keeps in their configuration, so that every command
// handed to them for approving or refusing a change runs as printed in a new
// terminal, with no cub on its PATH. approvecommand_test.go lists the places.
func personCub() string { return personCubOf(os.Getenv("CUB_CONFIG")) }

// personCubOf is journal.PersonCub; the package's tests name plain cub, so
// that what they print does not depend on the machine's own configuration.
var personCubOf = journal.PersonCub

// approveForPerson is the command that approves an order, as the person runs
// it in a terminal of their own: by the package's own cub, which a new
// terminal does not have on its PATH.
func approveForPerson(base, name string) string {
	return fmt.Sprintf("  %s mini approve %s/%s\n", journal.PersonCub(os.Getenv("CUB_CONFIG")), base, name)
}

// madeFrom says whether a file in the folder is one the app is made from, so
// that an upload proposes what it changes. An env file always is. Any other,
// such as a Node app's package.json or a compose file beside an app adopted
// from its env files, is only when one of its values is the app's already, in
// the hub or in the note of what the files last matched. Without this, an
// upload proposed every key of such a file as a new setting, and the hub
// refused to set package.json's keys in an env file's settings, stopping the
// whole upload before staging took the change asked for.
func madeFrom(file, kind string, values map[string]string, have heldValues, note journal.AdoptedNote) bool {
	// Only an env file is always the app's own. A config.toml or settings.ini
	// beside it is only when one of its keys is the app's already: the hub
	// refused its keys in an env file's settings with an HTTP 500, after
	// earlier values were written.
	if kind == "Settings file" && isEnvFile(file) || kind == "Kubernetes" || kind == "Kustomize" {
		return true
	}
	for p := range values {
		if _, ok := have.values[p]; ok {
			return true
		}
		if resourceOf(p) != "" && have.resources[resourceOf(p)] != "" {
			return true
		}
		for _, last := range note.Last {
			if _, ok := last[p]; ok {
				return true
			}
		}
	}
	return false
}

// isEnvFile says a file is an environment file by name: .env, .env.staging,
// production.env.
func isEnvFile(file string) bool {
	base := strings.ToLower(filepath.Base(file))
	return base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env")
}

// fileProposalSaid is what an upload says when it proposes production's own
// file settings: what waits, and the one command that shows and approves it,
// by the package's own cub, which a new terminal does not have on its PATH.
// It named cub mini waiting before, and agents passed on a plain cub mini
// approve that a new terminal could not run.
func fileProposalSaid(keys []string, order string) string {
	return fmt.Sprintf("ConfigHub: proposed new values for production's own %s. Production keeps its current values until you approve them. To see the change and approve it, in a terminal:\n  %s mini approve %s\n", strings.Join(keys, ", "), journal.PersonCub(os.Getenv("CUB_CONFIG")), order)
}
