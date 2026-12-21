package journal

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Files change between agent sessions too: a person edits one by hand, Git
// brings a teammate's commit, a generator rewrites it. No hook sees that. The
// record keeps, for the folder, each file's values as an agent session last
// left them, with credentials masked; at the start of each session and each
// request it compares the files with them, and records a difference as changed
// outside an agent session, before the request, so it is never put down to
// the agent.

// lastState is a file's values as an agent session last left them.
type lastState struct {
	File   string            `json:"file"`
	Values map[string]string `json:"values"`
}

func (s session) lastDir() string { return filepath.Join(filepath.Dir(s.dir), "last") }

// noteLast keeps a file's values, as an agent session leaves them.
func (s session) noteLast(rel string, values map[string]string) {
	b, err := json.Marshal(lastState{File: rel, Values: s.masked(values)})
	if err == nil && os.MkdirAll(s.lastDir(), 0o700) == nil {
		_ = os.WriteFile(filepath.Join(s.lastDir(), hash(rel)+".json"), b, 0o600)
	}
}

// noticeOutside records each file an agent session changed whose values have
// changed since, outside any agent session.
func (s session) noticeOutside(now time.Time) error {
	list, _ := os.ReadDir(s.lastDir())
	var states []lastState
	for _, d := range list {
		b, err := os.ReadFile(filepath.Join(s.lastDir(), d.Name()))
		if err != nil {
			continue
		}
		var st lastState
		if json.Unmarshal(b, &st) == nil && st.File != "" {
			states = append(states, st)
		}
	}
	sort.Slice(states, func(i, j int) bool { return states[i].File < states[j].File })
	for _, st := range states {
		data, err := os.ReadFile(filepath.Join(s.project, st.File))
		if err != nil || len(data) > maxFile {
			continue
		}
		current, ok := Flat(st.File, data)
		if !ok {
			continue
		}
		values := Compare(st.Values, s.masked(current))
		if len(values) == 0 {
			continue
		}
		en := Entry{At: now, What: "change", File: st.File, Kind: Kind(st.File, data), Values: values, Outside: s.howChanged(st.File, data)}
		if err := s.add(en); err != nil {
			return err
		}
		s.noteLast(st.File, current)
	}
	return nil
}

// howChanged says how a file came to change outside an agent session, as far
// as can be told: from Git, when it is now as Git's latest commit has it (a
// pull, a checkout), and otherwise by hand or by another program.
func (s session) howChanged(rel string, data []byte) string {
	full := filepath.Join(s.project, rel)
	dir, base := filepath.Dir(full), filepath.Base(full)
	committed, err := exec.Command("git", "-C", dir, "show", "HEAD:./"+base).Output()
	if err == nil && string(committed) == string(data) {
		if line, err := exec.Command("git", "-C", dir, "log", "-1", "--format=%h by %an, %s", "--", base).Output(); err == nil && len(line) > 0 {
			return "the file is now as Git's latest commit to it has it: " + clipLine(s.clean(strings.TrimSpace(string(line))), 160)
		}
		return "the file is now as Git's latest commit has it"
	}
	return "by hand, or by another program"
}
