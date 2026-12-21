package promote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A copy in the hub holds the resources of the base, with what its overlay
// changes in them as its own values, each set by one of cub's path functions.
// That carries a value changed or added in a map, and a resource's name, so
// a resource renamed by namePrefix or nameSuffix (kustomize_rename.go); and,
// with set-path, an element of a list of plain values, a fraction and a value
// whose type changes, and a list the base does not have; and a resource an
// overlay adds, whole, with upsert-resources (kustomize_added.go). It does not
// carry a resource left out, a field taken out, a list the base has made
// longer or shorter, or an empty map. An
// overlay that does any of these is not what its copy would hold, so adopt
// refuses it by name before it writes anything, and an upload names it.

// unheld is one thing an overlay does that its copy cannot hold.
type unheld struct {
	Overlay string // the overlay's folder
	Op      string // "adds" or "leaves out" for a whole resource, named in Object; nothing for a change inside one
	Object  string // the resource, as Kind/name
	What    string // what it does, after the folder's name: "adds ConfigMap/x"
	Stays   string // what that leaves, for an app the hub already holds: "which stays in the repository"
	Where   string // the kustomization field that does it and the file it is in, as far as the files say
	Todo    string // what the person can do
}

// line is how an upload names it: the app is in the hub, and stays as it is.
func (u unheld) line() string { return u.Overlay + " " + u.What + ", " + u.Stays }

// refusal is how adopt names it: what, where, and what to do.
func (u unheld) refusal() string {
	return fmt.Sprintf("%s %s (%s). %s", u.Overlay, u.What, u.Where, u.Todo)
}

// overlayDiff compares one resource as the base renders it with the same
// resource as an overlay renders it: the values the overlay sets, which a
// path function carries, the paths it leaves as the base has them, and what
// it does that no value carries.
type overlayDiff struct {
	typ, kind, name, key string
	fields               []ownField
	same                 []string
	not                  []unheld
}

func pathKey(path, k string) string {
	k = strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), ".", "~1")
	if path == "" {
		return k
	}
	return path + "." + k
}

func sortedAnyKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// scalarKind is what kind of value a scalar is, as a person would say it.
func scalarKind(v any) string {
	switch v.(type) {
	case string:
		return "text"
	case bool:
		return "true or false"
	case int, int64, int32, uint64, float64:
		return "number"
	case nil:
		return "null"
	}
	return "other"
}

func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func (d *overlayDiff) cannot(what, stays, todo string) {
	d.not = append(d.not, unheld{What: what, Stays: stays, Todo: todo})
}

func (d *overlayDiff) walk(path string, b, o any) {
	at := unescapePath(path)
	switch ov := o.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok {
			d.cannot(fmt.Sprintf("makes %s of %s a map, where the base has a value or a list", at, d.key), "so the copy keeps what the base has", "Give it the same shape in the base and the overlay.")
			return
		}
		for _, k := range sortedAnyKeys(ov) {
			if x, has := bv[k]; has {
				d.walk(pathKey(path, k), x, ov[k])
			} else {
				d.add(pathKey(path, k), ov[k])
			}
		}
		for _, k := range sortedAnyKeys(bv) {
			if _, has := ov[k]; !has {
				d.gone(pathKey(path, k), bv[k])
			}
		}
	case []any:
		bv, ok := b.([]any)
		switch {
		case !ok:
			d.cannot(fmt.Sprintf("makes %s of %s a list, where the base has a value or a map", at, d.key), "so the copy keeps what the base has", "Give it the same shape in the base and the overlay.")
		case len(ov) > len(bv):
			d.cannot(fmt.Sprintf("makes the list %s of %s longer, %d elements where the base has %d", at, d.key, len(ov), len(bv)), "so the copy keeps the elements the base has",
				"Add the element in the base, where every copy has it, or take it out of the overlay.")
		case len(ov) < len(bv):
			d.cannot(fmt.Sprintf("makes the list %s of %s shorter, %d elements where the base has %d", at, d.key, len(ov), len(bv)), "so the copy keeps the elements the base has",
				"Take the element out of the base, or keep it in the overlay.")
		default:
			for i := range ov {
				d.walk(path+"."+strconv.Itoa(i), bv[i], ov[i])
			}
		}
	default:
		switch b.(type) {
		case map[string]any, []any:
			d.cannot(fmt.Sprintf("makes %s of %s a single value, where the base has a map or a list", at, d.key), "so the copy keeps what the base has", "Give it the same shape in the base and the overlay.")
			return
		}
		if jsonText(b) == jsonText(o) {
			d.same = append(d.same, path)
			return
		}
		if was, now := scalarKind(b), scalarKind(o); was != now && (was == "null" || now == "null") {
			d.cannot(fmt.Sprintf("changes %s of %s from %s to %s, %s to %s, and the hub does not change a value's type", at, d.key, was, now, jsonText(b), jsonText(o)), "so the copy keeps the base's value",
				"Write the value the same way in the base and the overlay.")
			return
		}
		d.set(path, o, scalarKind(b) != scalarKind(o))
	}
}

// add is a path the overlay has and the base does not. A path function makes
// the maps a new value needs; it makes no list and no empty map.
func (d *overlayDiff) add(path string, v any) {
	at := unescapePath(path)
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 {
			d.cannot(fmt.Sprintf("adds %s to %s as an empty map", at, d.key), "which the copy does not get", "Add it in the base, where every copy has it, or take it out of the overlay.")
			return
		}
		for _, k := range sortedAnyKeys(t) {
			d.add(pathKey(path, k), t[k])
		}
	case []any:
		// Set whole, with set-path: the copy owns the list it adds.
		d.fields = append(d.fields, ownField{Type: d.typ, Kind: d.kind, Name: d.name, Path: path, Value: t})
	default:
		d.set(path, v, false)
	}
}

// gone is a path the base has and the overlay does not.
func (d *overlayDiff) gone(path string, v any) {
	out := map[string]any{}
	leaves(v, path, out)
	if len(out) == 0 {
		out[path] = nil
	}
	paths := make([]string, 0, len(out))
	for p := range out {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		d.cannot("takes "+unescapePath(p)+" out of "+d.key, "which stays as the base has it", "Give it a value in the overlay, or take it out of the base.")
	}
}

// set is a value the overlay sets: text, a number, or true or false, of the
// type the base has there or, retyped, of another (fieldArgs sets each).
func (d *overlayDiff) set(path string, v any, retyped bool) {
	at := unescapePath(path)
	switch v.(type) {
	case string, bool, int, int64, int32, uint64, float64:
	case nil:
		d.cannot(fmt.Sprintf("sets %s of %s to null", at, d.key), "so the copy keeps what the base has", "Give it a value, or leave it out of the base and the overlay.")
		return
	default:
		d.cannot(fmt.Sprintf("sets %s of %s to %v, which is neither text, a number nor true or false", at, d.key, v), "so the copy keeps what the base has", "Write it as text, in quotes.")
		return
	}
	d.fields = append(d.fields, ownField{Type: d.typ, Kind: d.kind, Name: d.name, Path: path, Value: v, Retyped: retyped})
}

// kustomizationIn is a folder's kustomization, read as it is written, and its
// file, relative to the repository.
func kustomizationIn(root, folder string) (map[string]any, string) {
	kf := kustomizationFile(filepath.Join(root, folder))
	if kf == "" {
		return nil, ""
	}
	b, err := os.ReadFile(kf)
	if err != nil {
		return nil, ""
	}
	var k map[string]any
	if yaml.Unmarshal(b, &k) != nil {
		return nil, ""
	}
	return k, filepath.Join(folder, filepath.Base(kf))
}

// overlayTree is the overlay's kustomization and those of the folders it
// builds on inside the repository, the base and what the base builds on left
// out: where to look for what the overlay does that the base does not.
func overlayTree(root, overlay, base string) []string {
	var out []string
	seen := map[string]bool{filepath.Clean(base): true}
	var visit func(folder string)
	visit = func(folder string) {
		folder = filepath.Clean(folder)
		if seen[folder] || strings.HasPrefix(folder, "..") {
			return
		}
		seen[folder] = true
		k, _ := kustomizationIn(root, folder)
		if k == nil {
			return
		}
		out = append(out, folder)
		for _, field := range []string{"resources", "bases", "components"} {
			for _, v := range list(k, field) {
				p := text(v)
				if p == "" || strings.Contains(p, "://") || filepath.IsAbs(p) {
					continue
				}
				if st, err := os.Stat(filepath.Join(root, folder, p)); err == nil && st.IsDir() {
					visit(filepath.Join(folder, p))
				}
			}
		}
	}
	visit(overlay)
	return out
}

// whereSet is the first of the fields a kustomization of the overlay sets,
// with its file: "patches in overlays/prod/kustomization.yaml".
func whereSet(root, overlay, base string, fields ...string) string {
	for _, folder := range overlayTree(root, overlay, base) {
		k, file := kustomizationIn(root, folder)
		for _, f := range fields {
			if k[f] != nil {
				return f + " in " + file
			}
		}
	}
	return "in a kustomization " + overlay + " builds on, outside " + base
}

// whereAdded is the field and the file that add a resource to an overlay: a
// file its resources name, or a generator.
func whereAdded(root, overlay, base, kind, name string) string {
	for _, folder := range overlayTree(root, overlay, base) {
		k, file := kustomizationIn(root, folder)
		if kind == "ConfigMap" {
			for _, g := range list(k, "configMapGenerator") {
				if n := str(g, "name"); n != "" && (strings.HasSuffix(name, n) || strings.Contains(name, n+"-")) {
					return "configMapGenerator in " + file
				}
			}
		}
		for _, v := range list(k, "resources") {
			p := filepath.Join(root, folder, text(v))
			if st, err := os.Stat(p); err != nil || st.IsDir() {
				continue
			}
			b, _ := os.ReadFile(p)
			docs, _ := documents(b)
			for _, d := range docs {
				if dk, dn := kindName(d); dk == kind && dn != "" && strings.Contains(name, dn) {
					return "resources in " + file + ", which names " + filepath.Join(folder, text(v))
				}
			}
		}
	}
	return whereSet(root, overlay, base, "components", "configMapGenerator", "resources")
}

// renamedBy is the field of the overlay's kustomizations that renames every
// resource, and its file; or nothing.
func renamedBy(root, overlay, base string) (field, file string) {
	for _, folder := range overlayTree(root, overlay, base) {
		k, f := kustomizationIn(root, folder)
		for _, field := range []string{"namePrefix", "nameSuffix"} {
			if s, _ := k[field].(string); s != "" {
				return field, f
			}
		}
	}
	return "", ""
}

// overlayDifferences is what an overlay sets differently from the base, field
// by field, in the resources both hold; the paths it renders as the base
// does, by fieldKey; and what it does that its copy cannot hold. A namespace
// set on every resource is one field. generators are the configMapGenerator
// names the checkout declares: a ConfigMap one of them makes is the same
// resource under whatever name its contents give it.
func overlayDifferences(base, overlay []map[string]any, generators map[string]bool, ren renaming) ([]ownField, map[string]bool, []unheld) {
	baseNames := map[string]bool{}
	for _, d := range base {
		kind, name := kindName(d)
		baseNames[kind+"/"+name] = true
	}
	// A resource the overlay renames is paired with the base's under the
	// name it has there, when the base has one: its name is then one more
	// value the copy sets.
	byKey := func(docs []map[string]any, renamed bool) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, d := range docs {
			kind, name := kindName(d)
			if kind == "Secret" {
				continue
			}
			if renamed && !ren.none() {
				if b := ren.original(name); baseNames[kind+"/"+b] || (kind == "ConfigMap" && b != name) {
					name = b
				}
			}
			key := kind + "/" + name
			if kind == "ConfigMap" {
				for generator := range generators {
					if suffix, ok := strings.CutPrefix(name, generator+"-"); ok && generatedSuffix.MatchString(suffix) {
						key = "ConfigMap/@generator/" + generator
					}
				}
				// One generated with disableNameSuffixHash has the
				// generator's name alone.
				if generators[name] {
					key = "ConfigMap/@generator/" + name
				}
			}
			// An ambiguous association is not safe to carry.
			if out[key] != nil {
				key = kind + "/" + name
			}
			out[key] = d
		}
		return out
	}
	named := func(d map[string]any) string {
		kind, name := kindName(d)
		return kind + "/" + name
	}
	b, o := byKey(base, false), byKey(overlay, true)
	var fields []ownField
	var not []unheld
	same := map[string]bool{}
	nsFields := 0
	namespaces := map[string]bool{}
	for _, key := range sortedDocKeys(o) {
		od := o[key]
		bd, ok := b[key]
		if !ok {
			// The copy holds it whole, as its own (kustomize_added.go).
			typ, _ := identity(od)
			fields = append(fields, addedResource(typ, od))
			continue
		}
		typ, _ := identity(od)
		kind, name := kindName(bd)
		d := overlayDiff{typ: typ, kind: kind, name: name, key: kind + "/" + name}
		d.walk("", bd, od)
		for _, f := range d.fields {
			if f.Path == "metadata.namespace" {
				namespaces[fmt.Sprint(f.Value)] = true
				nsFields++
			}
		}
		fields = append(fields, d.fields...)
		not = append(not, d.not...)
		for _, p := range d.same {
			same[kind+"/"+name+"/"+p] = true
		}
	}
	for _, key := range sortedDocKeys(b) {
		if _, ok := o[key]; !ok {
			not = append(not, unheld{Op: "leaves out", Object: named(b[key]), What: "leaves out " + named(b[key]), Stays: "which the copy keeps", Todo: "Take it out of the base, or keep it in the overlay."})
		}
	}
	// Counted over what the copy holds, which is the base's resources: one
	// the overlay adds is not carried, and its namespace with it.
	if len(namespaces) == 1 && nsFields == len(b) {
		var ns string
		for ns = range namespaces {
		}
		var rest []ownField
		for _, f := range fields {
			if f.Path != "metadata.namespace" {
				rest = append(rest, f)
			}
		}
		fields = append(rest, ownField{Path: namespaceField, Value: ns})
	}
	// The namespace last: it is set on everything, once the fields of each
	// resource are its own.
	sort.Slice(fields, func(i, j int) bool {
		a, c := fields[i], fields[j]
		if (a.Path == namespaceField) != (c.Path == namespaceField) {
			return c.Path == namespaceField
		}
		if a.Kind != c.Kind {
			return a.Kind < c.Kind
		}
		if a.Name != c.Name {
			return a.Name < c.Name
		}
		return a.Path < c.Path
	})
	sort.SliceStable(not, func(i, j int) bool { return not[i].What < not[j].What })
	return fields, same, not
}

func sortedDocKeys(m map[string]map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// placed says, for each thing an overlay does that its copy cannot hold,
// which overlay, and which kustomization field and file do it. An overlay
// that sets namePrefix or nameSuffix renames every resource: that is said
// once, in place of each resource it then seems to add and to leave out.
func placed(root, overlay, base string, not []unheld) []unheld {
	var adds, leaves, rest []unheld
	for _, u := range not {
		u.Overlay = overlay
		switch u.Op {
		case "adds":
			kind, name, _ := strings.Cut(u.Object, "/")
			u.Where = whereAdded(root, overlay, base, kind, name)
			adds = append(adds, u)
		case "leaves out":
			u.Where = whereSet(root, overlay, base, "patches", "patchesStrategicMerge", "patchesJson6902")
			leaves = append(leaves, u)
		default:
			u.Where = whereSet(root, overlay, base, "patches", "patchesStrategicMerge", "patchesJson6902", "replacements", "components")
			rest = append(rest, u)
		}
	}
	if field, file := renamedBy(root, overlay, base); field != "" && len(adds) > 0 && len(leaves) > 0 {
		was, now := leaves[0].Object, adds[0].Object
		kind, name, _ := strings.Cut(was, "/")
		for _, a := range adds {
			if strings.HasPrefix(a.Object, kind+"/") && strings.Contains(a.Object, name) {
				now = a.Object
				break
			}
		}
		baseFile := filepath.Join(base, "kustomization.yaml")
		if _, f := kustomizationIn(root, base); f != "" {
			baseFile = f
		}
		renamed := unheld{Overlay: overlay, What: fmt.Sprintf("renames every resource with %s, such as %s to %s", field, was, now), Stays: "while the copy keeps the names the base has",
			Where: field + " in " + file, Todo: fmt.Sprintf("Set %s in %s, where every copy has it, or take it out of the overlay.", field, baseFile)}
		return append([]unheld{renamed}, rest...)
	}
	return append(append(adds, leaves...), rest...)
}

// notHeld refuses an adoption whose copies would not be what their overlays
// render, before anything is written.
func notHeld(name string, k *kustomizeApp) error {
	if len(k.unheld) == 0 {
		return nil
	}
	var lines []string
	for _, u := range k.unheld {
		lines = append(lines, "  "+u.refusal())
	}
	return fmt.Errorf("nothing was adopted: a copy of %s in the hub holds the resources of %s, with what its overlay changes in them as the copy's own values. This is more than a copy can hold:\n%s\nThe hub and your files are as they were", name, k.base, strings.Join(lines, "\n"))
}

// copyDifference is the first difference between what a folder renders,
// Secrets left out as adopt leaves them out, and what the hub's copy of it
// holds; or nothing.
func copyDifference(rendered []map[string]any, held map[objRef]map[string]any) string {
	want := map[objRef]map[string]any{}
	for _, d := range rendered {
		if r := refOf(d); r.Kind != "Secret" && r.Kind != "" {
			want[r] = d
		}
	}
	var refs []objRef
	for r := range want {
		refs = append(refs, r)
	}
	for r := range held {
		if want[r] == nil {
			refs = append(refs, r)
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	for _, r := range refs {
		switch {
		case held[r] == nil:
			return fmt.Sprintf("%s is rendered, and the copy does not hold it", r)
		case want[r] == nil:
			return fmt.Sprintf("the copy holds %s, which is not rendered", r)
		}
		if d := valueDifference("", want[r], held[r]); d != "" {
			return fmt.Sprintf("%s: %s", r, d)
		}
	}
	return ""
}

// valueDifference is the first path at which two documents differ, by shape,
// by type or by value. The hub's own annotations are no part of a copy.
func valueDifference(path string, rendered, held any) string {
	at := strings.TrimPrefix(path, ".")
	rm, rok := rendered.(map[string]any)
	hm, hok := held.(map[string]any)
	if rok && hok {
		keys := sortedAnyKeys(rm)
		for _, k := range sortedAnyKeys(hm) {
			if _, ok := rm[k]; !ok {
				keys = append(keys, k)
			}
		}
		for _, k := range keys {
			p := path + "." + k
			if hubOwnField(strings.TrimPrefix(pathKey(strings.TrimPrefix(path, "."), k), ".")) {
				continue
			}
			rv, rin := rm[k]
			hv, hin := hm[k]
			switch {
			case !hin:
				return strings.TrimPrefix(p, ".") + " is rendered as " + jsonText(rv) + ", and the copy has none"
			case !rin:
				if m, ok := hv.(map[string]any); ok && k == "annotations" && onlyHubOwn(m) {
					continue
				}
				return strings.TrimPrefix(p, ".") + " is " + jsonText(hv) + " in the copy, and is not rendered"
			}
			if d := valueDifference(p, rv, hv); d != "" {
				return d
			}
		}
		return ""
	}
	rl, rok := rendered.([]any)
	hl, hok := held.([]any)
	if rok && hok {
		if len(rl) != len(hl) {
			return fmt.Sprintf("%s has %d elements as rendered, and %d in the copy", at, len(rl), len(hl))
		}
		for i := range rl {
			if d := valueDifference(path+"."+strconv.Itoa(i), rl[i], hl[i]); d != "" {
				return d
			}
		}
		return ""
	}
	if r, h := jsonText(rendered), jsonText(held); r != h {
		return fmt.Sprintf("%s is rendered as %s, and the copy has %s", at, r, h)
	}
	return ""
}

func onlyHubOwn(annotations map[string]any) bool {
	for k := range annotations {
		if !strings.HasPrefix(k, "confighub.com/") {
			return false
		}
	}
	return true
}

// adoptedAsRendered reads the base and each copy back from the hub and
// compares each with what its folder renders. It is the check that holds
// whatever an overlay does: adopt says it adopted an app only once the hub
// holds what kustomize renders.
func adoptedAsRendered(c cubclient.Client, name string, k *kustomizeApp, parallel bool) error {
	checkCopy := func(copy string) error {
		folder, rendered := k.base, k.renders["base"]
		if o, ok := k.own[copy]; ok {
			folder, rendered = o.Dir, k.renders[copy]
		}
		_, held, err := heldObjects(c, name+"-"+copy)
		if err != nil {
			return fmt.Errorf("%s-%s could not be read back to compare it with what %s renders: %v", name, copy, folder, err)
		}
		if d := copyDifference(rendered, held); d != "" {
			return fmt.Errorf("%s-%s did not come to hold what %s renders: %s", name, copy, folder, d)
		}
		return nil
	}
	copies := []string{"base", "staging", "live"}
	if parallel {
		results := make([]chan error, len(copies))
		for i, copy := range copies {
			results[i] = make(chan error, 1)
			go func(result chan<- error) { result <- checkCopy(copy) }(results[i])
		}
		var failures []error
		for _, result := range results {
			failures = append(failures, <-result)
		}
		return errors.Join(failures...)
	}
	for _, copy := range copies {
		if err := checkCopy(copy); err != nil {
			return err
		}
	}
	return nil
}

// madeByAdopt is what an adoption of a Kustomize repository makes in a hub.
type madeByAdopt struct {
	c            cubclient.Client
	name         string
	hadWorkflows bool // the Space the approval workflow goes in was there before
	hadApproval  bool // the named approval workflow was there before
}

func beforeAdopt(c cubclient.Client, name string) madeByAdopt {
	_, err := c.Run("space", "get", "workflows")
	made := madeByAdopt{c: c, name: name, hadWorkflows: err == nil}
	if made.hadWorkflows {
		_, err := c.Run("changeworkflow", "get", "--space", "workflows", name+"-live-approval")
		made.hadApproval = err == nil
	}
	return made
}

// remove takes out of the hub what an adoption that did not finish made, the
// copies before the base they are made from, and says what it could not
// remove, or nothing.
func (m madeByAdopt) remove() string {
	has := func(args ...string) bool {
		_, err := m.c.Run(args...)
		return err == nil
	}
	var left []string
	for _, copy := range []string{"staging", "live", "base"} {
		space := m.name + "-" + copy
		if !has("space", "get", space) {
			continue
		}
		if _, err := m.c.Run("space", "delete", "--recursive", "--detach", space); err != nil {
			left = append(left, "the Space "+space)
		}
	}
	// The Component allows the workflow, so it goes first.
	if has("component", "get", m.name) {
		if _, err := m.c.Run("component", "delete", m.name); err != nil {
			left = append(left, "the Component "+m.name)
		}
	}
	workflow := m.name + "-live-approval"
	if !m.hadApproval && has("changeworkflow", "get", "--space", "workflows", workflow) {
		if _, err := m.c.Run("changeworkflow", "delete", "--space", "workflows", workflow); err != nil {
			left = append(left, "the workflow workflows/"+workflow)
		}
	}
	if !m.hadWorkflows && has("space", "get", "workflows") {
		// Made for this app's workflow. A Space that holds another by now is
		// not deleted: without --recursive, cub refuses.
		_, _ = m.c.Run("space", "delete", "workflows")
	}
	if len(left) == 0 {
		return "What it had made in the hub was removed"
	}
	return "Left in the hub, to delete by hand: " + strings.Join(left, ", ")
}
