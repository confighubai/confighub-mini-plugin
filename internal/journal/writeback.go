package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// A KeptFile says which file in a folder a Component was kept from, so that its
// merged version can be written back there.
type KeptFile struct {
	Component string `json:"component"`
	File      string `json:"file"` // relative to the folder
	Unit      string `json:"unit"`
	Variant   string `json:"variant"`
}

func keptPath(project string) string { return filepath.Join(Dir(), key(project), "kept.json") }

// RecordKept notes the file a Component was kept from.
func RecordKept(project string, k KeptFile) error {
	all := KeptFiles(project)
	all[k.Component] = k
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(keptPath(project)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(keptPath(project), append(b, '\n'), 0o600)
}

func namesPath(project string) string { return filepath.Join(Dir(), key(project), "components.json") }

// ComponentFile is the file of this folder a Component name was taken for,
// or "" when none has taken it. A name kept as the agent worked counts too.
func ComponentFile(project, name string) string {
	names := map[string]string{}
	if b, err := os.ReadFile(namesPath(project)); err == nil {
		_ = json.Unmarshal(b, &names)
	}
	if f, ok := names[name]; ok {
		return f
	}
	return KeptFiles(project)[name].File
}

// ClaimComponent notes that a Component name is this file's.
func ClaimComponent(project, name, file string) error {
	names := map[string]string{}
	if b, err := os.ReadFile(namesPath(project)); err == nil {
		_ = json.Unmarshal(b, &names)
	}
	if names[name] == file {
		return nil
	}
	names[name] = file
	b, err := json.MarshalIndent(names, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(namesPath(project)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(namesPath(project), append(b, '\n'), 0o600)
}

// KeptFiles lists the Components kept from a folder's files, by name.
func KeptFiles(project string) map[string]KeptFile {
	out := map[string]KeptFile{}
	if b, err := os.ReadFile(keptPath(project)); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// Patch writes the values of merged, a Component's data as the hub has it, into
// current, the file in the folder, and returns the file and what changed in it.
// The hub's copy has the reasons as comments and keys of its own, so it is not
// copied over the file: each value that differs is changed where it is, keeping
// the file's own layout and comments. Rewritten says the file had to be written
// out whole, which only adding or taking out values in YAML needs.
func Patch(file string, current, merged []byte) (out []byte, changes []Value, rewritten bool, err error) {
	a, ok1 := Flat(file, current)
	b, ok2 := Flat(file, merged)
	if !ok1 || !ok2 {
		return nil, nil, false, fmt.Errorf("%s cannot be read as values", file)
	}
	for k := range b {
		if strings.HasPrefix(k, "configHub.") {
			delete(b, k) // the hub's own name for a settings file
		}
	}
	for k, v := range b {
		if a[k] != v {
			changes = append(changes, Value{Path: k, Old: a[k], New: v})
		}
	}
	for k, v := range a {
		if _, there := b[k]; !there {
			changes = append(changes, Value{Path: k, Old: v})
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	if len(changes) == 0 {
		return current, nil, false, nil
	}
	if !isYAML(strings.ToLower(file)) {
		out = patchLines(current, changes)
	} else {
		out, rewritten, err = patchYAML(current, merged, changes)
	}
	for i := range changes {
		if Credential(changes[i].Path, changes[i].Old, changes[i].New) {
			changes[i] = Value{Path: changes[i].Path, Hidden: true}
		}
	}
	return out, changes, rewritten, err
}

// patchLines changes KEY=VALUE lines where they are, takes out the keys that
// are gone, and adds new ones at the end. Comments and blank lines stay.
func patchLines(data []byte, changes []Value) []byte {
	want := map[string]Value{}
	for _, c := range changes {
		want[c.Path] = c
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		t := strings.TrimSpace(line)
		lead := ""
		if strings.HasPrefix(t, "export ") {
			lead, t = "export ", strings.TrimPrefix(t, "export ")
		}
		if i := strings.IndexAny(t, "=:"); i > 0 && t[0] != '#' {
			k := strings.TrimSpace(t[:i])
			if c, ok := want[k]; ok {
				delete(want, k)
				if c.New == "" {
					continue
				}
				line = lead + k + string(t[i]) + c.New
			}
		}
		out = append(out, line)
	}
	var added []string
	for k, c := range want {
		if c.New != "" {
			added = append(added, k+"="+c.New)
		}
	}
	sort.Strings(added)
	return []byte(strings.Join(append(out, added...), "\n") + "\n")
}

func decodeAll(data []byte) ([]*yaml.Node, error) {
	var docs []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var n yaml.Node
		err := dec.Decode(&n)
		if err != nil {
			if err.Error() == "EOF" {
				return docs, nil
			}
			return nil, err
		}
		docs = append(docs, &n)
	}
}

// patchYAML changes each value in the file's text where it stands, so that the
// file reads as before but for those values. When values are added or taken
// out, the file is written out from its parsed form, keeping its comments.
func patchYAML(current, merged []byte, changes []Value) ([]byte, bool, error) {
	cur, err := decodeAll(current)
	if err != nil {
		return nil, false, err
	}
	mer, err := decodeAll(merged)
	if err != nil {
		return nil, false, err
	}
	type edit struct {
		line, col int
		old, new  string
	}
	var edits []edit
	structural := false
	for _, c := range changes {
		cd, segs, err1 := locate(cur, c.Path)
		md, msegs, err2 := locate(mer, c.Path)
		if err1 != nil || err2 != nil {
			return nil, false, fmt.Errorf("%s: a resource was added or taken out; write the Component out with --to-dir instead", c.Path)
		}
		from, to := walk(cd, segs), walk(md, msegs)
		if from == nil || to == nil || from.Kind != yaml.ScalarNode || to.Kind != yaml.ScalarNode {
			structural = true
			continue
		}
		text, err := scalarText(to, from.Style)
		if err != nil {
			return nil, false, err
		}
		raw := rawScalar(current, from)
		if raw == "" {
			structural = true
			continue
		}
		edits = append(edits, edit{from.Line, from.Column, raw, text})
	}
	if structural {
		out, err := rewrite(cur, mer, changes)
		return out, true, err
	}
	lines := strings.Split(string(current), "\n")
	sort.Slice(edits, func(i, j int) bool {
		if edits[i].line != edits[j].line {
			return edits[i].line > edits[j].line
		}
		return edits[i].col > edits[j].col
	})
	for _, e := range edits {
		l := lines[e.line-1]
		at := e.col - 1
		lines[e.line-1] = l[:at] + e.new + l[at+len(e.old):]
	}
	return []byte(strings.Join(lines, "\n")), false, nil
}

// rawScalar is a scalar as it is written in the file, or "" when it cannot be
// found there exactly, as with a value over several lines.
func rawScalar(data []byte, n *yaml.Node) string {
	lines := strings.Split(string(data), "\n")
	if n.Line < 1 || n.Line > len(lines) {
		return ""
	}
	l := lines[n.Line-1]
	at := n.Column - 1
	if at < 0 || at >= len(l) {
		return ""
	}
	rest := l[at:]
	switch n.Style {
	case yaml.DoubleQuotedStyle, yaml.SingleQuotedStyle:
		q := rest[0]
		for i := 1; i < len(rest); i++ {
			if rest[i] == '\\' && q == '"' {
				i++
				continue
			}
			if rest[i] == q {
				if q == '\'' && i+1 < len(rest) && rest[i+1] == '\'' {
					i++
					continue
				}
				return rest[:i+1]
			}
		}
		return ""
	case 0:
		if strings.HasPrefix(rest, n.Value) {
			return n.Value
		}
	}
	return ""
}

// scalarText writes a value as YAML would, in the style the file used for the
// value before when that still reads as the same type.
func scalarText(n *yaml.Node, style yaml.Style) (string, error) {
	c := *n
	c.HeadComment, c.LineComment, c.FootComment = "", "", ""
	if style == yaml.DoubleQuotedStyle || style == yaml.SingleQuotedStyle {
		if c.Tag == "!!str" || c.Tag == "" {
			c.Style = style
		}
	} else {
		c.Style = 0
	}
	b, err := yaml.Marshal(&c)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\n"), nil
}

// rewrite applies the changes to the parsed file and writes it out whole.
func rewrite(cur, mer []*yaml.Node, changes []Value) ([]byte, error) {
	for _, c := range changes {
		cd, segs, _ := locate(cur, c.Path)
		md, msegs, _ := locate(mer, c.Path)
		if c.New == "" {
			if walk(cd, segs) != nil {
				if err := putBack(cd, segs, ""); err != nil {
					return nil, fmt.Errorf("%s: %w", c.Path, err)
				}
			}
			continue
		}
		// The nearest place the file already has, and what the merged copy
		// has below it.
		k := len(segs)
		for k > 0 && walk(cd, segs[:k]) == nil {
			k--
		}
		if k == len(segs) {
			from, to := walk(cd, segs), walk(md, msegs)
			from.Value, from.Tag = to.Value, to.Tag
			continue
		}
		parent, sub := walk(cd, segs[:k]), clean(walk(md, msegs[:k+1]))
		next := segs[k]
		switch {
		case parent.Kind == yaml.MappingNode && next.key != "":
			parent.Content = append(parent.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: next.key}, sub)
		case parent.Kind == yaml.SequenceNode:
			parent.Content = append(parent.Content, sub)
		default:
			return nil, fmt.Errorf("%s: cannot be added here", c.Path)
		}
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	for _, d := range cur {
		if err := enc.Encode(d); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), enc.Close()
}

// clean is a copy of a node without the hub's comments, which are its reasons.
func clean(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	c := *n
	c.HeadComment, c.LineComment, c.FootComment = "", "", ""
	c.Content = nil
	for _, x := range n.Content {
		c.Content = append(c.Content, clean(x))
	}
	return &c
}
