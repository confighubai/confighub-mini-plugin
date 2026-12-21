package journal

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A Refusal is a change a person refused, with their reason, as cub mini
// refuse leaves it on this machine or the hub keeps it: the next agent that
// finds a refused value where production would take it is told.
type Refusal struct {
	App    string    `json:"app"`
	Order  string    `json:"order"` // BASE/ORDER
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
	// For is the Spaces the refused order was headed for.
	For    []string       `json:"for,omitempty"`
	Values []RefusedValue `json:"values"`
	// Production says the order was headed for the app's production copy.
	Production bool `json:"production"`
	// File says the order proposed production's own values, from its own
	// file, rather than the values every copy shares.
	File bool `json:"file,omitempty"`
	// From is where the plugin read it: "hub", with the agent's own key, or
	// "this machine", from what cub mini refuse left.
	From string `json:"-"`
}

// A RefusedValue is one key and the value refused for it.
type RefusedValue struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// refusalsFile is where cub mini refuse leaves refusals for the plugin, in a
// cub configuration's record folder.
func refusalsFile(dir string) string { return filepath.Join(dir, "refusals.jsonl") }

// NoteRefusal keeps a refusal on this machine, beside the record of the cub
// configuration in use, where the plugin's hook reads it for the person's own
// sessions and for those of the agents cub mini require-approval --agent made
// beside it.
func NoteRefusal(r Refusal) error {
	if r.App == "" || len(r.Values) == 0 {
		return nil
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(refusalsFile(Dir()), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// HubRefusals, when set, reads an app's refusals from its hub with the
// agent's own key. The package that knows how to reach the hub sets it; it
// returns nil when the key cannot read them.
var HubRefusals func(app string) []Refusal

// refusalDirs are the record folders whose refusals this session reads: its
// own, and, for an agent's configuration made beside the person's, the
// person's, where cub mini refuse ran.
func refusalDirs() []string {
	own := Dir()
	out := []string{own}
	cfg := filepath.Dir(own)
	if i := strings.LastIndex(filepath.Base(cfg), "-agent-"); i > 0 {
		person := filepath.Join(filepath.Dir(cfg), filepath.Base(cfg)[:i])
		out = append(out, filepath.Join(person, "agent-changes"))
	}
	return out
}

// refusalsOf is an app's refusals for production, from the hub where the
// agent's key can read them and from what cub mini refuse left on this
// machine, each order once, the latest first.
func refusalsOf(app string) []Refusal {
	var all []Refusal
	if HubRefusals != nil {
		for _, r := range HubRefusals(app) {
			r.From = "hub"
			all = append(all, r)
		}
	}
	for _, d := range refusalDirs() {
		f, err := os.Open(refusalsFile(d))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			var r Refusal
			if json.Unmarshal(sc.Bytes(), &r) == nil && r.App == app {
				r.From = "this machine"
				all = append(all, r)
			}
		}
		f.Close()
	}
	// The hub's copy of an order is kept over this machine's, as it is
	// what the hub holds now.
	seen := map[string]bool{}
	var out []Refusal
	for _, r := range all {
		if !r.Production || seen[r.Order] {
			continue
		}
		seen[r.Order] = true
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// refusalReason is a person's reason as the agent is given it: one line, no
// control characters, and no credential.
func refusalReason(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ' '
		}
		return r
	}, s)
	s = clipLine(wholeLine(scrub(s, nil)), 200)
	if strings.Contains(s, credential) {
		return "(not shown, as it looks like it holds a credential)"
	}
	return s
}

// refusedHere is what the agent is told of the values a person refused for
// production that a file holds now, where production would take them; ""
// when there are none. values are the file's values now.
func refusedHere(root, file string, values map[string]string) (string, []string) {
	base := filepath.Base(file)
	dir := filepath.Join(root, filepath.Dir(file))
	app := AdoptedName(dir)
	if app == "" {
		return "", nil
	}
	own := ""
	if prod := productionOwnFile(root, file); prod != "" {
		own = prod
	}
	isProdFile := strings.HasPrefix(base, ".env.") && productionName(strings.TrimPrefix(base, ".env."))
	if !sharedEnvNames[base] && !isProdFile {
		return "", nil
	}
	var lines, from []string
	told := map[string]bool{}
	for _, r := range refusalsOf(app) {
		for _, v := range r.Values {
			now, ok := values[v.Key]
			if !ok || now != v.Value || told[v.Key] {
				continue
			}
			// A shared file's value reaches production only where
			// production's own file does not set the key.
			if sharedEnvNames[base] {
				if r.File {
					continue
				}
				if own != "" {
					if prodValues, readable := readEnvInside(root, own); !readable {
						continue
					} else if _, sets := prodValues[v.Key]; sets {
						continue
					}
				}
			}
			told[v.Key] = true
			shown := v.Key + "=" + v.Value
			if Credential(v.Key, v.Value) {
				shown = v.Key + "'s value"
			}
			when := r.At.Local().Format("2 January 15:04")
			line := fmt.Sprintf("A person refused %s for production on %s, with this reason: %q. %s still sets it", shown, when, refusalReason(r.Reason), file)
			if sharedEnvNames[base] {
				line += ", and production reads it from there"
			}
			line += "."
			if sharedEnvNames[base] {
				if stg := stagingOwnFile(root, file); stg != "" {
					line += fmt.Sprintf(" If it is still wanted for staging, %s changes staging only.", stg)
				}
			}
			lines = append(lines, line)
			from = append(from, r.From)
		}
	}
	if len(lines) == 0 {
		return "", nil
	}
	return "ConfigHub plugin: " + strings.Join(lines, " ") + " If you propose it for production again, tell the person they refused it before.", from
}

// productionOwnFile is the env file beside file that is production's own,
// relative to root, or "".
func productionOwnFile(root, file string) string {
	for _, o := range envOwnFiles(root, file) {
		if productionName(o.env) {
			return o.own
		}
	}
	return ""
}

// stagingOwnFile is the env file beside file that is staging's own, or "".
func stagingOwnFile(root, file string) string {
	for _, o := range envOwnFiles(root, file) {
		if envRank(o.env) == "2" {
			return o.own
		}
	}
	return ""
}

// envFileName says a file is an app's env settings file: a shared one, or an
// environment's own.
func envFileName(file string) bool {
	base := filepath.Base(file)
	return sharedEnvNames[base] || strings.HasPrefix(base, ".env.")
}

// refusalNote is what the agent is told, once a session for each file, of a
// refused value that one of these files holds where production would take
// it; "" when there is nothing to tell. Only an app a hub holds has refusals.
func (s session) refusalNote(files []string, now time.Time) (string, error) {
	told := map[string]bool{}
	for _, en := range s.entries() {
		if en.What == "refusal" {
			told[en.File] = true
		}
	}
	var parts []string
	for _, f := range files {
		f = filepath.ToSlash(f)
		if told[f] || !envFileName(f) || strings.HasPrefix(f, "..") || filepath.IsAbs(f) {
			continue
		}
		if AdoptedName(filepath.Join(s.project, filepath.Dir(f))) == "" {
			continue
		}
		values, ok := readEnvInside(s.project, f)
		if !ok {
			continue
		}
		text, from := refusedHere(s.project, f, values)
		if text == "" {
			continue
		}
		told[f] = true
		// Where each refusal was read is kept, so that a run can say whether
		// the hub or this machine told the agent.
		if err := s.add(Entry{At: now, What: "refusal", File: f, Text: strings.Join(from, ",")}); err != nil {
			return "", err
		}
		parts = append(parts, text)
	}
	if len(parts) > 0 {
		CountFlow("P3")
	}
	return strings.Join(parts, "\n\n"), nil
}
