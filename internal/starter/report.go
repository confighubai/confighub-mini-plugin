package starter

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// KeyRef is one key a starter owns: its default and the reason for it, or,
// for a key with no default, the line that describes it; and the copies
// the default applies to.
type KeyRef struct {
	Key        string `json:"key"`
	HasDefault bool   `json:"has_default"`
	Default    string `json:"default,omitempty"`
	Why        string `json:"why"`
	Copies     string `json:"copies"`
}

// Reference is every key the starter owns, in the order the file gives
// them: each default, then each described key.
func (m *Manifest) Reference() []KeyRef {
	copies := CopiesFor(m.Starter, m.Wires.Delivery.Controller != "")
	var out []KeyRef
	for _, d := range m.Defaults {
		out = append(out, KeyRef{Key: d.Key, HasDefault: true, Default: d.Value, Why: d.Reason, Copies: copies})
	}
	for _, d := range m.Describes {
		out = append(out, KeyRef{Key: d.Key, Why: d.Description, Copies: "none: no default; a person sets it in the copy that needs it"})
	}
	return out
}

// WriteReference prints a starter's key reference, one line a key.
func WriteReference(w io.Writer, name string, owns []string, refs []KeyRef) {
	fmt.Fprintf(w, "Keys %s owns (%s):\n", name, strings.Join(owns, ", "))
	for _, r := range refs {
		if r.HasDefault {
			fmt.Fprintf(w, "  %s=%s, in %s: %s\n", r.Key, r.Default, r.Copies, r.Why)
		} else {
			fmt.Fprintf(w, "  %s, no default, in %s: %s\n", r.Key, r.Copies, r.Why)
		}
	}
}

// The Component keeps the key reference as one annotation a key, and the
// prefixes the starter owns in one more: ConfigHub holds at most 1024
// characters in an annotation's value, which a reference with a few long
// reasons passes.
const (
	KeyAnnotationPrefix = "confighub-mini.starter-key-"
	OwnsAnnotation      = "confighub-mini.starter-owns"
	annotationLimit     = 1000
)

type keyNote struct {
	Key     string  `json:"k"`
	Default *string `json:"d,omitempty"`
	Why     string  `json:"w"`
}

// escape writes "=" as JSON's =, since cub reads an annotation as
// KEY=VALUE and refuses a second "=".
func escape(s string) string { return strings.ReplaceAll(s, "=", `\u003d`) }

// fit shortens a value's text until the escaped JSON is within the limit.
func fit(n keyNote) string {
	for {
		b, _ := json.Marshal(n)
		v := escape(string(b))
		if len(v) <= annotationLimit || plantedIs("annotation-unbounded") {
			return v
		}
		r := []rune(n.Why)
		n.Why = string(r[:len(r)*3/4]) + "…"
	}
}

// KeyAnnotations is each annotation, NAME=VALUE, that keeps the starter's
// key reference on the app's Component.
func KeyAnnotations(m *Manifest) []string {
	out := []string{OwnsAnnotation + "=" + escape(strings.Join(m.Owns, " "))}
	for i, r := range m.Reference() {
		n := keyNote{Key: r.Key, Why: r.Why}
		if r.HasDefault {
			d := r.Default
			n.Default = &d
		}
		out = append(out, fmt.Sprintf("%s%d=%s", KeyAnnotationPrefix, i+1, fit(n)))
	}
	return out
}

// CopiesFor says which copies a starter's defaults apply to.
func CopiesFor(name string, annotations bool) string {
	if annotations {
		return "base and staging, as an annotation on every resource; live when you approve"
	}
	return "every copy: base, staging and live, from pattern-" + name + "/" + name + "-service"
}

// ParseKeys reads the key reference back from a Component's annotations:
// the prefixes the starter owns, and each key in the order it was written.
func ParseKeys(annotations map[string]any, name string, onResources bool) (owns []string, refs []KeyRef) {
	type numbered struct {
		n int
		r KeyRef
	}
	var keys []numbered
	for k, v := range annotations {
		s, _ := v.(string)
		if k == OwnsAnnotation {
			owns = strings.Fields(s)
			continue
		}
		idx, ok := strings.CutPrefix(k, KeyAnnotationPrefix)
		if !ok {
			continue
		}
		var n int
		var note keyNote
		if _, err := fmt.Sscanf(idx, "%d", &n); err != nil || json.Unmarshal([]byte(s), &note) != nil || note.Key == "" {
			continue
		}
		r := KeyRef{Key: note.Key, Why: note.Why, Copies: "none: no default; a person sets it in the copy that needs it"}
		if note.Default != nil {
			r.HasDefault, r.Default, r.Copies = true, *note.Default, CopiesFor(name, onResources)
		}
		keys = append(keys, numbered{n, r})
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].n < keys[j].n })
	for _, k := range keys {
		refs = append(refs, k.r)
	}
	return owns, refs
}
