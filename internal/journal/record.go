package journal

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The record of what agents changed in a folder's files is the history of
// each value, with the request or reason behind each change. Moving to a hub,
// it goes with the files: each file becomes a Component whose base is the file
// as it was before the first recorded change, and each recorded change a
// revision of its local variant, described by its request or reason.

// A RecordStep is one recorded change to a file: what a request changed, or
// what was changed outside an agent session.
type RecordStep struct {
	At      time.Time
	Session string
	Model   string
	Asked   string
	Outside string
	Values  []Value
	// Command: the step set these values on a cluster with this command, not
	// in the file, which describes the same resource. What the file had is
	// not changed by it.
	Command string
	// Cost is the model use of the turn that made the step, when it was
	// kept; a turn that changed several files has the same cost in each.
	Cost *TurnCost
}

// stepCost is the cost of the turn that made a step, when model use is kept
// and the step was an agent's.
func stepCost(r sessionRecord, outside string, at time.Time) *TurnCost {
	if outside != "" || !keepingUsage() {
		return nil
	}
	// A session read from the repository is the same session as on this
	// machine, and its turns the same turns.
	return turnCostAt(strings.TrimSuffix(r.id, fromRepository), r.entries, at)
}

// A FileRecord is a file's recorded history, oldest first. Its KeepFile holds
// every value changed, from where it started to where it ended.
type FileRecord struct {
	KeepFile
	Steps []RecordStep
}

// RecordHistory is the recorded history of each file in a folder, from this
// machine's sessions and the records in the repository.
func RecordHistory(project string) []FileRecord {
	byFile := map[string]*FileRecord{}
	var order []string
	recs := records(project, false)
	hasClusterCmd := false
	for _, r := range recs {
		for _, en := range r.entries {
			if en.What == "command" && en.Command != nil && en.Command.Changes && !en.Command.Failed {
				hasClusterCmd = true
				break
			}
		}
		for _, t := range turns(r.entries) {
			for _, f := range t.files {
				fc := t.byFile[f]
				if fc == nil || len(fc.values) == 0 {
					continue
				}
				fr := byFile[f]
				if fr == nil {
					p := f
					if !filepath.IsAbs(p) {
						p = filepath.Join(project, p)
					}
					fr = &FileRecord{KeepFile: KeepFile{File: f, Path: p, Kind: fc.kind}}
					byFile[f] = fr
					order = append(order, f)
				}
				values := append([]Value(nil), fc.values...)
				fr.Steps = append(fr.Steps, RecordStep{At: t.at, Session: short(r.id), Model: sessionModel(r.entries), Asked: t.asked, Outside: t.outside, Values: values, Cost: stepCost(r, t.outside, t.at)})
			}
		}
	}
	// Values set on a cluster by a command go with the file in the folder that
	// describes the same resource, as later versions of it.
	if hasClusterCmd {
		described := describedBy(project)
		for _, r := range recs {
			asked := ""
			// The steps made from this session's commands, for the reasons given
			// for them later.
			type stepAt struct {
				file string
				i    int
			}
			var made []stepAt
			for _, en := range r.entries {
				if en.What == "prompt" {
					asked = en.Text
				}
				if en.What == "reason" && en.File == onTheCluster {
					for _, rv := range en.Values {
						for _, m := range made {
							st := &byFile[m.file].Steps[m.i]
							for k := range st.Values {
								if st.Values[k].Path == rv.Path {
									st.Values[k].Reason = rv.Reason
								}
							}
						}
					}
					continue
				}
				if en.What != "command" || en.Command == nil || !en.Command.Changes || en.Command.Failed {
					continue
				}
				byTarget := map[string][]Value{}
				var files []string
				for _, v := range en.Command.Values {
					parts := strings.SplitN(v.Path, "/", 3)
					if len(parts) < 3 || v.Hidden {
						continue
					}
					f := described[parts[0]+"/"+parts[1]]
					if f == "" {
						continue
					}
					if _, seen := byTarget[f]; !seen {
						files = append(files, f)
					}
					byTarget[f] = append(byTarget[f], v)
				}
				for _, f := range files {
					fr := byFile[f]
					if fr == nil {
						data, _ := os.ReadFile(filepath.Join(project, f))
						fr = &FileRecord{KeepFile: KeepFile{File: f, Path: filepath.Join(project, f), Kind: Kind(f, data)}}
						byFile[f] = fr
						order = append(order, f)
					}
					fr.Steps = append(fr.Steps, RecordStep{At: en.At, Session: short(r.id), Model: sessionModel(r.entries), Asked: asked, Values: byTarget[f], Command: en.Command.Command, Cost: stepCost(r, "", en.At)})
					made = append(made, stepAt{f, len(fr.Steps) - 1})
				}
			}
		}
	}
	sort.Strings(order)
	var out []FileRecord
	for _, f := range order {
		fr := byFile[f]
		sort.SliceStable(fr.Steps, func(i, j int) bool { return fr.Steps[i].At.Before(fr.Steps[j].At) })
		for _, st := range fr.Steps {
			if st.Command == "" {
				fr.Values = merge(fr.Values, append([]Value(nil), st.Values...))
			}
		}
		out = append(out, *fr)
	}
	return out
}

// ClusterOnly lists the values commands set on a cluster that no file in the
// folder describes, so that nothing here can keep them, each with its command.
func ClusterOnly(project string) []string {
	described := describedBy(project)
	var out []string
	seen := map[string]bool{}
	for _, r := range records(project, false) {
		for _, en := range r.entries {
			if en.What != "command" || en.Command == nil || !en.Command.Changes || en.Command.Failed {
				continue
			}
			for _, v := range en.Command.Values {
				parts := strings.SplitN(v.Path, "/", 3)
				if len(parts) == 3 && described[parts[0]+"/"+parts[1]] != "" {
					continue
				}
				if line := v.Path + " (" + en.Command.Command + ")"; !seen[line] {
					seen[line] = true
					out = append(out, line)
				}
			}
		}
	}
	return out
}

// describedBy maps each Kubernetes resource a file in the folder describes,
// as Kind/name, to that file, from the folder's root.
func describedBy(project string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(project, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if n := d.Name(); p != project && (strings.HasPrefix(n, ".") || n == "node_modules" || n == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !isYAML(strings.ToLower(d.Name())) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxFile {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || Kind(p, data) != "Kubernetes" {
			return nil
		}
		values, ok := Flat(p, data)
		if !ok {
			return nil
		}
		rel := relPath(project, p)
		for path := range values {
			if parts := strings.SplitN(path, "/", 3); len(parts) == 3 {
				if _, there := out[parts[0]+"/"+parts[1]]; !there {
					out[parts[0]+"/"+parts[1]] = rel
				}
			}
		}
		return nil
	})
	return out
}

// ChangeDesc is a recorded change's description in a hub: its reason, the
// request it was made for, or how it was changed outside an agent session,
// and the session and time it was recorded.
func ChangeDesc(st RecordStep, v Value) string {
	var desc string
	switch {
	case st.Outside != "":
		desc = "Changed outside an agent session, " + st.Outside
	case st.Command != "" && v.Reason != "":
		desc = v.Reason + "; set on the cluster with " + st.Command
	case st.Command != "" && strings.TrimSpace(st.Asked) != "":
		desc = "Set on the cluster with " + st.Command + "; asked: " + strings.Join(strings.Fields(st.Asked), " ")
	case st.Command != "":
		desc = "Set on the cluster with " + st.Command
	case v.Reason != "":
		desc = v.Reason
	case strings.TrimSpace(st.Asked) != "":
		desc = "Asked: " + strings.Join(strings.Fields(st.Asked), " ")
	default:
		desc = "Changed by an agent"
	}
	desc = clipLine(desc, 200)
	when := st.At.Local().Format("2 January 2006 15:04")
	if st.Outside != "" {
		return fmt.Sprintf("%s (noticed %s)", desc, when)
	}
	desc += " " + AgentNote(st.Model, st.Session, st.At)
	// The agent's decision follows, in what a hub's description has room for.
	if note := DecisionNote(v, maxDescription-len(desc)-1); note != "" {
		desc += " " + note
	}
	return desc
}

// maxDescription keeps a revision's description under the 1024 bytes ConfigHub
// takes for one, with room for what a hub adds after it.
const maxDescription = 1000

// AgentNote names who made a change in a hub's revision: the revision's author
// is the person whose key copied it there, so that alone would say the person did.
func AgentNote(model, session string, at time.Time) string {
	when := at.Local().Format("2 January 2006 15:04")
	if model == "" {
		return fmt.Sprintf("(agent session %s, %s)", session, when)
	}
	return fmt.Sprintf("(agent %s, session %s, %s)", model, session, when)
}

func sessionModel(es []Entry) string {
	for _, e := range es {
		if e.What == "model" {
			return e.Text
		}
	}
	return ""
}

// NoticeOutside records what has changed in the folder's files since agent
// sessions last left them, as a session does when it starts, so that a history
// read now has it, once.
func NoticeOutside(project string) error {
	s := session{dir: filepath.Join(Dir(), key(project), "noticed-"+time.Now().UTC().Format("20060102T150405")), project: project}
	return s.noticeOutside(time.Now())
}

// SetArgsTo is SetArgs for the value a change set, which may not be the value
// the file has now.
func SetArgsTo(f KeepFile, v Value) ([]string, string) {
	args, why := SetArgs(f, v)
	if why != "" || len(args) < 4 {
		return args, why
	}
	fnIdx := len(args) - 4
	switch args[fnIdx] {
	case "set-string-path", "set-int-path", "set-bool-path":
		args[len(args)-1] = v.New
		if args[fnIdx] == "set-int-path" {
			if _, err := strconv.ParseInt(v.New, 10, 64); err != nil {
				args[fnIdx] = "set-string-path"
			}
		} else if args[fnIdx] == "set-bool-path" && v.New != "true" && v.New != "false" {
			args[fnIdx] = "set-string-path"
		}
	}
	return args, why
}

// What has been copied from a folder's record into each hub, so that copying
// again takes only the changes recorded since: by cub context, the time of the
// latest change copied of each Component.
type copied map[string]map[string]time.Time

func copiedPath(project string) string { return filepath.Join(Dir(), key(project), "copied.json") }

func readCopied(project string) copied {
	c := copied{}
	if b, err := os.ReadFile(copiedPath(project)); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

// CopiedThrough is the time of the latest recorded change copied into a hub's
// Component, or zero.
func CopiedThrough(project, context, component string) time.Time {
	return readCopied(project)[context][component]
}

// NoteCopied notes that a Component in a hub has the recorded changes up to
// through.
func NoteCopied(project, context, component string, through time.Time) error {
	c := readCopied(project)
	if c[context] == nil {
		c[context] = map[string]time.Time{}
	}
	c[context][component] = through
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(copiedPath(project)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(copiedPath(project), b, 0o600)
}
