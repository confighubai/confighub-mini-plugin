package promote

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// An app adopted from a Kustomize repository holds what the repository
// renders, not its files: a kustomization's own fields, such as its
// namespace or its patches, are no value of any copy. So its upload renders
// the repository again, as adopt did, and compares what it renders with what
// the hub holds, field by field: the base with the base, and each overlay's
// differences with that copy's own.

// manifestFields is every field of the resources in docs, by Kind/name/path,
// the path as cub's path functions take it, with what sets it. A Secret is
// left out, as adopt leaves it out. The namespace the resources share, when
// they all have one, is the one field "namespace", as adopt keeps an
// overlay's namespace.
func manifestFields(docs []map[string]any) map[string]ownField {
	out := map[string]ownField{}
	namespaces := map[string]bool{}
	named := 0
	for _, d := range docs {
		kind, name := kindName(d)
		if kind == "Secret" {
			continue
		}
		typ, _ := identity(d)
		fields := map[string]any{}
		leaves(d, "", fields)
		for path, v := range fields {
			if hubOwnField(path) {
				continue
			}
			if path == "metadata.namespace" {
				namespaces[fmt.Sprint(v)] = true
				named++
			}
			out[kind+"/"+name+"/"+path] = ownField{Type: typ, Kind: kind, Name: name, Path: path, Value: v}
		}
	}
	if len(namespaces) == 1 && named == len(resourcesOf(out)) {
		for ns := range namespaces {
			out[namespaceField] = ownField{Path: namespaceField, Value: ns}
		}
		for k, f := range out {
			if f.Path == "metadata.namespace" {
				delete(out, k)
			}
		}
	}
	return out
}

// hubOwnField is a field the hub writes into what it holds, which no file
// sets: its own annotations.
func hubOwnField(path string) bool {
	return strings.HasPrefix(path, "metadata.annotations.confighub~1com/")
}

// resourcesOf is the Kind/name of each resource the fields are in.
func resourcesOf(fields map[string]ownField) map[string]bool {
	out := map[string]bool{}
	for _, f := range fields {
		if f.Kind != "" {
			out[f.Kind+"/"+f.Name] = true
		}
	}
	return out
}

// fieldKey is how a field is named in the folder's note and in the lines a
// change order carries: Kind/name/path, or namespace.
func fieldKey(f ownField) string {
	if f.Path == namespaceField {
		return namespaceField
	}
	return f.Kind + "/" + f.Name + "/" + f.Path
}

func fieldText(fields map[string]ownField) map[string]string {
	out := map[string]string{}
	for k, f := range fields {
		out[k] = fmt.Sprint(f.Value)
	}
	return out
}

func asHeld(fields map[string]ownField) map[string]held {
	out := map[string]held{}
	for k, f := range fields {
		out[k] = held{"app", fmt.Sprint(f.Value)}
	}
	return out
}

// overlayFields is what an overlay sets as its own, by the same names.
func overlayFields(fields []ownField) map[string]ownField {
	out := map[string]ownField{}
	for _, f := range fields {
		if isAdded(f) {
			for _, v := range addedFields(f) {
				out[fieldKey(v)] = v
			}
			continue
		}
		// A list an overlay adds is compared element by element, as the
		// copy holds it.
		if _, list := f.Value.([]any); list {
			values := map[string]any{}
			leaves(f.Value, f.Path, values)
			for path, v := range values {
				e := f
				e.Path, e.Value = path, v
				out[fieldKey(e)] = e
			}
			continue
		}
		out[fieldKey(f)] = f
	}
	return out
}

// fieldChange is one field an upload changes: the field with its new value,
// and from what. back says the overlay stopped setting it, so the value is
// the base's again.
type fieldChange struct {
	field ownField
	proposed
	back bool
}

// kustomizePlan is what an upload of a Kustomize app does: what it sets in
// the base and proposes for the gated copies, what each copy that takes
// changes at once takes of it and keeps as its own, what each overlay changes
// as its copy's own, and what it refuses.
type kustomizePlan struct {
	base    []fieldChange
	takes   map[string][]fieldChange // by Space: base changes it takes now
	keeps   map[string][]string      // by Space: base changes it keeps its own value for
	own     map[string][]fieldChange // by copy: the overlay's changes, its own
	refused []string
	// stays is, by copy, each field its overlay set when the repository last
	// matched the hub and no longer renders at all, which the copy still
	// holds: no value takes a field out, so it is named, and kept in the note
	// so that the next upload names it again.
	stays map[string]map[string]string
}

// planKustomize works out an upload of a Kustomize app from what the
// repository renders now and what the hub holds, by the rule cub mini
// upload proposes by (proposedValues), against the folder's note of what it
// last matched. held is by copy, "base" included; open names the copies that
// take a change to the base at once. A resource the base gains or loses, or a
// field taken out of one, cannot be asked for value by value: it is refused,
// and nothing is changed.
func planKustomize(component string, k *kustomizeApp, note journal.AdoptedNote, known bool, held map[string]map[string]ownField, open []string) (kustomizePlan, map[string]map[string]ownField) {
	p := kustomizePlan{takes: map[string][]fieldChange{}, keeps: map[string][]string{}, own: map[string][]fieldChange{}, stays: map[string]map[string]string{}}
	docs, _ := documents(k.rendered)
	now := map[string]map[string]ownField{"base": manifestFields(docs)}
	for copy, o := range k.own {
		now[copy] = overlayFields(o.Fields)
	}
	base, hb := now["base"], held["base"]
	have, want := resourcesOf(hb), resourcesOf(base)
	renamed, generated := renamedByGenerator(k, component, have, want)
	p.refused = append(p.refused, renamed...)
	for _, r := range sortedSet(want) {
		if !have[r] && !generated[r] {
			p.refused = append(p.refused, fmt.Sprintf("%s (a resource %s-base does not have; %s adds it)", r, component, k.base))
		}
	}
	for _, r := range sortedSet(have) {
		if !want[r] && !generated[r] {
			p.refused = append(p.refused, fmt.Sprintf("%s (taken out of %s; %s-base still has it)", r, k.base, component))
		}
	}
	for key, f := range hb {
		if _, ok := base[key]; !ok && want[f.Kind+"/"+f.Name] && key != namespaceField {
			if _, wasInFile := note.Last["base"][key]; !known || wasInFile {
				p.refused = append(p.refused, fmt.Sprintf("%s (taken out of %s; %s-base still has it)", key, k.base, component))
			}
		}
	}
	sort.Strings(p.refused)
	// A value an overlay set when the repository last matched the hub, and
	// sets no more, is no longer that copy's own. Where the overlay now
	// renders the base's value there, the copy goes back to it. Where it
	// renders nothing there, the copy keeps the field, and that is said.
	back := map[string]map[string]ownField{}
	for copy := range k.own {
		back[copy] = map[string]ownField{}
		for key, was := range note.Last[copy] {
			if _, sets := now[copy][key]; sets || !known {
				continue
			}
			if f, ok := base[key]; ok && k.unchanged[copy][key] {
				back[copy][key] = f
			} else if h, holds := held[copy][key]; holds && !ok && fmt.Sprint(h.Value) == was {
				if p.stays[copy] == nil {
					p.stays[copy] = map[string]string{}
				}
				p.stays[copy][key] = was
			}
		}
	}
	for _, pr := range proposedValues(fieldText(base), note.Last["base"], known, asHeld(hb)) {
		ch := fieldChange{field: base[pr.path], proposed: pr}
		p.base = append(p.base, ch)
		for _, space := range open {
			copy := strings.TrimPrefix(space, component+"-")
			if _, goesBack := back[copy][pr.path]; goesBack {
				// Set below, with the rest of what the overlay changed.
				continue
			}
			_, inOverlay := now[copy][pr.path]
			_, noted := note.Last[copy][pr.path]
			h, hasIt := held[copy][pr.path]
			was, wasThere := hb[pr.path]
			// The copy's own value, which a change to the base does not reach:
			// its overlay sets it, now or when the repository last matched the
			// hub, or the copy holds something else than the base did.
			if inOverlay || noted || hasIt != wasThere || fmt.Sprint(h.Value) != fmt.Sprint(was.Value) {
				p.keeps[space] = append(p.keeps[space], fmt.Sprintf("%s keeps %s = %v, its own.", space, keyLabel(pr.path), valueOr(h, hasIt)))
				continue
			}
			p.takes[space] = append(p.takes[space], ch)
		}
	}
	var copies []string
	for copy := range k.own {
		copies = append(copies, copy)
	}
	sort.Strings(copies)
	for _, copy := range copies {
		values := fieldText(now[copy])
		for key, f := range back[copy] {
			values[key] = fmt.Sprint(f.Value)
		}
		for _, pr := range proposedValues(values, note.Last[copy], known, asHeld(held[copy])) {
			if f, goesBack := back[copy][pr.path]; goesBack {
				p.own[copy] = append(p.own[copy], fieldChange{field: f, proposed: pr, back: true})
				continue
			}
			p.own[copy] = append(p.own[copy], fieldChange{field: now[copy][pr.path], proposed: pr})
		}
	}
	return p, now
}

// keyLabel is a field's name as a person reads it: a ConfigMap's key, or
// the path in its resource.
func keyLabel(key string) string {
	parts := strings.SplitN(key, "/", 3)
	if len(parts) == 3 && parts[0] == "ConfigMap" && strings.HasPrefix(parts[2], "data.") {
		return unescapePath(strings.TrimPrefix(parts[2], "data."))
	}
	return unescapePath(key)
}

func valueOr(f ownField, ok bool) any {
	if !ok {
		return "(none)"
	}
	return f.Value
}

// heldDocuments is the resources a Space holds, as its Kubernetes Units have
// them.
func heldDocuments(c cubclient.Client, space string) ([]map[string]any, error) {
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return nil, err
	}
	var docs []map[string]any
	for _, r := range units {
		u := object(r, "Unit")
		if !strings.HasPrefix(cubclient.String(u, "ToolchainType"), "Kubernetes/") {
			continue
		}
		data, err := c.Run("unit", "data", cubclient.String(u, "Slug"), "--space", space)
		if err != nil {
			return nil, hubError(err)
		}
		d, err := documents(data)
		if err != nil {
			return nil, fmt.Errorf("%s/%s is not YAML: %v", space, cubclient.String(u, "Slug"), err)
		}
		docs = append(docs, d...)
	}
	return docs, nil
}

// notSettable names each change to the base that no path function carries
// into what the hub holds: a fraction, which would be stored as text; a value
// of another type than the hub has there, which the hub refuses; and a value
// in a list element the hub's base does not have, which a path function does
// not add. docs is what the hub's base holds.
func notSettable(k *kustomizeApp, component string, changes []fieldChange, docs []map[string]any) []string {
	byName := map[string]map[string]any{}
	for _, d := range docs {
		kind, name := kindName(d)
		byName[kind+"/"+name] = d
	}
	var out []string
	for _, ch := range changes {
		f := ch.field
		if f.Path == namespaceField {
			continue
		}
		at := fieldKey(f)
		if v, ok := f.Value.(float64); ok && v != float64(int64(v)) {
			out = append(out, fmt.Sprintf("%s (%s sets it to the fraction %s, which cub's path functions would store as text; write it as text or as a whole number)", at, k.base, jsonText(f.Value)))
			continue
		}
		had, missing := heldAt(byName[f.Kind+"/"+f.Name], f.Path)
		switch {
		case missing != "":
			out = append(out, fmt.Sprintf("%s (%s adds an element to the list %s, and %s-base holds fewer; a value does not add one)", at, k.base, unescapePath(missing), component))
		case had != nil && scalarKind(had) != scalarKind(f.Value):
			out = append(out, fmt.Sprintf("%s (%s changes it from %s to %s, %s to %s, and the hub does not change a value's type)", at, k.base, scalarKind(had), scalarKind(f.Value), jsonText(had), jsonText(f.Value)))
		}
	}
	sort.Strings(out)
	return out
}

// heldAt walks a resource to a path as cub's path functions write it. It
// returns the single value there, if there is one, and the list on the way
// that has no such element, if there is one.
func heldAt(doc map[string]any, path string) (value any, shortList string) {
	var cur any = doc
	var walked []string
	for _, seg := range strings.Split(path, ".") {
		switch t := cur.(type) {
		case map[string]any:
			next, ok := t[strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "."), "~0", "~")]
			if !ok {
				return nil, ""
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(t) {
				return nil, strings.Join(walked, ".")
			}
			cur = t[i]
		default:
			return nil, ""
		}
		walked = append(walked, seg)
	}
	switch cur.(type) {
	case map[string]any, []any:
		return nil, ""
	}
	return cur, ""
}

// notAsRendered is, for the base and each copy that takes changes at once,
// the first difference between what its folder renders and what the hub
// holds of it, if there is one: what an upload leaves when it has set all it
// sets. docs is what each holds, by copy.
func notAsRendered(k *kustomizeApp, component string, open []string, docs map[string][]map[string]any) []string {
	var out []string
	for _, copy := range append([]string{"base"}, copiesNamed(component, open)...) {
		folder, rendered := k.base, k.renders["base"]
		if o, ok := k.own[copy]; ok {
			folder, rendered = o.Dir, k.renders[copy]
		}
		held := map[objRef]map[string]any{}
		for _, d := range docs[copy] {
			if r := refOf(d); r.Kind != "" {
				held[r] = d
			}
		}
		if d := copyDifference(rendered, held); d != "" {
			out = append(out, fmt.Sprintf("%s-%s is not what %s renders: %s.", component, copy, folder, d))
		}
	}
	return out
}

// tookEffect reads back what an upload set in one copy: each field has to
// hold the value it was set to, as text, a number, or true or false. docs is
// what the copy holds now. The namespace set on everything is left to the
// comparison with what the folder renders.
func tookEffect(k *kustomizeApp, component, copy string, fields []ownField, docs []map[string]any) error {
	held := map[string]map[string]ownField{copy: manifestFields(docs)}
	copyNames(k, held)
	for _, f := range fields {
		if f.Path == namespaceField {
			continue
		}
		got, ok := held[copy][fieldKey(f)]
		if ok && jsonText(got.Value) == jsonText(f.Value) {
			continue
		}
		has := "has no such field"
		if ok {
			has = "holds " + jsonText(got.Value)
		}
		return fmt.Errorf("upload stopped: %s was set to %s in %s-%s, and the hub %s. What was set before it stays set; nothing was asked of a copy that waits for approval, and the note of what the repository matches was not written. Set it in the hub by hand, or write it in the repository as a value a path function carries, and upload again",
			unescapePath(fieldKey(f)), jsonText(f.Value), component, copy, has)
	}
	return nil
}

// setArgs is cub mini set's arguments for one field in one copy.
func setArgs(component, variant, reason string, f ownField) []string {
	resource, fn := fieldArgs(f)
	args := []string{component, "--variant", variant, "--change-desc", reason}
	if resource != "" {
		args = append(args, "--resource", resource)
	} else {
		args = append(args, "--unit", "app")
	}
	return append(append(args, "--"), fn...)
}

// proposeKustomize is cub mini upload for an app adopted from a Kustomize
// repository: the repository rendered as adopt renders it, what changed in
// the base set there and asked for in each gated copy with a change order of
// its own, taken at once by each copy that waits for nothing, such as staging,
// except where that copy's own value stands; and what each overlay now sets
// differently, set as that copy's own, or, for a gated copy, named with the
// command that sets it with the person's say. What an overlay changes that a
// value cannot carry, such as a resource it adds, is named and left in the
// repository, as adopt leaves it. A dry run works out the same and changes
// nothing.
func proposeKustomize(cub string, c cubclient.Client, component, dir string, variants []string, reason string, dry bool, notePath string) error {
	k, err := readKustomize(dir, false)
	if err != nil {
		return err
	}
	if k == nil {
		return fmt.Errorf("%s was adopted from a Kustomize repository, and %s holds no kustomization: upload the repository's folder, the one adopt took", component, dir)
	}
	var gated, open []string
	workflows := map[string]string{}
	for _, v := range variants {
		if wf, err := approvalWorkflow(c, v); err == nil && wf != "" {
			gated, workflows[v] = append(gated, v), wf
		} else {
			open = append(open, v)
		}
	}
	// What a starter keeps in the hub only is no part of the comparison
	// (kustomize_starter.go).
	hubOnly, missing := startersHubOnly(c, component)
	if missing != "" {
		fmt.Println(hubOnlyLine(missing))
	}
	held, heldDocs := map[string]map[string]ownField{}, map[string][]map[string]any{}
	for _, copy := range append([]string{"base"}, copiesNamed(component, variants)...) {
		if heldDocs[copy], err = heldDocuments(c, component+"-"+copy); err != nil {
			return err
		}
		heldDocs[copy] = withoutHubOnly(heldDocs[copy], k.renders[copy], hubOnly)
		held[copy] = manifestFields(heldDocs[copy])
	}
	var note journal.AdoptedNote
	var hasNote bool
	if notePath != "" {
		note, hasNote = journal.ReadPrivateAdoptedNote(notePath)
		if !hasNote || note.Name != component || len(note.Last) == 0 {
			return fmt.Errorf("no tracking note for %s in %s; use the directory from its adoption", component, notePath)
		}
	} else {
		note, hasNote = journal.ReadAdoptedNote(dir)
	}
	known := hasNote && len(note.Last) > 0
	if !known {
		note = journal.AdoptedNote{Name: component, Last: map[string]map[string]string{}}
	}
	// A copy the key cannot read, such as staging for an agent made before it
	// was given staging, is not compared: its overlay is named and left out.
	var unseen []string
	for copy, o := range k.own {
		if !contains(variants, component+"-"+copy) {
			unseen = append(unseen, fmt.Sprintf("%s, %s-%s's own", o.Dir, component, copy))
			delete(k.own, copy)
		}
	}
	sort.Strings(unseen)
	names := copyNames(k, held)
	namesFromNote(note.Last, held, names)
	notHeldAdded(k, held)
	plan, now := planKustomize(component, k, note, known, held, open)
	plan.refused = append(plan.refused, notSettable(k, component, plan.base, heldDocs["base"])...)
	if len(plan.refused) > 0 {
		return fmt.Errorf("nothing was proposed: %s can be asked for only value by value, and these cannot be:\n  %s\nUpload the rest without them. A resource the base gains or loses needs %s-base changed in the hub as a whole, by a person who may change %s", component, strings.Join(plan.refused, "\n  "), component, component)
	}
	for _, n := range k.notCarried {
		fmt.Printf("Not carried: %s.\n", n)
	}
	notCarried := len(k.notCarried)
	for _, copy := range []string{"live", "staging"} {
		for _, key := range sortedKeys(plan.stays[copy]) {
			notCarried++
			fmt.Printf("Not carried: %s no longer sets %s, and %s has no value for it to go back to, so %s-%s keeps %s = %s until a person takes it out there.\n",
				k.own[copy].Dir, keyLabel(key), k.base, component, copy, keyLabel(key), plan.stays[copy][key])
		}
	}
	if len(k.secrets) > 0 {
		fmt.Printf("Left out: %s. A secret's value does not go into the hub.\n", strings.Join(k.secrets, ", "))
	}
	if len(unseen) > 0 {
		fmt.Printf("Left out: %s. This key cannot read that copy, so what the overlay sets there is not proposed, and nothing in it goes into the base.\n", strings.Join(unseen, "; "))
	}
	if !known && hasNote {
		writes := "this upload writes the note"
		if dry {
			writes = "without --dry-run, this upload writes the note"
		}
		fmt.Printf("%s carries no note of what the repository last rendered, so every field %s holds differently is proposed; %s.\n", filepath.Join(dir, journal.AdoptedFile), component, writes)
	}
	verb := map[bool]string{true: "would have", false: "has"}[dry]
	var lines, own, taken, livesOwn []string
	var crossed []proposed
	// What this upload sets, by copy, to read back once it has set it.
	wasSet := map[string][]ownField{}
	for _, ch := range plan.base {
		lines = append(lines, proposalLine("app", ch.proposed))
		if ch.crossed != "" {
			crossed = append(crossed, ch.proposed)
		}
		if !dry {
			if err := setOnly(cub, setArgs(component, "base", reason, ch.field)); err != nil {
				return fmt.Errorf("setting %s in %s-base: %w", ch.path, component, err)
			}
			wasSet["base"] = append(wasSet["base"], ch.field)
		}
	}
	for _, space := range open {
		taken = append(taken, plan.keeps[space]...)
		for _, ch := range plan.takes[space] {
			if !dry {
				copy := strings.TrimPrefix(space, component+"-")
				if err := setOnly(cub, setArgsIn(names[copy], component, copy, reason, ch.field)); err != nil {
					return fmt.Errorf("the base has %s, and setting it in %s: %w", ch.path, space, err)
				}
				wasSet[copy] = append(wasSet[copy], ch.field)
			}
			taken = append(taken, fmt.Sprintf("%s %s %s now, from %s.", space, verb, k.fieldLabel(ch.field), k.base))
		}
	}
	var copies []string
	for copy := range plan.own {
		copies = append(copies, copy)
	}
	sort.Strings(copies)
	for _, copy := range copies {
		space := component + "-" + copy
		if contains(gated, space) {
			for _, ch := range plan.own[copy] {
				livesOwn = append(livesOwn, k.fieldLabel(ch.field))
			}
			continue
		}
		for _, ch := range plan.own[copy] {
			if !dry {
				if err := setOnly(cub, setArgsIn(names[copy], component, copy, reason, ch.field)); err != nil {
					return fmt.Errorf("setting %s in %s as its own: %w", ch.path, space, err)
				}
				wasSet[copy] = append(wasSet[copy], ch.field)
			}
			if ch.back {
				own = append(own, fmt.Sprintf("%s %s %s again, as %s renders it: %s no longer sets it.", space, verb, k.fieldLabel(ch.field), k.base, k.own[copy].Dir))
				continue
			}
			own = append(own, fmt.Sprintf("%s %s %s, as %s's own, from %s.", space, verb, k.fieldLabel(ch.field), copy, k.own[copy].Dir))
		}
	}
	if len(livesOwn) > 0 {
		var first ownField
		for _, copy := range copies {
			if contains(gated, component+"-"+copy) && len(plan.own[copy]) > 0 {
				// Named as the copy holds it, so that the command finds it.
				first = plan.own[copy][0].field
				if own, ok := names[copy][first.Kind+"/"+first.Name]; ok {
					first.Name = own
				}
				break
			}
		}
		resource, fn := fieldArgs(first)
		where := "--unit app"
		if resource != "" {
			where = "--resource " + resource
		}
		fmt.Printf("Live keeps its own values, which a change to the base does not reach. For what its overlay now says, %s, live changes only by a change you approve, which this proposes:\n  cub mini set %s %s --variant live %s --change-desc WHY\n", strings.Join(livesOwn, ", "), component, strings.Join(fn, " "), where)
	}
	// What was set is read back: a value that did not take stops the upload
	// here, before the note says the hub matches and before live is asked.
	if len(wasSet) > 0 {
		for copy, fields := range wasSet {
			if heldDocs[copy], err = heldDocuments(c, component+"-"+copy); err != nil {
				return err
			}
			heldDocs[copy] = withoutHubOnly(heldDocs[copy], k.renders[copy], hubOnly)
			if err := tookEffect(k, component, copy, fields, heldDocs[copy]); err != nil {
				return err
			}
		}
	}
	// And what the hub holds is compared with what the repository renders,
	// so that an upload does not say they match where they do not: a value
	// changed in the hub since, or something no value carries.
	apart := notAsRendered(k, component, open, heldDocs)
	const sets = "An upload sets what the repository changed since it last matched the hub, value by value, and no more."
	if len(lines) == 0 && len(own) == 0 {
		switch {
		case len(apart) > 0 || notCarried > 0:
			fmt.Println("Nothing to propose: the repository changed nothing an upload sets.")
			for _, line := range apart {
				fmt.Println(line)
			}
			if len(apart) > 0 {
				fmt.Println(sets)
			}
		case len(livesOwn) > 0:
			fmt.Printf("Nothing else to propose: the rest of what the repository renders is what %s has.\n", component)
		default:
			fmt.Printf("Nothing to propose: the repository renders what %s has.\n", component)
		}
		if dry {
			fmt.Println("\nNothing has been changed.")
			return nil
		}
		return writeKustomizeNote(dir, note, now, gated, component, notePath, plan.stays)
	}
	if dry {
		return sayProposal(component, gated, lines, own, taken, crossingNote(component+"-base", crossed))
	}
	for _, line := range own {
		fmt.Println(line)
	}
	for _, line := range apart {
		fmt.Println(line)
	}
	if len(apart) > 0 {
		fmt.Println(sets)
	}
	if err := writeKustomizeNote(dir, note, now, gated, component, notePath, plan.stays); err != nil {
		return err
	}
	if len(lines) == 0 {
		return nil
	}
	if n := crossingNote(component+"-base", crossed); n != "" {
		fmt.Printf("Changed by someone else since the repository last matched %s-base: %s.\n", component, n)
	}
	for _, line := range taken {
		fmt.Println(line)
	}
	for _, v := range gated {
		if _, err := proposeUpload(c, component, v, workflows[v], reason, lines, crossingNote(component+"-base", crossed), nil); err != nil {
			return err
		}
	}
	return nil
}

// copiesNamed is each copy's name, from its Space's.
func copiesNamed(component string, spaces []string) []string {
	var out []string
	for _, s := range spaces {
		out = append(out, strings.TrimPrefix(s, component+"-"))
	}
	return out
}

// writeKustomizeNote keeps in the repository's note what it renders now: the
// base's fields, and each overlay's own, but a gated copy's, which is not set
// by an upload and is named again by the next one until it is.
func writeKustomizeNote(dir string, note journal.AdoptedNote, now map[string]map[string]ownField, gated []string, component, notePath string, stays map[string]map[string]string) error {
	for copy, fields := range now {
		if contains(gated, component+"-"+copy) {
			continue
		}
		note.Last[copy] = fieldText(fields)
		// A field the copy keeps though its overlay sets it no more stays in
		// the note, so that the next upload names it again.
		for key, was := range stays[copy] {
			note.Last[copy][key] = was
		}
	}
	if notePath != "" {
		return journal.WritePrivateAdoptedNote(notePath, note)
	}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		return fmt.Errorf("the note of what the repository matches, %s, could not be written: %w", filepath.Join(dir, journal.AdoptedFile), err)
	}
	return nil
}
