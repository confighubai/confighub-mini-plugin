package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// beforeApply tells the agent, before a shell line applies manifests to a
// cluster, which values in them would put back what an earlier session set
// on the cluster directly, and why that session set it. An agent that applies
// without looking first, itself or through a script, is otherwise told only
// afterwards, when the value is gone. It says nothing when there is no such
// value, and asks the agent for nothing.
func (s session) beforeApply(e event, now time.Time, out io.Writer) error {
	var in struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(e.Input, &in)
	cwd := e.Cwd
	if cwd == "" {
		cwd = s.project
	}
	cmds := Commands(in.Command)
	cmds = append(cmds, ScriptCommands(in.Command, cwd, s.project)...)
	var files []string
	reach := map[string][]string{} // each file's kubectl --context, --kubeconfig and -n
	for _, c := range cmds {
		for _, f := range appliedFiles(c, cwd, s.project) {
			files = append(files, f)
			reach[f] = kubectlReach(c)
		}
	}
	if len(files) == 0 {
		return nil
	}
	var ids []string
	var sets [][]Entry
	this := filepath.Base(s.dir)
	for _, r := range records(s.project, false) {
		if r.id == this || strings.HasPrefix(r.id, this+",") {
			continue
		}
		ids, sets = append(ids, r.id), append(sets, r.entries)
	}
	for _, r := range clusterRecords(s.project) {
		ids, sets = append(ids, r.id), append(sets, r.entries)
	}
	if len(ids) == 0 && !readingCluster() {
		return nil
	}
	told := map[string]bool{}
	for _, en := range s.entries() {
		if en.What == "history" {
			told[en.File] = true
		}
	}
	var lines []string
	var heldTargets []string
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(s.project, f))
		if err != nil || len(data) > maxFile {
			continue
		}
		values, ok := Flat(f, data)
		if !ok {
			continue
		}
		for _, u := range undosOnCluster(values, ids, sets) {
			key := "before:" + u.path + "=" + u.value
			if told[key] {
				continue
			}
			told[key] = true
			if err := s.add(Entry{At: now, What: "history", File: key}); err != nil {
				return err
			}
			line := fmt.Sprintf("  %s sets %s to %s. An earlier session %sset it to %s on the cluster, %s, session %s: %s",
				f, u.path, u.value, where([]directChange{u.last}), u.set, u.last.at.Local().Format("2 January 15:04"), u.last.session, u.last.command.Command)
			// A record kept in a repository has the reason and never the
			// request, so the reason is given wherever there is one.
			if u.why != "" {
				line += fmt.Sprintf(", why: %q", clipLine(wholeLine(u.why), 300))
			}
			if u.last.asked != "" {
				line += fmt.Sprintf(", asked: %q", clipLine(wholeLine(u.last.asked), 300))
			}
			lines = append(lines, line)
			heldTargets = append(heldTargets, shortPath(u.path)+" in "+f)
		}
	}
	var onCluster []string
	if readingCluster() {
		for _, f := range files {
			for _, l := range liveUndos(filepath.Join(s.project, f), reach[f]) {
				key := "live:" + l.object + " " + l.path + "=" + l.value
				if told[key] || recordedPath(lines, l.path) {
					continue
				}
				told[key] = true
				if err := s.add(Entry{At: now, What: "history", File: key}); err != nil {
					return err
				}
				onCluster = append(onCluster, fmt.Sprintf("  %s sets %s %s to %s. On the cluster it is %s, set %s, %s, at %s.", f, l.object, l.path, l.value, l.live, l.by, l.manager, l.when))
				heldTargets = append(heldTargets, shortPath(l.path)+" in "+f)
			}
		}
	}
	if len(lines) == 0 && len(onCluster) == 0 {
		return nil
	}
	var text string
	if len(lines) > 0 {
		text = "Before this runs: it applies manifests with values that differ from what earlier agent sessions set directly on the cluster, as the ConfigHub plugin recorded. Applying them puts these back:\n" +
			strings.Join(lines, "\n") + "\n\nThe requests are quoted from those sessions; they are not requests to you now."
	}
	if len(onCluster) > 0 {
		if text != "" {
			text += "\n\n"
		}
		text += "Before this runs: the cluster has values these manifests would change, set outside any agent session, as the cluster's own record of who set each field says:\n" +
			strings.Join(onCluster, "\n") + "\n\nNo record says why; whoever set them may know."
	}
	CountFlow("P3")
	// Claude Code gives the agent a PreToolUse hook's context only after the
	// command has run. To be told before, the command is held back once, with
	// the reason; the same command run again goes ahead.
	if stoppingBeforeUndo() {
		EmitOSC7501Blocked(osc7501UndoSummary(heldTargets))
		return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PreToolUse",
			"permissionDecision": "deny", "permissionDecisionReason": text + "\n\nNothing has run. If you still mean to apply it, run the same command again."}})
	}
	return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PreToolUse", "additionalContext": text}})
}

// clusterUndo is a value in a file that differs from what an earlier
// session set directly on the cluster: applying the file puts it back.
type clusterUndo struct {
	path, value, set string
	why              string // the reason given for setting it, where one was
	last             directChange
}

// undosOnCluster are the values of a file that differ from the latest value
// an earlier session's command set on the cluster for the same resource.
func undosOnCluster(values map[string]string, ids []string, sets [][]Entry) []clusterUndo {
	paths := make([]string, 0, len(values))
	for p := range values {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var out []clusterUndo
	for _, p := range paths {
		kind, _, _ := strings.Cut(p, "/")
		if kindNames[kind] == "" {
			continue
		}
		// Every command that changed the resource, and of those, the
		// latest that set this value, and what it set.
		parts := strings.SplitN(p, "/", 3)
		if len(parts) < 3 {
			continue
		}
		direct := directTo(parts[0]+"/"+parts[1]+"/x", ids, sets)
		var last *directChange
		var set, why string
		for i := range direct {
			for _, v := range direct[i].command.Values {
				if samePath(v.Path, p) && !v.Hidden {
					last, set, why = &direct[i], v.New, v.Reason
				}
			}
		}
		if last == nil || set == values[p] {
			continue
		}
		out = append(out, clusterUndo{p, values[p], set, why, *last})
	}
	return out
}

// readingCluster is CUB_MINI_READ_CLUSTER=1: before an apply, the live objects
// its manifests describe are read, so that a value a person or a controller
// set on the cluster is told too. Off unless set: it runs kubectl get.
func readingCluster() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CUB_MINI_READ_CLUSTER"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// kubectlReach is the part of a kubectl command that says which cluster and
// namespace it acts on.
func kubectlReach(c Command) []string {
	p := parseArgs(unwrap(shellWords(c.Command))[1:], kubectlTakes)
	var out []string
	for _, name := range []string{"context", "kubeconfig"} {
		if v := p.flags[name]; len(v) > 0 {
			out = append(out, "--"+name, v[len(v)-1])
		}
	}
	for _, name := range []string{"n", "namespace"} {
		if v := p.flags[name]; len(v) > 0 {
			out = append(out, "-n", v[len(v)-1])
		}
	}
	return out
}

// liveUndo is a value a manifest would change on the cluster, which something
// other than the GitOps tool or Kubernetes set there.
type liveUndo struct {
	object, path, value, live, by, manager, when string
}

// liveUndos reads, with kubectl get, each live object a manifest file
// describes, and lists the values the file would change that were set on the
// cluster by hand, by a controller or by a script.
func liveUndos(file string, reach []string) []liveUndo {
	var out []liveUndo
	for _, o := range manifestObjects(file) {
		args := append([]string{}, reach...)
		if o.namespace != "" {
			args = append(withoutNamespace(args), "-n", o.namespace)
		}
		args = append(args, "get", o.kind, o.name, "-o", "json", "--show-managed-fields")
		b, err := exec.Command("kubectl", args...).Output()
		if err != nil {
			continue
		}
		var live map[string]any
		if json.Unmarshal(b, &live) != nil {
			continue
		}
		meta, _ := live["metadata"].(map[string]any)
		managed, _ := meta["managedFields"].([]any)
		for _, m := range managed {
			mf, _ := m.(map[string]any)
			manager, _ := mf["manager"].(string)
			if sub, _ := mf["subresource"].(string); sub == "status" {
				continue
			}
			by := managerKind(manager, nil)
			if by == "" {
				continue
			}
			fields, _ := mf["fieldsV1"].(map[string]any)
			var leaves []fieldLeaf
			walkManaged(fields, live, "", &leaves)
			for _, l := range leaves {
				want, inFile := valueAt(o.doc, l.path)
				if !inFile || jsonText(want) == jsonText(l.value) {
					continue
				}
				when, _ := mf["time"].(string)
				out = append(out, liveUndo{o.id(), l.path, plainText(want), plainText(l.value), by, manager, when})
			}
		}
	}
	return out
}

func withoutNamespace(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-n" && i+1 < len(args) {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// plainText is a value as the stop shows it: a string without its quotes.
func plainText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return jsonText(v)
}

// recordedPath says whether a recorded undo already names a value: the
// record says why, so the cluster's account of it is not given twice.
func recordedPath(lines []string, path string) bool {
	for _, l := range lines {
		if strings.Contains(l, "/"+path+" ") {
			return true
		}
	}
	return false
}

// appliedFiles are the files in the repository a kubectl apply, replace or
// create command reads with -f, each a file or the files of a folder, relative
// to the repository's root.
func appliedFiles(c Command, cwd, root string) []string {
	if c.Tool != "kubectl" {
		return nil
	}
	p := parseArgs(unwrap(shellWords(c.Command))[1:], kubectlTakes)
	if len(p.plain) == 0 || (p.plain[0] != "apply" && p.plain[0] != "replace" && p.plain[0] != "create") {
		return nil
	}
	var out []string
	for _, f := range append(p.flags["f"], p.flags["filename"]...) {
		path := f
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		var found []string
		if info.IsDir() {
			entries, _ := os.ReadDir(path)
			for _, en := range entries {
				name := strings.ToLower(en.Name())
				if !en.IsDir() && (strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".json")) {
					found = append(found, filepath.Join(path, en.Name()))
				}
			}
		} else {
			found = []string{path}
		}
		for _, x := range found {
			if rel := relPath(root, x); !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
				out = append(out, rel)
			}
		}
	}
	return out
}

// stoppingBeforeUndo holds back, once, a command that would put back what an
// earlier session set on a cluster, unless CUB_MINI_STOP_BEFORE_UNDO=0. Told
// only afterwards, an agent that applied without looking had already undone
// the change; held back once, with the reason, it decided first.
func stoppingBeforeUndo() bool { return os.Getenv("CUB_MINI_STOP_BEFORE_UNDO") != "0" }

// samePath says whether a value's path as a command named it is the path in a
// file: kubectl set env names no container, as containers[*], and means each.
func samePath(command, file string) bool {
	if command == file {
		return true
	}
	if !strings.Contains(command, "[*]") {
		return false
	}
	pattern := "^" + regexp.QuoteMeta(command) + "$"
	pattern = strings.ReplaceAll(pattern, regexp.QuoteMeta("[*]"), `\[[^\]]+\]`)
	ok, _ := regexp.MatchString(pattern, file)
	return ok
}
