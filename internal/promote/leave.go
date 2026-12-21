package promote

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A changed value: one that the hub holds because someone set it here, not
// because the source it was copied or loaded from had it.
type changed struct {
	Space, Unit, Resource, Path, Value, Reason, By, When string
	Protected                                            bool
	// From names the hub the value was set in, for a value a copy carried
	// here with its reason; it is empty for one set in this hub.
	From string
}

// writeDir is the way out. It writes each Space's Units as plain files in a new
// directory, and beside them a list of every value that was changed in the hub,
// with the reason recorded for it. The files are what a GitOps agent can read
// from Git. The list is for a person whose repository generates its files from
// something else, Helm values or overlays, and who wants to put the changes
// back there. Nothing is written to the hub.
func writeDir(w io.Writer, src cubclient.Client, b copyBundle, dir, label string, dry bool) error {
	// A preview writes nothing, so it does not mind what is there.
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 && !dry {
		return fmt.Errorf("%s is not empty; name a new directory, so that nothing of yours is overwritten", dir)
	}
	all, filled, err := explanations(src, b)
	if err != nil {
		return err
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Space != all[j].Space {
			return all[i].Space < all[j].Space
		}
		return all[i].Unit < all[j].Unit
	})
	units := 0
	settings := false
	for _, s := range b.Spaces {
		units += len(s.Units)
		for _, u := range s.Units {
			settings = settings || strings.HasPrefix(u.Toolchain, "AppConfig/")
		}
		fmt.Fprintf(w, "%-34s %s\n", s.Slug, words.Count(len(s.Units), "Unit"))
	}
	fmt.Fprintln(w)
	if len(all) == 0 {
		fmt.Fprintln(w, "Nothing was changed in the hub: every value is as it was loaded.")
	} else {
		fmt.Fprintf(w, "%s %s changed in the hub:\n", words.Count(len(all), "value"), words.Agree(len(all), "was", "were"))
		for _, c := range all {
			mark := ""
			if c.Protected {
				mark = ", protected"
			}
			reason := c.reason()
			fmt.Fprintf(w, "  %-22s %s %s = %s\n  %-22s   %s (%s, %s%s)\n", c.Space, c.Resource, c.Path, c.Value, "", reason, c.By, c.When, mark)
		}
	}
	if dry {
		fmt.Fprintf(w, "\nWould write %s and %s from %s to %s. Nothing has been written.\n", words.Count(len(b.Spaces), "Space"), words.Count(units, "Unit"), label, dir)
		return nil
	}
	for _, s := range b.Spaces {
		for _, u := range s.Units {
			ext, data := ".yaml", u.Data
			if native := pullExtensions[u.Toolchain]; native != "" && strings.HasPrefix(u.Toolchain, "AppConfig/") {
				ext, data = native, withoutMarker(u.Data, native)
			}
			p := filepath.Join(dir, s.Slug, u.Slug+ext)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, data, 0o644); err != nil {
				return err
			}
		}
	}
	var md strings.Builder
	md.WriteString("# What this directory is\n\n")
	fmt.Fprintf(&md, "Configuration written out of a ConfigHub hub (%s) as plain files, one directory for each Space. It is what the hub held when this was written. Nothing here needs the hub.\n\n", b.Source)
	runFromFiles := "To run from these files, point Argo CD or Flux at the directory of the Space you run."
	if settings {
		runFromFiles = "Settings files keep their native format, with ConfigHub bookkeeping removed. Have your application read the files for its environment using its normal configuration loader. Kubernetes resources can still be delivered by Argo CD or Flux. Writing these files does not start a service."
	}
	md.WriteString(runFromFiles + "\n\n")
	md.WriteString("If your repository makes its files from something else, Helm values or Kustomize overlays, those do not know about the changes below. The files here do. To keep working from values or overlays, put the changes you care about back there.\n\n")
	md.WriteString("## Changed in the hub\n\n")
	if len(all) == 0 {
		md.WriteString("Nothing. Every value is as it was loaded.\n")
	} else {
		md.WriteString("| Space | Resource | Value | Now | Why | Who, when | Protected |\n|---|---|---|---|---|---|---|\n")
		for _, c := range all {
			reason := c.reason()
			mark := ""
			if c.Protected {
				mark = "yes"
			}
			fmt.Fprintf(&md, "| %s | %s | `%s` | `%s` | %s | %s, %s | %s |\n", c.Space, c.Resource, c.Path, strings.ReplaceAll(c.Value, "|", "\\|"), strings.ReplaceAll(reason, "|", "\\|"), c.By, c.When, mark)
		}
	}
	if filled > 0 {
		fmt.Fprintf(&md, "\n%s %s filled in by the hub from what another Unit provides. %s in the files as plain %s.\n", words.Count(filled, "value"), words.Agree(filled, "was", "were"), words.Agree(filled, "It is", "They are"), words.Agree(filled, "value", "values"))
	}
	if err := os.WriteFile(filepath.Join(dir, "CHANGES.md"), []byte(md.String()), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(w, "\nWrote %s and %s from %s to %s, with the list in CHANGES.md. Nothing was changed in the hub.\n", words.Count(len(b.Spaces), "Space"), words.Count(units, "Unit"), label, dir)
	fmt.Fprintln(w, runFromFiles)
	if !settings {
		fmt.Fprintln(w, "An estate that was handed over with \"cub argo\" goes back with the cleanup script it wrote.")
	}
	return nil
}

// explanations gives every value changed in the hub, with its reason, who set
// it and when, and how many values the hub filled in from what another Unit
// provides.
func explanations(src cubclient.Client, b copyBundle) ([]changed, int, error) {
	var all []changed
	filled := 0
	names := keyHolders(src)
	people := userNames(src, names)
	for _, s := range b.Spaces {
		for _, u := range s.Units {
			carried := carriedExplanations(u.Annotations)
			out, err := src.Run("unit", "blame", u.Slug, "--space", s.Slug, "-o", "json")
			if err != nil {
				return nil, 0, hubError(err)
			}
			var fields []struct {
				ResourceType, ResourceName, Path, Value string
				Protected                               bool
				Guards                                  map[string]string
				Chain                                   []struct {
					SpaceSlug, UnitSlug, SetBy, Description, User, When string
					ChangeOrders                                        []string
				}
			}
			if err := json.Unmarshal(out, &fields); err != nil {
				return nil, 0, fmt.Errorf("decode what was changed in %s/%s: %w", s.Slug, u.Slug, err)
			}
			// A reason written beside a value, as a comment, is that value's
			// reason. It is how a value kept as it was gets one.
			type why struct{ reason, by, when string }
			beside := map[string]why{}
			for _, f := range fields {
				if clean := commentPath.ReplaceAllString(f.Path, ""); clean != f.Path && len(f.Chain) > 0 && f.Chain[len(f.Chain)-1].SpaceSlug == s.Slug {
					// The comment's own text is the reason. A copy carries it
					// with the data, and is then the change that wrote it here.
					o := f.Chain[len(f.Chain)-1]
					r := strings.TrimSpace(f.Value)
					if from, ok := strings.CutPrefix(o.Description, "Copied from "); ok {
						from, _, _ = strings.Cut(from, ":")
						r += " (copied from " + from + ")"
					}
					w, _, _ := strings.Cut(o.When, "T")
					beside[f.ResourceName+" "+clean] = why{r, o.User, w}
				}
			}
			// The comment is also read from the data itself, beside the value.
			// Some versions of cub report comments in blame and some do not; the
			// data always carries them, including in a copy.
			for _, f := range fields {
				key := f.ResourceName + " " + f.Path
				if _, ok := beside[key]; ok || !isFieldProtected(f.Protected, f.Guards) || len(f.Chain) == 0 || commentPath.MatchString(f.Path) {
					continue
				}
				r := commentAt(u.Data, f.ResourceType, f.ResourceName, f.Path)
				if r == "" {
					continue
				}
				o := f.Chain[len(f.Chain)-1]
				if from, ok := strings.CutPrefix(o.Description, "Copied from "); ok {
					from, _, _ = strings.Cut(from, ":")
					r += " (copied from " + from + ")"
				}
				w, _, _ := strings.Cut(o.When, "T")
				beside[key] = why{r, o.User, w}
			}
			for _, f := range fields {
				if len(f.Chain) == 0 || commentPath.MatchString(f.Path) {
					continue
				}
				fieldProtected := isFieldProtected(f.Protected, f.Guards)
				// The last entry is where the value was first set. A value set
				// in the Space this one was made from belongs to that Space's
				// list, not to this one's too.
				origin := f.Chain[len(f.Chain)-1]
				kind := f.ResourceType[strings.LastIndex(f.ResourceType, "/")+1:]
				// A value as a copy loaded it, which the copy brought with its
				// reason from the hub it was set in, keeps that reason, who
				// set it and when, for as long as it is unchanged.
				if c, ok := carried[kind+" "+f.ResourceName+" "+f.Path]; ok && c.Value == strings.TrimSpace(f.Value) && loadedByCopy(origin.SetBy, origin.Description) {
					all = append(all, changed{s.Slug, u.Slug, kind + " " + f.ResourceName, f.Path, c.Value, c.Reason, c.By, c.When, fieldProtected, c.From})
					continue
				}
				_, explained := beside[f.ResourceName+" "+f.Path]
				// A value that reached this Space through a change order is
				// listed here too, so that what is written out for Git says why
				// it is there and who approved it, even after the Space it came
				// from has moved on.
				through := ""
				if first := f.Chain[0]; origin.SpaceSlug != s.Slug && first.SpaceSlug == s.Slug && len(first.ChangeOrders) > 0 {
					through = first.ChangeOrders[0]
				}
				switch {
				case explained:
					// A reason was written beside it here: it is kept here,
					// whatever its value's history.
				case origin.SpaceSlug != s.Slug && through == "":
					continue
				case origin.SetBy == "set-attributes":
					filled++
					continue
				case origin.SetBy == "MergeExternal" || strings.HasPrefix(origin.Description, "MergeExternal") || origin.SetBy == "CloneUnit" || strings.HasPrefix(origin.SetBy, "merge from ") || strings.HasPrefix(origin.SetBy, "link "):
					// As it was loaded, including a later version that was
					// uploaded: not a change made here.
					if !fieldProtected {
						continue
					}
				}
				reason, _, _ := strings.Cut(origin.Description, "| Functions:")
				if through != "" {
					reason = strings.TrimSpace(reason) + " (from " + origin.SpaceSlug + ", by change order " + through
					if a := approvedBy(src, through, people); a != "" {
						reason += ", " + a
					}
					reason += ")"
				}
				when, _, _ := strings.Cut(origin.When, "T")
				by := origin.User
				if w, ok := beside[f.ResourceName+" "+f.Path]; ok {
					reason, by, when = w.reason, w.by, w.when
				}
				if name, ok := names[by]; ok {
					by = name
				} else if name, ok := people[by]; ok {
					by = name
				}
				all = append(all, changed{s.Slug, u.Slug, kind + " " + f.ResourceName, f.Path, strings.TrimSpace(f.Value), strings.TrimSpace(reason), by, when, fieldProtected, ""})
			}
		}
	}
	return all, filled, nil
}

// loadedByCopy is whether a value's first change in this hub is the one that
// loaded it: a copy, a clone made by "cub variant create", or a merge from a
// source.
func loadedByCopy(setBy, description string) bool {
	return setBy == "MergeExternal" || strings.HasPrefix(description, "MergeExternal") || setBy == "CloneUnit" || strings.HasPrefix(description, "Copied from ")
}

// explainsAnnotation is the Unit annotation a copy carries each value's
// explanation in: a hub that takes the copy starts with no history of its
// own, so without it a value's reason would end at the first copy. A hub
// allows an annotation of explainsPartSize characters at most, and an app
// adopted with a few kept values has more to say than that, so what does
// not fit in one is compressed and carried in parts: CopyExplains,
// CopyExplains2, CopyExplains3, and so on, each under the limit.
const (
	explainsAnnotation = "CopyExplains"
	explainsPartSize   = 1000
	// A hub allows 128 annotations on a Unit; the rest are left for the
	// Unit's own.
	explainsMaxParts = 100
)

// explainsPartKey names the part of the explanations numbered n, from 1.
func explainsPartKey(n int) string {
	if n == 1 {
		return explainsAnnotation
	}
	return explainsAnnotation + strconv.Itoa(n)
}

// isExplainsPart is whether an annotation key is one of the parts.
func isExplainsPart(key string) bool {
	rest, ok := strings.CutPrefix(key, explainsAnnotation)
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	n, err := strconv.Atoi(rest)
	return err == nil && n >= 2
}

// explainsAnnotations encodes the explanations of one Unit as its
// annotations. Explanations that fit in one annotation are written plain,
// which an earlier cub mini reads too.
func explainsAnnotations(rows []carriedRow) (map[string]string, error) {
	enc, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	text := base64.RawURLEncoding.EncodeToString(enc)
	if len(text) <= explainsPartSize {
		return map[string]string{explainsAnnotation: text}, nil
	}
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	if _, err := zw.Write(enc); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	text = base64.RawURLEncoding.EncodeToString(zipped.Bytes())
	parts := map[string]string{}
	for n := 1; text != ""; n++ {
		if n > explainsMaxParts {
			return nil, fmt.Errorf("the explanations of its values are too long to carry: more than %d annotations of %d characters", explainsMaxParts, explainsPartSize)
		}
		cut := min(len(text), explainsPartSize)
		parts[explainsPartKey(n)], text = text[:cut], text[cut:]
	}
	return parts, nil
}

// explainsRows reads the explanations a Unit's annotations carry, whole,
// from one annotation or from its parts.
func explainsRows(annotations map[string]string) []carriedRow {
	var text strings.Builder
	for n := 1; ; n++ {
		part, ok := annotations[explainsPartKey(n)]
		if !ok || part == "" {
			break
		}
		text.WriteString(part)
	}
	b, err := base64.RawURLEncoding.DecodeString(text.String())
	if err != nil || len(b) == 0 {
		return nil
	}
	if bytes.HasPrefix(b, []byte{0x1f, 0x8b}) {
		zr, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil
		}
		if b, err = io.ReadAll(zr); err != nil {
			return nil
		}
	}
	var list []carriedRow
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	return list
}

// A carried explanation: a value, and why, who and when it was set, in the hub
// named by From.
type carriedRow struct {
	Resource string `json:"resource"`
	Path     string `json:"path"`
	Value    string `json:"value"`
	Reason   string `json:"reason,omitempty"`
	By       string `json:"by,omitempty"`
	When     string `json:"when,omitempty"`
	From     string `json:"from,omitempty"`
}

// carriedExplanations reads a Unit's carried explanations, by RESOURCE PATH.
func carriedExplanations(annotations map[string]string) map[string]changed {
	rows := map[string]changed{}
	for _, r := range explainsRows(annotations) {
		rows[r.Resource+" "+r.Path] = changed{Resource: r.Resource, Path: r.Path, Value: r.Value, Reason: r.Reason, By: r.By, When: r.When, From: r.From}
	}
	return rows
}

// carryExplanations puts each Unit's explained values in its annotations, for
// the hub the copy goes to. A value set in this hub is named as set in source;
// one carried here keeps the hub it was set in.
func carryExplanations(src cubclient.Client, b *copyBundle, source string) error {
	all, _, err := explanations(src, *b)
	if err != nil {
		return err
	}
	per := map[string][]carriedRow{}
	for _, c := range all {
		from := c.From
		if from == "" {
			from = source
		}
		per[c.Space+"/"+c.Unit] = append(per[c.Space+"/"+c.Unit], carriedRow{c.Resource, c.Path, c.Value, c.Reason, c.By, c.When, from})
	}
	for i := range b.Spaces {
		s := &b.Spaces[i]
		for j := range s.Units {
			u := &s.Units[j]
			rows := per[s.Slug+"/"+u.Slug]
			if u.Annotations == nil {
				u.Annotations = map[string]string{}
			}
			for k := range u.Annotations {
				if isExplainsPart(k) {
					delete(u.Annotations, k)
				}
			}
			if len(rows) == 0 {
				continue
			}
			parts, err := explainsAnnotations(rows)
			if err != nil {
				return fmt.Errorf("%s/%s: %w", s.Slug, u.Slug, err)
			}
			for k, v := range parts {
				u.Annotations[k] = v
			}
		}
	}
	return nil
}

// repackExplanations writes each Unit's carried explanations again, as parts
// under the limit: a file written by an earlier cub mini carries them in one
// annotation however long, which a hub refuses.
func repackExplanations(b *copyBundle) error {
	for i := range b.Spaces {
		s := &b.Spaces[i]
		for j := range s.Units {
			u := &s.Units[j]
			rows := explainsRows(u.Annotations)
			if len(rows) == 0 {
				continue
			}
			parts, err := explainsAnnotations(rows)
			if err != nil {
				return fmt.Errorf("%s/%s: %w", s.Slug, u.Slug, err)
			}
			for k := range u.Annotations {
				if isExplainsPart(k) {
					delete(u.Annotations, k)
				}
			}
			for k, v := range parts {
				u.Annotations[k] = v
			}
		}
	}
	return nil
}

// reason is a changed value's reason as the list shows it: for a value a copy
// carried here, with the hub it was set in.
func (c changed) reason() string {
	r := c.Reason
	if r == "" {
		r = "no reason recorded"
	}
	if c.From != "" && !strings.Contains(r, "(copied from ") {
		r += " (copied from " + c.From + ")"
	}
	return r
}

// commentPath matches the part of a path that names a comment on a value.
var commentPath = regexp.MustCompile(`\$comment\$[a-z]+\$`)

// keyHolders names the people and agents who were given keys of their own.
// The record says who made a change by the identity of the key, which for a
// service account (or, on older hubs, a worker) is an ID; the hub still knows
// its name after its key is removed. Without the right to list them, the IDs
// stay as they are.
func keyHolders(c cubclient.Client) map[string]string {
	names := map[string]string{}
	if out, err := c.Run("serviceaccount", "list", "-o", "json"); err == nil {
		var accounts []map[string]any
		if json.Unmarshal(out, &accounts) == nil {
			for _, a := range accounts {
				if inner, ok := a["ServiceAccount"].(map[string]any); ok {
					a = inner
				}
				id, _ := a["UserID"].(string)
				slug, _ := a["Slug"].(string)
				if id != "" && slug != "" {
					names[id+"@serviceaccount.confighub.dev"] = slug
				}
			}
		}
	}
	out, err := c.Run("worker", "list", "--space", "*", "-o", "json")
	if err != nil {
		return names
	}
	var workers []map[string]any
	if json.Unmarshal(out, &workers) != nil {
		return names
	}
	for _, w := range workers {
		if inner, ok := w["BridgeWorker"].(map[string]any); ok {
			w = inner
		}
		id, _ := w["BridgeWorkerID"].(string)
		slug, _ := w["Slug"].(string)
		if id != "" && slug != "" {
			names[id+"@worker.confighub.dev"] = slug
		}
	}
	return names
}

// commentAt returns the comment written beside a value: the resource is named
// by its type (group/version/Kind) and "namespace/name" (or "name" for a
// cluster-scoped resource), and the path as cub writes it.
func commentAt(data []byte, typ, resource, path string) string {
	node := yamlNodeAt(data, typ, resource, path)
	if node == nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(node.LineComment, "#"))
}

// keptValueAt returns the scalar (or key=value line for NoSchema) at path in data.
func keptValueAt(data []byte, typ, resource, path string) string {
	if typ == "NoSchema" {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == path {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	node := yamlNodeAt(data, typ, resource, path)
	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}
	v := strings.TrimSpace(node.Value)
	switch node.Style {
	case yaml.DoubleQuotedStyle:
		return `"` + v + `"`
	case yaml.SingleQuotedStyle:
		return `'` + v + `'`
	default:
		return v
	}
}

func yamlNodeAt(data []byte, typ, resource, path string) *yaml.Node {
	ns, name, hasSlash := strings.Cut(resource, "/")
	if !hasSlash {
		ns, name = "", resource
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			return nil
		}
		if len(doc.Content) == 0 {
			continue
		}
		root := doc.Content[0]
		if typ != scalar(root, "apiVersion")+"/"+scalar(root, "kind") {
			continue
		}
		meta := child(root, "metadata")
		if scalar(meta, "name") != name || (ns != "" && scalar(meta, "namespace") != ns) {
			continue
		}
		node := root
		for _, seg := range strings.Split(path, ".") {
			if node = step(node, seg); node == nil {
				return nil
			}
		}
		return node
	}
}

func child(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func scalar(n *yaml.Node, key string) string {
	if c := child(n, key); c != nil {
		return c.Value
	}
	return ""
}

func step(n *yaml.Node, seg string) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.SequenceNode {
		if i, err := strconv.Atoi(seg); err == nil && i >= 0 && i < len(n.Content) {
			return n.Content[i]
		}
		if key, want, ok := strings.Cut(strings.TrimPrefix(seg, "?"), "="); ok && strings.HasPrefix(seg, "?") {
			for _, item := range n.Content {
				if scalar(item, key) == want {
					return item
				}
			}
		}
		return nil
	}
	return child(n, seg)
}

// userNames names each user of the hub by its ID: a person by their user name,
// an agent or other service account by the name it was given.
func userNames(c cubclient.Client, keys map[string]string) map[string]string {
	names := map[string]string{}
	out, err := c.Run("user", "list", "-o", "json")
	if err != nil {
		return names
	}
	var users []map[string]any
	if json.Unmarshal(out, &users) != nil {
		return names
	}
	for _, u := range users {
		if inner, ok := u["User"].(map[string]any); ok {
			u = inner
		}
		id, _ := u["UserID"].(string)
		name, _ := u["Username"].(string)
		if k, ok := keys[name]; ok {
			name = k
		}
		if id != "" && name != "" {
			names[id] = name
		}
	}
	return names
}

// approvedBy says who approved a change order, of those its workflow names,
// and why: "approved by NAME: NOTE". The hub also records an approval from
// anyone else who may approve, but it does not count, so it is left out.
func approvedBy(c cubclient.Client, order string, people map[string]string) string {
	space, slug, ok := strings.Cut(order, "/")
	if !ok {
		return ""
	}
	out, err := c.Run("changeorder", "get", slug, "--space", space, "-o", "json")
	if err != nil {
		return ""
	}
	type changeOrder struct {
		ChangeOrderID  string
		ChangeWorkflow struct {
			AttestationPrerequisites []struct{ FromUserIDs []string }
		}
	}
	var wrapped struct{ ChangeOrder changeOrder }
	if json.Unmarshal(out, &wrapped) != nil {
		return ""
	}
	co := wrapped.ChangeOrder
	if co.ChangeOrderID == "" && json.Unmarshal(out, &co) != nil {
		return ""
	}
	named := map[string]bool{}
	for _, p := range co.ChangeWorkflow.AttestationPrerequisites {
		for _, id := range p.FromUserIDs {
			named[id] = true
		}
	}
	out, err = c.Run("attestation", "list", "--space", space, "-o", "json")
	if err != nil {
		return ""
	}
	var list []struct {
		Attestation struct{ ChangeOrderID, Type, Result, UserID, Note string }
	}
	if json.Unmarshal(out, &list) != nil {
		return ""
	}
	var parts []string
	for _, l := range list {
		a := l.Attestation
		if a.Type != "Approval" || a.Result != "Pass" || a.ChangeOrderID != co.ChangeOrderID || !named[a.UserID] {
			continue
		}
		who := people[a.UserID]
		if who == "" {
			who = a.UserID
		}
		text := "approved by " + who
		if a.Note != "" {
			text += ": " + strings.TrimSpace(a.Note)
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "; ")
}
