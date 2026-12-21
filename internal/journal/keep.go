package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

// KeepEnv turns on keeping an agent's changes in the folder's hub. It is off
// unless set, as asking for reasons is.
const KeepEnv = "CUB_MINI_KEEP_IN_HUB"

func keepingInHub() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(KeepEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// A KeepFile is a file whose changes are waiting to be kept in the hub: each
// value changed since they were last kept, with its reason.
type KeepFile struct {
	File   string // relative to the project
	Path   string // absolute
	Kind   string
	Values []Value
	Asked  string // the request the changes were made for, when a value has no reason of its own
	// Costs are the model use of the turns that made the changes, one each.
	Costs []TurnCost
}

// ToKeep lists the changes in a session not yet kept in the hub, by file, and
// the time of the latest, which Kept is given back once they are kept.
func ToKeep(project, session string) ([]KeepFile, time.Time) {
	s := session0(project, session)
	var since time.Time
	es := s.entries()
	for _, e := range es {
		if e.What == "kept" && e.File == "" && e.At.After(since) {
			since = e.At
		}
	}
	var out []*KeepFile
	byFile := map[string]*KeepFile{}
	asked := ""
	var through time.Time
	for _, e := range es {
		switch {
		case e.What == "prompt":
			asked = e.Text
		case e.What == "change" && e.At.After(since) && len(e.Values) > 0:
			f := byFile[e.File]
			if f == nil {
				p := e.File
				if !filepath.IsAbs(p) {
					p = filepath.Join(project, p)
				}
				f = &KeepFile{File: e.File, Path: p, Kind: e.Kind, Asked: asked}
				byFile[e.File] = f
				out = append(out, f)
			}
			values := e.Values
			if e.Outside != "" {
				// Not the agent's: kept with how it was changed, not the request.
				values = make([]Value, len(e.Values))
				for i, v := range e.Values {
					v.Reason = "Changed outside an agent session: " + e.Outside
					values[i] = v
				}
			}
			f.Values = merge(f.Values, values)
			through = e.At
			if e.Outside == "" && keepingUsage() {
				if c := turnCostAt(session, es, e.At); c != nil && !hasCost(f.Costs, c.Key) {
					f.Costs = append(f.Costs, *c)
				}
			}
		case e.What == "reason" && byFile[e.File] != nil:
			f := byFile[e.File]
			for _, r := range e.Values {
				for i := range f.Values {
					if f.Values[i].Path == r.Path {
						f.Values[i].Reason = r.Reason
					}
				}
			}
		}
	}
	files := make([]KeepFile, 0, len(out))
	for _, f := range out {
		files = append(files, *f)
	}
	return files, through
}

// Kept records what was kept in the hub, or why a file was not, and that the
// changes up to through are done.
func Kept(project, session string, through time.Time, notes map[string]string) error {
	s := session0(project, session)
	now := time.Now()
	for file, note := range notes {
		if err := s.add(Entry{At: now, What: "kept", File: file, Text: note}); err != nil {
			return err
		}
	}
	return s.add(Entry{At: through, What: "kept"})
}

func hasCost(costs []TurnCost, key string) bool {
	for _, c := range costs {
		if c.Key == key {
			return true
		}
	}
	return false
}

func session0(project, id string) session {
	return session{dir: filepath.Join(Dir(), key(project), id), project: project}
}

// keepLater starts keeping the session's changes in the hub, in the
// background, so that the agent does not wait for the hub.
func keepLater(project, session string) error { return startLater(project, session, "keep") }

// startLater starts a hook's later work for a session in the background:
// keeping its changes in the hub, or carrying a turn's cost there. What it
// prints goes to a log beside the session's record.
func startLater(project, session, what string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Join(Dir(), key(project), session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(dir, what+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(self, "mini", "hook", what, project, session)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Lock lets one keeping run at a time for a session; a lock older than ten
// minutes is taken to be left from a run that stopped.
func Lock(project, session string) (func(), bool) {
	path := filepath.Join(Dir(), key(project), session, "keep.lock")
	if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > 10*time.Minute {
		_ = os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, false
	}
	f.Close()
	return func() { _ = os.Remove(path) }, true
}

// keepFormat classifies a KeepFile into the ConfigHub representation used when
// promoting it to a Hub Unit: "kubernetes" (Kubernetes/YAML), "env" (AppConfig/Env
// or AppConfig/Properties), "toml" (AppConfig/TOML), "ini" (AppConfig/INI),
// "yaml" (AppConfig/YAML), or "json" (AppConfig/JSON, including .jsonc).
func keepFormat(f KeepFile) string {
	base := strings.ToLower(filepath.Base(f.File))
	switch {
	case f.Kind == "Kubernetes":
		return "kubernetes"
	case f.Kind == "Settings file":
		switch {
		case envLike(f.File):
			return "env"
		case strings.HasSuffix(base, ".toml"):
			return "toml"
		case strings.HasSuffix(base, ".ini"):
			return "ini"
		}
	case isYAML(base) && (f.Kind == "YAML" || f.Kind == "Helm values" || f.Kind == "Compose" || f.Kind == "GitHub Actions workflow" || f.Kind == "NVKE request"):
		return "yaml"
	case isJSON(base) && (f.Kind == "JSON" || f.Kind == "NVKE request"):
		return "json"
	}
	return ""
}

// Keepable says whether a file's changes can be kept in a hub as values, and
// if not, why.
func Keepable(f KeepFile) (bool, string) {
	if keepFormat(f) != "" {
		return true, ""
	}
	return false, "only Kubernetes, env, properties, YAML, JSON/JSONC, TOML, and INI files are kept in the hub so far"
}

func envLike(file string) bool {
	b := strings.ToLower(filepath.Base(file))
	return b == ".env" || strings.HasPrefix(b, ".env.") || strings.HasSuffix(b, ".env") || strings.HasSuffix(b, ".properties")
}

// Before is the file as it was before the changes listed: the file as it is,
// with each value put back. A value the changes added is taken out.
func Before(f KeepFile) ([]byte, error) {
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, err
	}
	switch keepFormat(f) {
	case "kubernetes":
		return beforeKubernetes(data, f.Values)
	case "yaml":
		return beforeAppYAML(data, f.Values)
	case "json":
		return beforeAppJSON(f.File, data, f.Values)
	case "toml":
		return beforeSectionLines(data, f.Values, true)
	case "ini":
		return beforeSectionLines(data, f.Values, false)
	default:
		return beforeLines(data, f.Values), nil
	}
}

func beforeKubernetes(data []byte, values []Value) ([]byte, error) {
	var docs []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var n yaml.Node
		if err := dec.Decode(&n); err != nil {
			break
		}
		docs = append(docs, &n)
	}
	added := addedListPrefixes(values)
	for prefix := range added {
		doc, segs, err := locate(docs, prefix)
		if err != nil {
			return nil, err
		}
		if err := putBack(doc, segs, ""); err != nil {
			return nil, fmt.Errorf("%s: %w", prefix, err)
		}
	}
	for _, v := range values {
		if v.Hidden || underAnyPrefix(v.Path, added) {
			continue
		}
		doc, segs, err := locate(docs, v.Path)
		if err != nil {
			return nil, err
		}
		if err := putBack(doc, segs, v.Old); err != nil {
			return nil, fmt.Errorf("%s: %w", v.Path, err)
		}
	}
	return encodeYAMLDocs(docs)
}

func beforeAppYAML(data []byte, values []Value) ([]byte, error) {
	var docs []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var n yaml.Node
		if err := dec.Decode(&n); err != nil {
			break
		}
		docs = append(docs, &n)
	}
	if len(docs) == 0 {
		return nil, fmt.Errorf("empty YAML document")
	}
	root := mapping(docs[0])
	if root == nil {
		return nil, fmt.Errorf("YAML document root is not a mapping")
	}
	added := addedListPrefixes(values)
	for prefix := range added {
		segs, err := splitPath(prefix)
		if err != nil {
			return nil, err
		}
		if err := putBack(root, segs, ""); err != nil {
			return nil, fmt.Errorf("%s: %w", prefix, err)
		}
	}
	for _, v := range values {
		if v.Hidden || underAnyPrefix(v.Path, added) {
			continue
		}
		segs, err := splitPath(v.Path)
		if err != nil {
			return nil, err
		}
		if err := putBack(root, segs, v.Old); err != nil {
			return nil, fmt.Errorf("%s: %w", v.Path, err)
		}
	}
	return encodeYAMLDocs(docs)
}

func encodeYAMLDocs(docs []*yaml.Node) ([]byte, error) {
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	for _, d := range docs {
		if err := enc.Encode(d); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), enc.Close()
}

func addedListPrefixes(values []Value) map[string]bool {
	// A list item the changes added, such as a new container, is taken out
	// whole: every value under it was added.
	added := map[string]bool{}
	for _, v := range values {
		for i := strings.Index(v.Path, "]"); i >= 0; {
			prefix := v.Path[:i+1]
			whole := true
			for _, o := range values {
				if strings.HasPrefix(o.Path, prefix) && o.Old != "" {
					whole = false
				}
			}
			if whole {
				added[prefix] = true
				break
			}
			next := strings.Index(v.Path[i+1:], "]")
			if next < 0 {
				break
			}
			i += next + 1
		}
	}
	return added
}

func underAnyPrefix(path string, prefixes map[string]bool) bool {
	for prefix := range prefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func beforeAppJSON(file string, data []byte, values []Value) ([]byte, error) {
	raw := data
	if strings.HasSuffix(strings.ToLower(file), ".jsonc") {
		raw = stripJSONC(data)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	added := addedListPrefixes(values)
	for prefix := range added {
		segs, err := splitPath(prefix)
		if err != nil {
			return nil, err
		}
		if err := putBackJSON(root, segs, ""); err != nil {
			return nil, fmt.Errorf("%s: %w", prefix, err)
		}
	}
	for _, v := range values {
		if v.Hidden || underAnyPrefix(v.Path, added) {
			continue
		}
		segs, err := splitPath(v.Path)
		if err != nil {
			return nil, err
		}
		if err := putBackJSON(root, segs, v.Old); err != nil {
			return nil, fmt.Errorf("%s: %w", v.Path, err)
		}
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func walkJSON(root any, segs []segment) (any, bool) {
	cur := root
	for _, s := range segs {
		switch node := cur.(type) {
		case map[string]any:
			if s.key == "" {
				return nil, false
			}
			next, ok := node[s.key]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			if s.key != "" {
				return nil, false
			}
			if s.named {
				found := false
				for _, item := range node {
					if m, ok := item.(map[string]any); ok {
						if n, ok := m["name"].(string); ok && n == s.item {
							cur = item
							found = true
							break
						}
					}
				}
				if !found {
					return nil, false
				}
			} else {
				idx, err := strconv.Atoi(s.item)
				if err != nil || idx < 0 || idx >= len(node) {
					return nil, false
				}
				cur = node[idx]
			}
		default:
			return nil, false
		}
	}
	return cur, true
}

func parseJSONScalar(old string, sample any) any {
	switch sample.(type) {
	case bool:
		if old == "true" {
			return true
		}
		if old == "false" {
			return false
		}
		return old
	case json.Number:
		if _, err := strconv.ParseInt(old, 10, 64); err == nil {
			return json.Number(old)
		}
		if _, err := strconv.ParseFloat(old, 64); err == nil {
			return json.Number(old)
		}
		return old
	case string:
		return old
	}
	if old == "true" {
		return true
	}
	if old == "false" {
		return false
	}
	if old == "null" {
		return nil
	}
	if _, err := strconv.ParseInt(old, 10, 64); err == nil {
		return json.Number(old)
	}
	if _, err := strconv.ParseFloat(old, 64); err == nil {
		return json.Number(old)
	}
	return old
}

func putBackJSON(root any, segs []segment, old string) error {
	if len(segs) == 0 {
		return fmt.Errorf("empty path")
	}
	parent, ok := walkJSON(root, segs[:len(segs)-1])
	if !ok || parent == nil {
		return fmt.Errorf("not found")
	}
	last := segs[len(segs)-1]
	if last.key == "" {
		arr, ok := parent.([]any)
		if !ok {
			return fmt.Errorf("not a list")
		}
		// Modifying slice in-place requires updating the parent container.
		if len(segs) < 2 {
			return fmt.Errorf("a top-level list item cannot be put back")
		}
		grand, ok := walkJSON(root, segs[:len(segs)-2])
		if !ok {
			return fmt.Errorf("not found")
		}
		parentSeg := segs[len(segs)-2]
		gm, ok := grand.(map[string]any)
		if !ok || parentSeg.key == "" {
			return fmt.Errorf("a list item cannot be put back")
		}
		if old == "" {
			keep := make([]any, 0, len(arr))
			for i, item := range arr {
				if last.named {
					if m, ok := item.(map[string]any); ok {
						if n, ok := m["name"].(string); ok && n == last.item {
							continue
						}
					}
				} else if strconv.Itoa(i) == last.item {
					continue
				}
				keep = append(keep, item)
			}
			gm[parentSeg.key] = keep
			return nil
		}
		idx, err := strconv.Atoi(last.item)
		if err != nil || idx < 0 || idx >= len(arr) {
			return fmt.Errorf("a list item cannot be put back")
		}
		arr[idx] = parseJSONScalar(old, arr[idx])
		return nil
	}
	m, ok := parent.(map[string]any)
	if !ok {
		return fmt.Errorf("not a mapping")
	}
	if old == "" {
		delete(m, last.key)
		return nil
	}
	m[last.key] = parseJSONScalar(old, m[last.key])
	return nil
}

// beforeSectionLines puts back changed values in a TOML or INI file, tracking
// [section] headers and preserving valid scalar syntax (TOML quoting for strings,
// bare ints/bools, inline comments, and section placement for deleted keys).
func beforeSectionLines(data []byte, values []Value, isTOML bool) ([]byte, error) {
	old := map[string]Value{}
	for _, v := range values {
		if !v.Hidden {
			old[v.Path] = v
		}
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	var out []string
	section := ""
	sectionEnd := map[string]int{} // section (without trailing dot) -> index in out right after last line of that section
	sepChars := "=:"
	if isTOML {
		sepChars = "="
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed[0] == '#' || (!isTOML && trimmed[0] == ';') || strings.HasPrefix(trimmed, "//") {
			out = append(out, line)
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			header := stripInlineComment(trimmed, !isTOML)
			if strings.HasPrefix(header, "[") && strings.HasSuffix(header, "]") {
				section = strings.TrimSpace(strings.Trim(header, "[]"))
				out = append(out, line)
				sectionEnd[section] = len(out)
				continue
			}
		}
		i := strings.IndexAny(line, sepChars)
		if i > 0 {
			rawKey := line[:i]
			k := strings.Trim(strings.TrimSpace(rawKey), `"'`)
			fullKey := k
			if section != "" {
				fullKey = section + "." + k
			}
			if v, ok := old[fullKey]; ok {
				delete(old, fullKey)
				if v.Old == "" {
					continue
				}
				line = rewriteSectionAssignment(line, i, v.Old, isTOML)
			}
		}
		out = append(out, line)
		sectionEnd[section] = len(out)
	}
	// Re-insert any keys that were deleted in the recorded edit, under their
	// original [section] when present or in a new section at EOF.
	if len(old) > 0 {
		remaining := make([]string, 0, len(old))
		for k, v := range old {
			if v.Old != "" {
				remaining = append(remaining, k)
			}
		}
		sort.Strings(remaining)
		// Group by section so each section header is emitted at most once.
		bySec := map[string][]Value{}
		var secs []string
		for _, fullKey := range remaining {
			sec, key := splitSectionKey(fullKey, sectionEnd)
			if _, seen := bySec[sec]; !seen {
				secs = append(secs, sec)
			}
			bySec[sec] = append(bySec[sec], Value{Path: key, Old: old[fullKey].Old})
		}
		sort.Strings(secs)
		// Insert into existing sections from bottom to top so earlier indices stay valid.
		type insertAt struct {
			idx   int
			lines []string
		}
		var inserts []insertAt
		var tail []string
		for _, sec := range secs {
			var newLines []string
			for _, item := range bySec[sec] {
				if isTOML {
					newLines = append(newLines, item.Path+" = "+formatTOMLScalar(item.Old))
				} else {
					newLines = append(newLines, item.Path+" = "+item.Old)
				}
			}
			if idx, ok := sectionEnd[sec]; ok {
				inserts = append(inserts, insertAt{idx: idx, lines: newLines})
			} else if sec == "" {
				inserts = append(inserts, insertAt{idx: 0, lines: newLines})
			} else {
				if len(out) > 0 || len(tail) > 0 {
					tail = append(tail, "")
				}
				tail = append(tail, "["+sec+"]")
				tail = append(tail, newLines...)
			}
		}
		sort.Slice(inserts, func(i, j int) bool { return inserts[i].idx > inserts[j].idx })
		for _, ins := range inserts {
			head := append([]string(nil), out[:ins.idx]...)
			head = append(head, ins.lines...)
			out = append(head, out[ins.idx:]...)
		}
		out = append(out, tail...)
	}
	return []byte(strings.Join(out, "\n") + "\n"), nil
}

func splitSectionKey(fullKey string, known map[string]int) (section, key string) {
	if !strings.Contains(fullKey, ".") {
		return "", fullKey
	}
	// Prefer the longest prefix that matches an existing [section] in the file.
	for i := len(fullKey) - 1; i >= 0; i-- {
		if fullKey[i] == '.' {
			cand := fullKey[:i]
			if _, ok := known[cand]; ok {
				return cand, fullKey[i+1:]
			}
		}
	}
	i := strings.LastIndexByte(fullKey, '.')
	return fullKey[:i], fullKey[i+1:]
}

func rewriteSectionAssignment(line string, sepIdx int, oldVal string, isTOML bool) string {
	lhs := line[:sepIdx]
	sep := line[sepIdx : sepIdx+1]
	rhs := line[sepIdx+1:]
	// Preserve leading whitespace after '=' and any trailing inline comment.
	leadSpaces := len(rhs) - len(strings.TrimLeft(rhs, " \t"))
	afterLead := rhs[leadSpaces:]
	valPart := stripInlineComment(afterLead, !isTOML)
	commentSuffix := ""
	if idx := strings.Index(afterLead, valPart); idx >= 0 {
		commentSuffix = afterLead[idx+len(valPart):]
	}
	trimmedVal := strings.TrimSpace(valPart)
	var formatted string
	switch {
	case len(trimmedVal) >= 2 && trimmedVal[0] == '"' && trimmedVal[len(trimmedVal)-1] == '"':
		formatted = strconv.Quote(oldVal)
	case len(trimmedVal) >= 2 && trimmedVal[0] == '\'' && trimmedVal[len(trimmedVal)-1] == '\'' && !strings.Contains(oldVal, "'"):
		formatted = "'" + oldVal + "'"
	case isTOML:
		formatted = formatTOMLScalar(oldVal)
	default:
		formatted = oldVal
	}
	return lhs + sep + rhs[:leadSpaces] + formatted + commentSuffix
}

func formatTOMLScalar(v string) string {
	if v == "true" || v == "false" {
		return v
	}
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return v
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return v
	}
	return strconv.Quote(v)
}

func beforeLines(data []byte, values []Value) []byte {
	old := map[string]Value{}
	for _, v := range values {
		if !v.Hidden {
			old[v.Path] = v
		}
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		t := strings.TrimPrefix(strings.TrimSpace(line), "export ")
		if i := strings.IndexAny(t, "=:"); i > 0 {
			k := strings.TrimSpace(t[:i])
			if v, ok := old[k]; ok {
				delete(old, k)
				if v.Old == "" {
					continue
				}
				line = k + "=" + v.Old
			}
		}
		out = append(out, line)
	}
	for k, v := range old {
		if v.Old != "" {
			out = append(out, k+"="+v.Old)
		}
	}
	return []byte(strings.Join(out, "\n") + "\n")
}

// A segment of a value's name: a key, or an item in a list picked by its name
// or its position.
type segment struct {
	key   string
	item  string
	named bool
}

// locate finds the document a value's name points into, and the rest of the
// name as segments: Deployment/api/spec.replicas is spec.replicas in the
// Deployment named api.
func locate(docs []*yaml.Node, path string) (*yaml.Node, []segment, error) {
	parts := strings.SplitN(path, "/", 3)
	if len(parts) != 3 {
		return nil, nil, fmt.Errorf("%s names no resource", path)
	}
	kind, name := parts[0], parts[1]
	var doc *yaml.Node
	for _, d := range docs {
		m := mapping(d)
		if m != nil && scalar(child(m, "kind")) == kind && scalar(child(child(m, "metadata"), "name")) == name {
			doc = m
		}
	}
	if doc == nil {
		return nil, nil, fmt.Errorf("no %s named %s", kind, name)
	}
	segs, err := splitPath(parts[2])
	if err != nil {
		return nil, nil, err
	}
	return doc, segs, nil
}

// CubPath writes segments as cub names a path: keys, list positions, and items
// picked by name, as in spec.template.spec.containers.?name=api.image.
func CubPath(segs []segment) string {
	var parts []string
	for _, s := range segs {
		switch {
		case s.key != "":
			parts = append(parts, s.key)
		case s.named:
			parts = append(parts, "?name="+s.item)
		default:
			parts = append(parts, s.item)
		}
	}
	return strings.Join(parts, ".")
}

// SetArgs are the words after the Component for "cub mini set", which keeps a
// value with its reason: a function, the resource's type, the path and the
// value, typed as the file has it; or KEY=VALUE for flat env/properties/ini files.
// A value that cannot be set this way gives a reason instead.
func SetArgs(f KeepFile, v Value) ([]string, string) {
	switch {
	case v.Hidden:
		return nil, "it looks like a credential"
	case v.New == "":
		return nil, "it was taken out, which a kept value cannot say"
	}
	switch keepFormat(f) {
	case "kubernetes":
		return setArgsKubernetes(f, v)
	case "yaml":
		return setArgsAppYAML(f, v)
	case "json":
		return setArgsAppJSON(f, v)
	case "toml":
		return setArgsAppTOML(f, v)
	default:
		return []string{v.Path + "=" + v.New}, ""
	}
}

func setArgsKubernetes(f KeepFile, v Value) ([]string, string) {
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, err.Error()
	}
	var docs []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var n yaml.Node
		if dec.Decode(&n) != nil {
			break
		}
		docs = append(docs, &n)
	}
	doc, segs, err := locate(docs, v.Path)
	if err != nil {
		return nil, err.Error()
	}
	for _, sg := range segs {
		if strings.ContainsAny(sg.key, "./") {
			return nil, "a key with dots or slashes in it, such as a label's, is not kept this way yet"
		}
	}
	n := walk(doc, segs)
	if n == nil || n.Kind != yaml.ScalarNode {
		return nil, "it is not a single value"
	}
	fn := "set-string-path"
	switch n.Tag {
	case "!!int":
		fn = "set-int-path"
	case "!!bool":
		fn = "set-bool-path"
	case "!!float":
		return nil, "it is a number with a fraction, which cub sets as text"
	}
	apiVersion := scalar(child(doc, "apiVersion"))
	kind := scalar(child(doc, "kind"))
	typ := apiVersion + "/" + kind
	if !strings.Contains(apiVersion, "/") {
		typ = "v1/" + kind
	}
	args := []string{fn, typ, CubPath(segs), n.Value}
	// A file with several objects of one kind: the path is set on the one
	// the value is in, not on each of them.
	same := 0
	for _, d := range docs {
		if scalar(child(mapping(d), "kind")) == kind && scalar(child(mapping(d), "apiVersion")) == apiVersion {
			same++
		}
	}
	if same > 1 {
		meta := child(mapping(doc), "metadata")
		ref := kind + "/" + scalar(child(meta, "name"))
		if ns := scalar(child(meta, "namespace")); ns != "" {
			ref = kind + "/" + ns + "/" + scalar(child(meta, "name"))
		}
		args = append([]string{"--resource", ref}, args...)
	}
	return args, ""
}

func inferPathFunc(val string) (string, string) {
	if val == "true" || val == "false" {
		return "set-bool-path", ""
	}
	if _, err := strconv.ParseInt(val, 10, 64); err == nil {
		return "set-int-path", ""
	}
	if _, err := strconv.ParseFloat(val, 64); err == nil {
		return "", "it is a number with a fraction, which cub sets as text"
	}
	return "set-string-path", ""
}

func setArgsAppYAML(f KeepFile, v Value) ([]string, string) {
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, err.Error()
	}
	var docs []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var n yaml.Node
		if dec.Decode(&n) != nil {
			break
		}
		docs = append(docs, &n)
	}
	if len(docs) == 0 {
		return nil, "empty YAML document"
	}
	doc := mapping(docs[0])
	if doc == nil {
		return nil, "YAML document root is not a mapping"
	}
	segs, err := splitPath(v.Path)
	if err != nil {
		return nil, err.Error()
	}
	for _, sg := range segs {
		if strings.ContainsAny(sg.key, "./") {
			return nil, "a key with dots or slashes in it, such as a label's, is not kept this way yet"
		}
	}
	typ := scalar(child(child(doc, "configHub"), "configSchema"))
	if typ == "" {
		typ = "NoSchema"
	}
	n := walk(doc, segs)
	if n != nil {
		if n.Kind != yaml.ScalarNode {
			return nil, "it is not a single value"
		}
		fn := "set-string-path"
		switch n.Tag {
		case "!!int":
			fn = "set-int-path"
		case "!!bool":
			fn = "set-bool-path"
		case "!!float":
			return nil, "it is a number with a fraction, which cub sets as text"
		}
		return []string{fn, typ, CubPath(segs), n.Value}, ""
	}
	// Value may have been removed in a later step while replaying an earlier step.
	fn, why := inferPathFunc(v.New)
	if why != "" {
		return nil, why
	}
	return []string{fn, typ, CubPath(segs), v.New}, ""
}

func setArgsAppJSON(f KeepFile, v Value) ([]string, string) {
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, err.Error()
	}
	raw := data
	if strings.HasSuffix(strings.ToLower(f.File), ".jsonc") {
		raw = stripJSONC(data)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, err.Error()
	}
	segs, err := splitPath(v.Path)
	if err != nil {
		return nil, err.Error()
	}
	for _, sg := range segs {
		if strings.ContainsAny(sg.key, "./") {
			return nil, "a key with dots or slashes in it, such as a label's, is not kept this way yet"
		}
	}
	typ := "NoSchema"
	if m, ok := root.(map[string]any); ok {
		if ch, ok := m["configHub"].(map[string]any); ok {
			if s, ok := ch["configSchema"].(string); ok && s != "" {
				typ = s
			}
		}
	}
	node, found := walkJSON(root, segs)
	if found {
		switch tv := node.(type) {
		case bool:
			return []string{"set-bool-path", typ, CubPath(segs), strconv.FormatBool(tv)}, ""
		case json.Number:
			s := tv.String()
			if _, err := strconv.ParseInt(s, 10, 64); err == nil {
				return []string{"set-int-path", typ, CubPath(segs), s}, ""
			}
			return nil, "it is a number with a fraction, which cub sets as text"
		case string:
			return []string{"set-string-path", typ, CubPath(segs), tv}, ""
		default:
			return nil, "it is not a single value"
		}
	}
	fn, why := inferPathFunc(v.New)
	if why != "" {
		return nil, why
	}
	return []string{fn, typ, CubPath(segs), v.New}, ""
}

func setArgsAppTOML(f KeepFile, v Value) ([]string, string) {
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, err.Error()
	}
	typ := "NoSchema"
	vals, ok := flatSectionLines(data, false)
	if ok && vals["configHub.configSchema"] != "" {
		typ = vals["configHub.configSchema"]
	}
	// Detect whether the TOML file quotes this key's value so numeric strings
	// stay strings while bare integers/booleans use set-int-path / set-bool-path.
	quoted, found := tomlValueQuoted(data, v.Path)
	if found && quoted {
		return []string{"set-string-path", typ, v.Path, v.New}, ""
	}
	fn, why := inferPathFunc(v.New)
	if why != "" {
		return nil, why
	}
	return []string{fn, typ, v.Path, v.New}, ""
}

func tomlValueQuoted(data []byte, wantPath string) (quoted bool, found bool) {
	section := ""
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed[0] == '#' {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			header := stripInlineComment(trimmed, false)
			if strings.HasPrefix(header, "[") && strings.HasSuffix(header, "]") {
				section = strings.TrimSpace(strings.Trim(header, "[]"))
				continue
			}
		}
		i := strings.IndexByte(trimmed, '=')
		if i <= 0 {
			continue
		}
		k := strings.Trim(strings.TrimSpace(trimmed[:i]), `"'`)
		full := k
		if section != "" {
			full = section + "." + k
		}
		if full != wantPath {
			continue
		}
		rawVal := stripInlineComment(trimmed[i+1:], false)
		return len(rawVal) >= 2 && ((rawVal[0] == '"' && rawVal[len(rawVal)-1] == '"') || (rawVal[0] == '\'' && rawVal[len(rawVal)-1] == '\'')), true
	}
	return false, false
}

func mapping(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.DocumentNode && len(n.Content) == 1 {
		n = n.Content[0]
	}
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	return n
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

func scalar(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

func walk(n *yaml.Node, segs []segment) *yaml.Node {
	for _, s := range segs {
		switch {
		case n == nil:
			return nil
		case s.key != "":
			n = child(n, s.key)
		case n.Kind != yaml.SequenceNode:
			return nil
		case s.named:
			var found *yaml.Node
			for _, item := range n.Content {
				if scalar(child(item, "name")) == s.item {
					found = item
				}
			}
			n = found
		default:
			i, _ := strconv.Atoi(s.item)
			if i < 0 || i >= len(n.Content) {
				return nil
			}
			n = n.Content[i]
		}
	}
	return n
}

// putBack sets the value at the segments to what it was, keeping the type the
// file has for it, or takes it out when it was not there before.
func putBack(doc *yaml.Node, segs []segment, old string) error {
	parent := walk(doc, segs[:len(segs)-1])
	last := segs[len(segs)-1]
	if parent == nil {
		return fmt.Errorf("not found")
	}
	if last.key == "" {
		if old == "" && parent.Kind == yaml.SequenceNode {
			// An item the changes added to a list.
			var keep []*yaml.Node
			for i, item := range parent.Content {
				if (last.named && scalar(child(item, "name")) == last.item) || (!last.named && strconv.Itoa(i) == last.item) {
					continue
				}
				keep = append(keep, item)
			}
			parent.Content = keep
			return nil
		}
		return fmt.Errorf("a list item cannot be put back")
	}
	if parent.Kind != yaml.MappingNode {
		return fmt.Errorf("not a mapping")
	}
	for i := 0; i+1 < len(parent.Content); i += 2 {
		if parent.Content[i].Value != last.key {
			continue
		}
		if old == "" {
			parent.Content = append(parent.Content[:i], parent.Content[i+2:]...)
			return nil
		}
		v := parent.Content[i+1]
		if v.Kind != yaml.ScalarNode {
			return fmt.Errorf("not a single value")
		}
		v.Value = old
		if v.Tag == "!!int" || v.Tag == "!!bool" || v.Tag == "!!float" {
			if _, err := strconv.ParseFloat(old, 64); err != nil && old != "true" && old != "false" {
				v.Tag = "!!str"
			}
		}
		return nil
	}
	if old == "" {
		return nil
	}
	// Re-insert a key that was deleted by the recorded edit.
	tag := "!!str"
	if old == "true" || old == "false" {
		tag = "!!bool"
	} else if _, err := strconv.ParseInt(old, 10, 64); err == nil {
		tag = "!!int"
	} else if _, err := strconv.ParseFloat(old, 64); err == nil {
		tag = "!!float"
	}
	parent.Content = append(parent.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: last.key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: old},
	)
	return nil
}

// splitPath reads a value's name within a resource: keys separated by dots, a
// key in quotes when it holds dots, slashes or brackets itself (as label keys
// do), and list items in brackets, by name or position.
func splitPath(rest string) ([]segment, error) {
	var segs []segment
	for i := 0; i < len(rest); {
		switch rest[i] {
		case '.':
			i++
		case '"':
			var b strings.Builder
			j := i + 1
			for ; j < len(rest) && rest[j] != '"'; j++ {
				if rest[j] == '\\' && j+1 < len(rest) {
					j++
				}
				b.WriteByte(rest[j])
			}
			if j >= len(rest) {
				return nil, fmt.Errorf("cannot read %s", rest)
			}
			segs = append(segs, segment{key: b.String()})
			i = j + 1
		case '[':
			end := strings.IndexByte(rest[i:], ']')
			if end < 0 {
				return nil, fmt.Errorf("cannot read %s", rest)
			}
			sel := rest[i+1 : i+end]
			_, err := strconv.Atoi(sel)
			segs = append(segs, segment{item: sel, named: err != nil})
			i += end + 1
		default:
			j := i
			for j < len(rest) && rest[j] != '.' && rest[j] != '[' {
				j++
			}
			segs = append(segs, segment{key: rest[i:j]})
			i = j
		}
	}
	return segs, nil
}
