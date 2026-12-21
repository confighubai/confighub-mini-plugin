package promote

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// seenKey is the annotation on an app's base Space that holds what the app
// looked like when cub mini adopt, set, upload or require-approval last
// finished: each Unit's head revision and each approval rule's hash. What
// differs from it when one of them next starts was changed in between, with
// plain cub or anything else, and is kept and said.
const seenKey = "mini.confighub.com/setup-seen"

type seenState struct {
	Units map[string]int    `json:"units"`
	Rules map[string]string `json:"rules"`
	Kept  []keptChange      `json:"kept,omitempty"`
}

// keptChange is one thing changed outside those commands: an approval rule,
// a value in the base (the app's pattern), or a value in a copy.
type keptChange struct {
	Kind      string `json:"kind"`
	Space     string `json:"space,omitempty"`
	Unit      string `json:"unit,omitempty"`
	Type      string `json:"type,omitempty"`
	Resource  string `json:"resource,omitempty"`
	Path      string `json:"path,omitempty"`
	Value     string `json:"value,omitempty"`
	Protected bool   `json:"protected,omitempty"`
	Rule      string `json:"rule,omitempty"`
	Hash      string `json:"hash,omitempty"`
}

func (k keptChange) same(o keptChange) bool {
	return k.Kind == o.Kind && k.Space == o.Space && k.Unit == o.Unit && k.Type == o.Type && k.Resource == o.Resource && k.Path == o.Path && k.Rule == o.Rule
}

func (k keptChange) String() string {
	if k.Kind == "rule" {
		return "the approval rule " + k.Rule
	}
	kind := k.Type[strings.LastIndex(k.Type, "/")+1:]
	name := k.Resource[strings.LastIndex(k.Resource, "/")+1:]
	what := fmt.Sprintf("%s %s %s = %s", kind, name, k.Path, k.Value)
	if k.Value == "<nil>" {
		what = fmt.Sprintf("%s %s %s taken out", kind, name, k.Path)
	}
	if k.Kind == "pattern" {
		return fmt.Sprintf("the pattern, %s: %s", k.Space, what)
	}
	if k.Protected {
		return fmt.Sprintf("%s's own value: %s", k.Space, what)
	}
	return fmt.Sprintf("%s: %s", k.Space, what)
}

// Outside is what was changed in an app since cub mini last changed it, read
// before a command runs, to be said once the command has kept it.
type Outside struct {
	c    cubclient.Client
	app  string
	kept []keptChange
	ok   bool
}

// appState reads each Unit's head revision and each allowed rule's hash, and
// which Space is the base.
func appState(c cubclient.Client, app string) (seenState, cubclient.Object, error) {
	st := seenState{Units: map[string]int{}, Rules: map[string]string{}}
	comp, err := c.Object("Component", "component", "get", app)
	if err != nil {
		return st, nil, err
	}
	allowed := map[string]bool{}
	for _, id := range list(comp, "AllowedChangeWorkflowIDs") {
		allowed[text(id)] = true
	}
	if workflows, err := rows(c, "changeworkflow", "list", "--space", "*"); err == nil {
		for _, row := range workflows {
			wf := unwrapped(row, "ChangeWorkflow")
			if allowed[cubclient.String(wf, "ChangeWorkflowID")] {
				st.Rules[firstOf(cubclient.String(object(row, "Space"), "Slug"), "workflows")+"/"+cubclient.String(wf, "Slug")] = cubclient.String(wf, "Hash")
			}
		}
	}
	spaces, err := rows(c, "space", "list")
	if err != nil {
		return st, nil, err
	}
	componentID := cubclient.String(comp, "ComponentID")
	var base cubclient.Object
	copies := map[string]bool{}
	for _, row := range spaces {
		sp := unwrapped(row, "Space")
		if cubclient.String(sp, "ComponentID") != componentID {
			continue
		}
		slug := cubclient.String(sp, "Slug")
		if str(sp, "Labels", "Variant") == "base" || (base == nil && slug == app+"-base") {
			base = sp
		}
		copies[slug] = false
	}
	if base == nil {
		return st, nil, fmt.Errorf("%s has no base", app)
	}
	// One joined list covers the app's copies. Older clients and scoped
	// accounts may only return part of it. Read each missing copy directly.
	if len(copies) > 1 && componentID != "" {
		units, err := rows(c, "unit", "list", "--space", "*", "--where", "Space.ComponentID = "+quoted([]string{componentID}))
		if err == nil {
			for _, row := range units {
				slug := str(row, "Space", "Slug")
				unit := str(row, "Unit", "Slug")
				if _, ours := copies[slug]; ours && unit != "" {
					copies[slug] = true
					st.Units[slug+"/"+unit] = cubclient.Number(object(row, "Unit"), "HeadRevisionNum")
				}
			}
		}
	}
	for slug, read := range copies {
		if read {
			continue
		}
		units, err := rows(c, "unit", "list", "--space", slug)
		if err != nil {
			return st, nil, err
		}
		for _, row := range units {
			u := unwrapped(row, "Unit")
			st.Units[slug+"/"+cubclient.String(u, "Slug")] = cubclient.Number(u, "HeadRevisionNum")
		}
	}
	return st, base, nil
}

// The hub refuses an annotation longer than 1024 characters, so the note is
// kept in pieces: seenKey, then seenKey-1, seenKey-2 and so on.
const seenPiece = 900

func readSeen(base cubclient.Object) (seenState, bool) {
	var st seenState
	ann := object(base, "Annotations")
	note := cubclient.String(ann, seenKey)
	for i := 1; ; i++ {
		piece := cubclient.String(ann, fmt.Sprintf("%s-%d", seenKey, i))
		if piece == "" {
			break
		}
		note += piece
	}
	return st, note != "" && json.Unmarshal([]byte(note), &st) == nil
}

// noteSeen keeps the app as it is now as what cub mini last left. It is a
// note, so a key that may not write it loses nothing but the note.
func noteSeen(c cubclient.Client, app string, kept []keptChange) {
	st, base, err := appState(c, app)
	if err != nil {
		return
	}
	writeSeen(c, base, st, kept)
}

// Save the heads and workflow hashes we actually compared. Taking a second
// snapshot here could mark a concurrent change as already seen.
func writeSeen(c cubclient.Client, base cubclient.Object, st seenState, kept []keptChange) {
	st.Kept = kept
	b, _ := json.Marshal(st)
	values := map[string]any{}
	note, n := string(b), 0
	for ; len(note) > 0; n++ {
		key := seenKey
		if n > 0 {
			key = fmt.Sprintf("%s-%d", seenKey, n)
		}
		cut := min(len(note), seenPiece)
		values[key], note = note[:cut], note[cut:]
	}
	// Pieces left from a longer note are taken away.
	for key := range object(base, "Annotations") {
		if _, written := values[key]; !written && strings.HasPrefix(key, seenKey+"-") {
			values[key] = nil
		}
	}
	_ = annotate(c, cubclient.String(base, "Slug"), values)
}

// fieldsOf reads a Unit's fields as blame gives them: what set each, in
// which revision, its value and whether it is kept as the Unit's own.
func fieldsOf(c cubclient.Client, key string) ([]map[string]any, error) {
	space, unit, _ := strings.Cut(key, "/")
	return rows(c, "unit", "blame", unit, "--space", space)
}

// A promotion or a clone carries a value from another Unit, where it was set;
// only a value set on this Unit itself is a change made here.
func setHere(source string) bool {
	for _, carried := range []string{"Clone", "Upgrade", "Merge", "Promote", "Link", "Resolve"} {
		if strings.Contains(source, carried) {
			return false
		}
	}
	return true
}

// OutsideChanges reads what was changed in the app since cub mini last
// changed it. An app with no note yet has none: its first note is written
// when the command finishes.
func OutsideChanges(cub, app string) *Outside {
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if app == "" || config == "" || context == "" {
		return nil
	}
	o := &Outside{c: cubclient.Client{Cub: cub, Config: config, Context: context}, app: app}
	now, base, err := appState(o.c, app)
	if err != nil {
		return nil
	}
	prev, had := readSeen(base)
	o.ok = true
	if !had {
		return o
	}
	o.kept = prev.Kept
	put := func(k keptChange) {
		for i := range o.kept {
			if o.kept[i].same(k) {
				o.kept[i] = k
				return
			}
		}
		o.kept = append(o.kept, k)
	}
	for rule, hash := range now.Rules {
		if old, known := prev.Rules[rule]; known && old != hash {
			put(keptChange{Kind: "rule", Rule: rule, Hash: hash})
		}
	}
	var units []string
	for key, rev := range now.Units {
		if old, known := prev.Units[key]; known && rev > old {
			units = append(units, key)
		}
	}
	sort.Strings(units)
	for _, key := range units {
		fields, err := fieldsOf(o.c, key)
		if err != nil {
			continue
		}
		space, unit, _ := strings.Cut(key, "/")
		for _, f := range fields {
			chain := list(f, "Chain")
			if cubclient.String(f, "Path") == "" || len(chain) == 0 {
				continue
			}
			first, _ := chain[0].(map[string]any)
			if cubclient.Number(first, "RevisionNum") <= prev.Units[key] || !setHere(cubclient.String(first, "Source")) {
				continue
			}
			protected := isBlameMapProtected(f)
			kind := "value"
			if space == cubclient.String(base, "Slug") {
				kind = "pattern"
			}
			put(keptChange{Kind: kind, Space: space, Unit: unit, Type: cubclient.String(f, "ResourceType"), Resource: cubclient.String(f, "ResourceName"),
				Path: cubclient.String(f, "Path"), Value: fmt.Sprint(f["Value"]), Protected: protected})
		}
	}
	return o
}

// Say prints, after the command, each outside change that is still as it was
// made, and names any the command left otherwise. Then it notes the app as it
// is now.
func (o *Outside) Say(w io.Writer) {
	if o == nil || !o.ok {
		return
	}
	now, base, err := appState(o.c, o.app)
	if err != nil {
		return
	}
	fields := map[string][]map[string]any{}
	var kept []keptChange
	var lost []string
	for _, k := range o.kept {
		if k.Kind == "rule" {
			if now.Rules[k.Rule] == k.Hash {
				kept = append(kept, k)
			} else {
				lost = append(lost, k.String()+" was changed again")
			}
			continue
		}
		key := k.Space + "/" + k.Unit
		if _, read := fields[key]; !read {
			fields[key], _ = fieldsOf(o.c, key)
		}
		holds := "is no longer there"
		for _, f := range fields[key] {
			if cubclient.String(f, "ResourceType") != k.Type || cubclient.String(f, "ResourceName") != k.Resource || cubclient.String(f, "Path") != k.Path {
				continue
			}
			protected := isBlameMapProtected(f)
			switch {
			case fmt.Sprint(f["Value"]) != k.Value:
				holds = "is now " + fmt.Sprint(f["Value"])
			case k.Protected && !protected:
				holds = "is no longer kept as the copy's own"
			default:
				holds = ""
			}
		}
		if holds == "" {
			kept = append(kept, k)
		} else {
			lost = append(lost, k.String()+" "+holds)
		}
	}
	if len(kept) > 0 {
		fmt.Fprintf(w, "Kept, as changed with cub since cub mini last changed %s:\n", o.app)
		for _, k := range kept {
			fmt.Fprintf(w, "  %s\n", k)
		}
	}
	for _, l := range lost {
		fmt.Fprintf(w, "No longer as changed with cub: %s.\n", l)
	}
	writeSeen(o.c, base, now, kept)
}

// AppNamed is the app a set, upload or require-approval command is for, read
// from its arguments as the command reads them; "" for a dry run or when no
// app can be named, which reads and says nothing.
func AppNamed(command string, args []string) string {
	values := map[string]bool{"--change-desc": true, "--reason": true, "--unit": true, "--resource": true, "--variant": true, "--changeset": true, "--component": true,
		"--target": true, "--namespace": true, "--from": true}
	var pos []string
	component := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			i = len(args)
		case a == "--dry-run" || a == "--help" || a == "-h":
			return ""
		case strings.HasPrefix(a, "--component="):
			component = strings.TrimPrefix(a, "--component=")
		case a == "--component" && i+1 < len(args):
			component = args[i+1]
			i++
		case values[a]:
			i++
		case strings.HasPrefix(a, "-"):
		default:
			pos = append(pos, a)
		}
	}
	if command != "upload" {
		if len(pos) == 0 {
			return ""
		}
		return pos[0]
	}
	if component != "" {
		return component
	}
	if len(pos) == 0 {
		return ""
	}
	if name := adoptedComponent(pos[0]); name != "" {
		return name
	}
	if abs, err := filepath.Abs(pos[0]); err == nil {
		return strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	}
	return ""
}
