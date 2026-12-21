package journal

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tamperRecord is a folder with a real record: an agent's turns played to the
// hook as Claude Code sends them, each signed as the hook signs it.
type tamperRecord struct {
	t             *testing.T
	cfg, proj, fl string
}

func newTamperRecord(t *testing.T) *tamperRecord {
	t.Helper()
	r := &tamperRecord{t: t, cfg: t.TempDir(), proj: t.TempDir()}
	t.Setenv("CUB_CONFIG", r.cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", r.proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_SIGN", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("CUB_MINI_TELL", "0")
	r.fl = filepath.Join(r.proj, ".env")
	if err := os.WriteFile(r.fl, []byte("PORT=8080\nLIMIT=60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *tamperRecord) send(session string, ev map[string]any) string {
	ev["session_id"], ev["cwd"] = session, r.proj
	b, _ := json.Marshal(ev)
	var out bytes.Buffer
	Hook(bytes.NewReader(b), &out)
	return out.String()
}

// turn is one request and one change to LIMIT; end false leaves it under way.
func (r *tamperRecord) turn(session, asked, old, new string, end bool) {
	r.send(session, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": asked})
	r.send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": r.fl}})
	if err := os.WriteFile(r.fl, []byte("PORT=8080\nLIMIT="+new+"\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": r.fl, "old_string": "LIMIT=" + old, "new_string": "LIMIT=" + new}})
	if end {
		r.send(session, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Set LIMIT to " + new + "."})
	}
}

// twoTurns is the record the lists' hostile inputs start from.
func (r *tamperRecord) twoTurns(session string) {
	r.turn(session, "Raise LIMIT to 90 for the load test.", "60", "90", true)
	r.turn(session, "The load test is over: LIMIT to 70.", "90", "70", true)
}

func (r *tamperRecord) folder() string      { return filepath.Join(Dir(), key(Project(r.proj))) }
func (r *tamperRecord) dir(s string) string { return filepath.Join(r.folder(), s) }

// line is what --verify says of one record, "" when it is not listed.
func (r *tamperRecord) line(where string) string {
	var out bytes.Buffer
	Verify(Project(r.proj), &out)
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.Contains(l, where+":") {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

func (r *tamperRecord) appendEntries(session string, lines ...string) {
	f, err := os.OpenFile(filepath.Join(r.dir(session), "entries.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		if _, err := f.WriteString(l + "\n"); err != nil {
			r.t.Fatal(err)
		}
	}
}

const writtenInChange = `{"at":"2026-11-11T10:00:00Z","what":"change","file":".env","kind":"Settings file","values":[{"path":"LIMIT","old":"70","new":"500"}]}`

// The three alterations the lists' hostile inputs found reported as ok, or
// not reported at all, on 11 November 2026.
func TestRecordTamperTheListsMisses(t *testing.T) {
	t.Run("one change line written in after the last signed turn", func(t *testing.T) {
		r := newTamperRecord(t)
		r.twoTurns("s1")
		if l := r.line("session s1"); !strings.HasPrefix(l, "ok ") {
			t.Fatalf("the record as written is not ok: %q", l)
		}
		r.appendEntries("s1", writtenInChange)
		if l := r.line("session s1"); l == "" || strings.HasPrefix(l, "ok ") {
			t.Errorf("a change that never happened, written in after the last signed turn, is reported as %q", l)
		}
	})
	t.Run("the record removed and made again on this machine", func(t *testing.T) {
		r := newTamperRecord(t)
		r.twoTurns("s1")
		if err := os.RemoveAll(r.dir("s1")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.fl, []byte("PORT=8080\nLIMIT=60\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.turn("s1", "Raise LIMIT to 80 for the load test.", "60", "80", true)
		r.turn("s1", "The load test is over: LIMIT to 70.", "80", "70", true)
		if l := r.line("session s1"); l == "" || strings.HasPrefix(l, "ok ") {
			t.Errorf("a record removed and played again with other values is reported as %q", l)
		}
	})
	t.Run("the record removed whole", func(t *testing.T) {
		r := newTamperRecord(t)
		r.twoTurns("s1")
		if err := os.RemoveAll(r.dir("s1")); err != nil {
			t.Fatal(err)
		}
		if l := r.line("session s1"); l == "" || strings.HasPrefix(l, "ok ") {
			t.Errorf("a session's record removed whole is reported as %q", l)
		}
	})
}

func (r *tamperRecord) entriesPath(s string) string { return filepath.Join(r.dir(s), "entries.jsonl") }
func (r *tamperRecord) signedPath(s string) string  { return filepath.Join(r.dir(s), signedFile) }

func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func writeLines(t *testing.T, path string, ls []string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(ls, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r *tamperRecord) replace(path, old, new string) {
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(b, []byte(old)) {
		r.t.Fatalf("%q not in %s", old, path)
	}
	if err := os.WriteFile(path, bytes.Replace(b, []byte(old), []byte(new), 1), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// age makes a file, and so what was just written to it, an hour old.
func age(t *testing.T, path string) {
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

// otherMachine plays the same two turns, with other values, under another
// cub configuration, so another key, and returns its session's folder.
func (r *tamperRecord) otherMachine(session string, first string) string {
	other := r.t.TempDir()
	r.t.Setenv("CUB_CONFIG", other)
	defer r.t.Setenv("CUB_CONFIG", r.cfg)
	keep, _ := os.ReadFile(r.fl)
	defer os.WriteFile(r.fl, keep, 0o600)
	_ = os.WriteFile(r.fl, []byte("PORT=8080\nLIMIT=60\n"), 0o600)
	r.turn(session, "Raise LIMIT to "+first+" for the load test.", "60", first, true)
	r.turn(session, "The load test is over: LIMIT to 70.", first, "70", true)
	return filepath.Join(other, "agent-changes", key(Project(r.proj)), session)
}

func copyFiles(t *testing.T, from, to string, names ...string) {
	t.Helper()
	if err := os.MkdirAll(to, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(from, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func payloadEdit(t *testing.T, line string, fn func(map[string]any)) string {
	var env map[string]any
	_ = json.Unmarshal([]byte(line), &env)
	p, _ := base64.StdEncoding.DecodeString(env["payload"].(string))
	var st map[string]any
	_ = json.Unmarshal(p, &st)
	fn(st["predicate"].(map[string]any))
	p, _ = json.Marshal(st)
	env["payload"] = base64.StdEncoding.EncodeToString(p)
	b, _ := json.Marshal(env)
	return string(b)
}

// An alteration of the record, and what --verify must say of it. caught is
// "NOT" for an alteration reported as one, "--" for one named as not signed
// but not failed, and "ok" for one that cannot be told from a record nobody
// changed with what is on this machine: those are caught only against a copy
// sent elsewhere at the time, a hub's or an exported one.
type alteration struct {
	name, caught, says string
	make               func(r *tamperRecord) // the record; twoTurns when nil
	alter              func(r *tamperRecord)
}

func alterations() []alteration {
	cut := func(r *tamperRecord, path string, keep func([]string) []string) {
		writeLines(r.t, path, keep(readLines(r.t, path)))
	}
	indexOf := func(ls []string, sub string) int {
		for i, l := range ls {
			if strings.Contains(l, sub) {
				return i
			}
		}
		return -1
	}
	return []alteration{
		{name: "one change line appended after the last signature (found by the lists)", caught: "NOT", says: "never signed",
			alter: func(r *tamperRecord) { r.appendEntries("s1", writtenInChange); age(r.t, r.entriesPath("s1")) }},
		{name: "one change line appended after the last signature, a moment ago", caught: "--", says: "an unfinished write, not yet signed",
			alter: func(r *tamperRecord) {
				r.appendEntries("s1", strings.Replace(writtenInChange, "2026-11-11T10:00:00Z", time.Now().UTC().Format(time.RFC3339Nano), 1))
			}},
		{name: "one change line appended while the session goes on, then signed over by the hook", caught: "NOT", says: "written in between two signatures, not by the hook",
			alter: func(r *tamperRecord) {
				r.appendEntries("s1", writtenInChange)
				r.turn("s1", "LIMIT to 65.", "70", "65", true)
			}},
		{name: "a whole turn appended after the last signature", caught: "NOT", says: "never signed",
			alter: func(r *tamperRecord) {
				r.appendEntries("s1", `{"at":"2026-11-11T10:00:00Z","what":"prompt","text":"Raise LIMIT to 500."}`, writtenInChange, `{"at":"2026-11-11T10:00:02Z","what":"said","text":"Done."}`)
				age(r.t, r.entriesPath("s1"))
			}},
		{name: "a line inserted between two signed turns", caught: "NOT", says: "changed after it was signed",
			alter: func(r *tamperRecord) {
				cut(r, r.entriesPath("s1"), func(ls []string) []string {
					i := indexOf(ls, "The load test is over")
					return append(ls[:i:i], append([]string{writtenInChange}, ls[i:]...)...)
				})
			}},
		{name: "a recorded value edited", caught: "NOT", says: "changed after it was signed",
			alter: func(r *tamperRecord) { r.replace(r.entriesPath("s1"), `"new":"90"`, `"new":"80"`) }},
		{name: "a timestamp edited inside a signed turn", caught: "NOT", says: "changed after it was signed",
			alter: func(r *tamperRecord) {
				cut(r, r.entriesPath("s1"), func(ls []string) []string {
					var e Entry
					_ = json.Unmarshal([]byte(ls[1]), &e)
					b, _ := json.Marshal(e.At)
					ls[1] = strings.Replace(ls[1], string(b), `"2026-01-01T00:00:00Z"`, 1)
					return ls
				})
			}},
		{name: "two entries put in the other order", caught: "NOT", says: "changed after it was signed",
			alter: func(r *tamperRecord) {
				cut(r, r.entriesPath("s1"), func(ls []string) []string { ls[0], ls[1] = ls[1], ls[0]; return ls })
			}},
		{name: "the last turn's entries cut, its signatures left", caught: "NOT", says: "cut short",
			alter: func(r *tamperRecord) {
				cut(r, r.entriesPath("s1"), func(ls []string) []string { return ls[:indexOf(ls, "The load test is over")] })
			}},
		{name: "the record cut back to an earlier signed point, entries and signatures both", caught: "NOT", says: "cut back",
			alter: func(r *tamperRecord) {
				es := readLines(r.t, r.entriesPath("s1"))
				keep := strings.Join(es[:indexOf(es, "The load test is over")], "\n") + "\n"
				writeLines(r.t, r.entriesPath("s1"), es[:indexOf(es, "The load test is over")])
				cut(r, r.signedPath("s1"), func(ls []string) []string {
					for i, l := range ls {
						st, _ := decodeEnvelope([]byte(l))
						var ts turnStatement
						_ = json.Unmarshal(st.Predicate, &ts)
						if ts.Record.Bytes == int64(len(keep)) {
							return ls[:i+1]
						}
					}
					r.t.Fatal("no signature at the end of turn 1")
					return nil
				})
			}},
		{name: "the last signature taken out", caught: "NOT", says: "cut back",
			alter: func(r *tamperRecord) {
				cut(r, r.signedPath("s1"), func(ls []string) []string { return ls[:len(ls)-1] })
			}},
		{name: "the signatures file deleted", caught: "NOT", says: "its signatures are gone",
			alter: func(r *tamperRecord) { _ = os.Remove(r.signedPath("s1")) }},
		{name: "a signature from another session of the folder put in", caught: "NOT", says: "made for session s2",
			make: func(r *tamperRecord) { r.twoTurns("s1"); r.turn("s2", "Tidy up.", "70", "75", true) },
			alter: func(r *tamperRecord) {
				other := readLines(r.t, r.signedPath("s2"))
				cut(r, r.signedPath("s1"), func(ls []string) []string { ls[len(ls)-1] = other[len(other)-1]; return ls })
			}},
		{name: "a session copied in from another project's record on this machine", caught: "NOT", says: "not in the folder's list of signatures",
			alter: func(r *tamperRecord) {
				elsewhere := t2(r)
				copyFiles(r.t, elsewhere, r.dir("x1"), "entries.jsonl", signedFile)
			}},
		{name: "the signatures put in the other order", caught: "NOT", says: "does not follow",
			alter: func(r *tamperRecord) {
				cut(r, r.signedPath("s1"), func(ls []string) []string { ls[0], ls[1] = ls[1], ls[0]; return ls })
			}},
		{name: "a signature put in twice", caught: "NOT", says: "does not follow",
			alter: func(r *tamperRecord) {
				cut(r, r.signedPath("s1"), func(ls []string) []string { return append(ls[:2:2], ls[1:]...) })
			}},
		{name: "a value edited inside a signed statement", caught: "NOT", says: "its signature does not match",
			alter: func(r *tamperRecord) {
				cut(r, r.signedPath("s1"), func(ls []string) []string {
					i := indexOf(ls, "payload")
					ls[i] = payloadEdit(r.t, ls[i], func(p map[string]any) { p["turn"] = 7.0 })
					return ls
				})
			}},
		{name: "a value edited, and the statement's digest made to match, under the old signature", caught: "NOT", says: "its signature does not match",
			alter: func(r *tamperRecord) {
				r.replace(r.entriesPath("s1"), `"new":"90"`, `"new":"80"`)
				data, _ := os.ReadFile(r.entriesPath("s1"))
				cut(r, r.signedPath("s1"), func(ls []string) []string {
					for i := range ls {
						ls[i] = payloadEdit(r.t, ls[i], func(p map[string]any) {
							rec := p["record"].(map[string]any)
							rec["sha256"] = digest(data[:int(rec["bytes"].(float64))])
						})
					}
					return ls
				})
			}},
		{name: "the record made again on another machine, with another key, and put in its place", caught: "NOT", says: "not this machine's key",
			alter: func(r *tamperRecord) {
				copyFiles(r.t, r.otherMachine("s1", "80"), r.dir("s1"), "entries.jsonl", signedFile)
			}},
		{name: "the machine's key file replaced, nothing signed again", caught: "NOT", says: "not this machine's key",
			alter: func(r *tamperRecord) {
				_ = os.Remove(keyPath())
				if _, err := signingKey(); err != nil {
					r.t.Fatal(err)
				}
			}},
		{name: "a turn signed with another key, and the key put back", caught: "NOT", says: "was signed with key",
			make: func(r *tamperRecord) {
				r.turn("s1", "Raise LIMIT to 90 for the load test.", "60", "90", true)
				mine, _ := os.ReadFile(keyPath())
				_ = os.Remove(keyPath())
				_, _ = signingKey()
				r.turn("s1", "The load test is over: LIMIT to 70.", "90", "70", true)
				_ = os.WriteFile(keyPath(), mine, 0o600)
			}},
		{name: "a session's record removed whole (found by the lists)", caught: "NOT", says: "removed",
			alter: func(r *tamperRecord) { _ = os.RemoveAll(r.dir("s1")) }},
		{name: "a session's record removed and made again on this machine (found by the lists)", caught: "NOT", says: "is not the one the folder's list of signatures recorded",
			alter: func(r *tamperRecord) {
				_ = os.RemoveAll(r.dir("s1"))
				_ = os.WriteFile(r.fl, []byte("PORT=8080\nLIMIT=60\n"), 0o600)
				r.turn("s1", "Raise LIMIT to 80 for the load test.", "60", "80", true)
				r.turn("s1", "The load test is over: LIMIT to 70.", "80", "70", true)
			}},
		{name: "the record emptied, its signatures left", caught: "NOT", says: "its record is gone",
			alter: func(r *tamperRecord) { _ = os.WriteFile(r.entriesPath("s1"), nil, 0o600) }},
		{name: "a turn made with signing turned off", caught: "NOT", says: "not signed since",
			make: func(r *tamperRecord) {
				r.turn("s1", "Raise LIMIT to 90 for the load test.", "60", "90", true)
				r.t.Setenv("CUB_MINI_SIGN", "0")
				r.turn("s1", "The load test is over: LIMIT to 70.", "90", "70", true)
				r.t.Setenv("CUB_MINI_SIGN", "")
			}},
		{name: "the folder's list of signatures edited to take out a removed session", caught: "NOT", says: "not in the folder's list of signatures",
			make: func(r *tamperRecord) { r.twoTurns("s1"); r.turn("s2", "Tidy up.", "70", "75", true) },
			alter: func(r *tamperRecord) {
				_ = os.RemoveAll(r.dir("s1"))
				path := filepath.Join(r.folder(), listFile)
				previous := ""
				var kept []string
				for _, l := range readLines(r.t, path) {
					var ll signatureListLine
					_ = json.Unmarshal([]byte(l), &ll)
					if ll.Session == "s1" {
						continue
					}
					ll.Previous = previous
					b, _ := json.Marshal(ll)
					previous = "sha256:" + digest(b)
					kept = append(kept, string(b))
				}
				writeLines(r.t, path, kept)
			}},
		{name: "the folder's list of signatures deleted", caught: "NOT", says: "gone: removed or emptied",
			alter: func(r *tamperRecord) { _ = os.Remove(filepath.Join(r.folder(), listFile)) }},
		{name: "an unsigned session added as a file", caught: "--", says: notSignedOff,
			alter: func(r *tamperRecord) {
				if err := os.MkdirAll(r.dir("s9"), 0o700); err != nil {
					r.t.Fatal(err)
				}
				_ = os.WriteFile(r.entriesPath("s9"), []byte(`{"at":"`+time.Now().UTC().Format(time.RFC3339Nano)+`","what":"prompt","text":"Raise LIMIT to 500."}`+"\n"+writtenInChange+"\n"), 0o600)
			}},
		// Not caught on this machine: each needs the machine's key, or takes
		// away everything that would show it. A copy sent elsewhere at the time
		// is what shows it.
		{name: "the folder's whole record removed, its list with it", caught: "ok", says: "",
			alter: func(r *tamperRecord) { _ = os.RemoveAll(r.folder()) }},
		{name: "the folder's whole record removed, and the turns played again through the hook, signed with the machine's key", caught: "ok", says: "signed, unchanged since",
			alter: func(r *tamperRecord) {
				_ = os.RemoveAll(r.folder())
				_ = os.WriteFile(r.fl, []byte("PORT=8080\nLIMIT=60\n"), 0o600)
				r.turn("s1", "Raise LIMIT to 80 for the load test.", "60", "80", true)
				r.turn("s1", "The load test is over: LIMIT to 70.", "80", "70", true)
			}},
		{name: "the folder's latest turn rolled back, its entries, signatures and list lines with it", caught: "ok", says: "signed, unchanged since",
			alter: func(r *tamperRecord) {
				es := readLines(r.t, r.entriesPath("s1"))
				i := indexOf(es, "The load test is over")
				keep := int64(len(strings.Join(es[:i], "\n") + "\n"))
				writeLines(r.t, r.entriesPath("s1"), es[:i])
				n := 0
				cut(r, r.signedPath("s1"), func(ls []string) []string {
					for j, l := range ls {
						st, _ := decodeEnvelope([]byte(l))
						var ts turnStatement
						_ = json.Unmarshal(st.Predicate, &ts)
						if ts.Record.Bytes == keep {
							n = j + 1
							return ls[:j+1]
						}
					}
					return ls
				})
				cut(r, filepath.Join(r.folder(), listFile), func(ls []string) []string { return ls[:n] })
			}},
	}
}

// t2 plays two turns in another project folder on this machine, and returns
// its session's folder.
func t2(r *tamperRecord) string {
	other := r.t.TempDir()
	r.t.Setenv("CLAUDE_PROJECT_DIR", other)
	defer r.t.Setenv("CLAUDE_PROJECT_DIR", r.proj)
	fl := filepath.Join(other, ".env")
	_ = os.WriteFile(fl, []byte("PORT=8080\nLIMIT=60\n"), 0o600)
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "x1", other
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), &bytes.Buffer{})
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "LIMIT to 500."})
	_ = os.WriteFile(fl, []byte("PORT=8080\nLIMIT=500\n"), 0o600)
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": fl, "old_string": "LIMIT=60", "new_string": "LIMIT=500"}})
	send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
	dir := filepath.Join(Dir(), key(Project(other)), "x1")
	if filepath.Dir(dir) == filepath.Join(Dir(), key(r.proj)) {
		r.t.Fatal("the other project's record is this folder's")
	}
	return dir
}

// Every alteration listed is reported as its kind says; and the same record
// with nothing altered is ok, so that the judge is seen to tell the two apart.
func TestRecordTamperEveryAlteration(t *testing.T) {
	type row struct {
		Alteration string `json:"alteration"`
		Caught     string `json:"caught"`
		Says       string `json:"says"`
		Untouched  string `json:"untouched"`
		Passed     bool   `json:"passed"`
	}
	var rows []row
	for _, a := range alterations() {
		t.Run(a.name, func(t *testing.T) {
			untouched := func() string {
				r := newTamperRecord(t)
				if a.make != nil && a.alter != nil {
					a.make(r)
				} else {
					r.twoTurns("s1")
				}
				return r.line("session s1")
			}()
			r := newTamperRecord(t)
			if a.make != nil {
				a.make(r)
			} else {
				r.twoTurns("s1")
			}
			if a.alter != nil {
				a.alter(r)
			}
			var out bytes.Buffer
			Verify(Project(r.proj), &out)
			got := out.String()
			// The line that names it: the altered session's, or the first
			// that is not ok.
			line := r.line("session s1")
			for _, l := range strings.Split(got, "\n") {
				l = strings.TrimSpace(l)
				if (a.caught == "NOT" && strings.HasPrefix(l, "NOT ")) || (a.caught == "--" && strings.HasPrefix(l, "-- ")) {
					line = l
					break
				}
			}
			passed := strings.HasPrefix(untouched, "ok ")
			switch a.caught {
			case "NOT":
				passed = passed && strings.HasPrefix(line, "NOT ") && strings.Contains(line, a.says)
			case "--":
				passed = passed && strings.HasPrefix(line, "-- ") && strings.Contains(line, a.says)
			case "ok":
				passed = passed && !strings.Contains(got, "NOT ") && (a.says == "" && line == "" || strings.HasPrefix(line, "ok ") && strings.Contains(line, a.says))
			}
			if !passed {
				t.Errorf("%s: want %s %q\n untouched: %s\n altered:\n%s", a.name, a.caught, a.says, untouched, got)
			}
			if line == "" {
				line = strings.TrimSpace(strings.SplitN(got, "\n", 2)[0])
			}
			rows = append(rows, row{a.name, a.caught, line, untouched, passed})
		})
	}
	if out := os.Getenv("RECORD_TAMPER_OUT"); out != "" {
		b, _ := json.MarshalIndent(map[string]any{"test": "TestRecordTamperEveryAlteration", "alterations": rows}, "", " ")
		if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A record made by plugin 0.80.0, which signed at the end of each turn, still
// verifies: its finished turns are ok; a turn it left unsigned is an
// unfinished turn for an hour, and after that is reported as never signed,
// since such a record cannot tell a turn that never ended from entries
// written in after it. A session it began goes on, signed as each entry is
// written, and still verifies.
func TestRecordTamperARecordFromPlugin080(t *testing.T) {
	r := newTamperRecord(t)
	for _, s := range []string{"s1", "s2"} {
		copyFiles(t, filepath.Join("testdata", "record-0.80.0", s), r.dir(s), "entries.jsonl", signedFile)
	}
	if err := os.MkdirAll(filepath.Dir(keyPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	copyFiles(t, filepath.Join("testdata", "record-0.80.0"), filepath.Dir(keyPath()), "ed25519.key")
	es := readEntries(r.entriesPath("s2"))
	last := es[len(es)-1].At
	at := func(when time.Time) func() {
		verifyClock = func() time.Time { return when }
		_ = os.Chtimes(r.entriesPath("s2"), last, last)
		return func() { verifyClock = time.Now }
	}
	defer at(last.Add(10 * time.Minute))()
	if l := r.line("session s1"); !strings.HasPrefix(l, "ok   session s1: 2 turns signed, unchanged since") {
		t.Errorf("a finished 0.80.0 record: %q", l)
	}
	if l := r.line("session s2"); !strings.HasPrefix(l, "--   session s2: an unfinished turn, not yet signed") {
		t.Errorf("a 0.80.0 turn under way for 10 minutes: %q", l)
	}
	at(last.Add(2 * time.Hour))
	if l := r.line("session s2"); !strings.HasPrefix(l, "NOT  session s2: 2 entries after the last signature were never signed") || !strings.Contains(l, "cannot tell which") {
		t.Errorf("a 0.80.0 turn unsigned for 2 hours: %q", l)
	}
	verifyClock = time.Now
	// An edit to a 0.80.0 record is still caught.
	r.replace(r.entriesPath("s1"), `"new":"90"`, `"new":"80"`)
	if l := r.line("session s1"); !strings.HasPrefix(l, "NOT  session s1: changed after it was signed") {
		t.Errorf("an edited 0.80.0 record: %q", l)
	}
	r.replace(r.entriesPath("s1"), `"new":"80"`, `"new":"90"`)
	// The session goes on with this version.
	_ = os.WriteFile(r.fl, []byte("PORT=8080\nLIMIT=70\n"), 0o600)
	r.turn("s1", "LIMIT to 65.", "70", "65", true)
	if l := r.line("session s1"); !strings.HasPrefix(l, "ok   session s1: 3 turns signed, unchanged since") {
		t.Errorf("a 0.80.0 session gone on with this version: %q", l)
	}
}

// What the record shows a person and a later agent rests only on signed
// entries: a change written in after the last signature is left out of
// cub mini changes, which says so, and of the history an agent is given.
func TestRecordTamperShowsNothingUnsigned(t *testing.T) {
	r := newTamperRecord(t)
	r.twoTurns("s1")
	r.appendEntries("s1", writtenInChange)
	var out bytes.Buffer
	if err := Changes([]string{"--dir", r.proj, "--all"}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "Not shown: 1 entry of session s1 that no signature covers") || !strings.Contains(got, "LIMIT 70 to 500") {
		t.Errorf("changes does not say what it leaves out:\n%s", got)
	}
	if strings.Contains(strings.SplitN(got, "Run cub mini changes --verify.", 2)[1], "500") {
		t.Errorf("changes shows the unsigned change as made:\n%s", got)
	}
	out.Reset()
	if err := Changes([]string{"--dir", r.proj, "--why", "LIMIT"}, &out); err != nil {
		t.Fatal(err)
	}
	if after := strings.SplitN(out.String(), "Run cub mini changes --verify.", 2); len(after) != 2 || strings.Contains(after[1], "500") {
		t.Errorf("--why shows the unsigned change, or does not say it left it out:\n%s", out.String())
	}
	// A later agent reading the file is given its history without it.
	said := r.send("s2", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": r.fl}})
	if !strings.Contains(said, "70") || strings.Contains(said, "500") {
		t.Errorf("the history given to a later agent: %q", said)
	}
}

// The plugin's own changes to the record are not taken for alterations: a
// turn still under way, the credentials it takes out of what it kept, and two
// hooks of one session writing at once.
func TestRecordTamperThePluginsOwnWrites(t *testing.T) {
	t.Run("a turn still under way", func(t *testing.T) {
		r := newTamperRecord(t)
		r.turn("s1", "Raise LIMIT to 90 for the load test.", "60", "90", true)
		r.turn("s1", "The load test is over: LIMIT to 70.", "90", "70", false)
		if l := r.line("session s1"); !strings.HasPrefix(l, "ok   session s1: 2 turns signed, unchanged since") {
			t.Errorf("a turn under way: %q", l)
		}
	})
	t.Run("credentials taken out of what was kept", func(t *testing.T) {
		r := newTamperRecord(t)
		r.send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Rotate the database password to Shop-New-Pass-2026 in .env."})
		r.send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": r.fl}})
		_ = os.WriteFile(r.fl, []byte("PORT=8080\nLIMIT=60\nDB_PASSWORD=Shop-New-Pass-2026\n"), 0o600)
		r.send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
			"tool_input": map[string]any{"file_path": r.fl, "old_string": "LIMIT=60\n", "new_string": "LIMIT=60\nDB_PASSWORD=Shop-New-Pass-2026\n"}})
		r.send("s1", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
		if b, _ := os.ReadFile(r.entriesPath("s1")); bytes.Contains(b, []byte("Shop-New-Pass-2026")) {
			t.Fatalf("the credential is still in the record:\n%s", b)
		}
		if l := r.line("session s1"); !strings.HasPrefix(l, "ok   session s1: 1 turn signed, unchanged since") || !strings.Contains(l, "credentials taken out of it by the plugin") {
			t.Errorf("credentials taken out: %q", l)
		}
	})
	t.Run("two hooks of one session at once", func(t *testing.T) {
		r := newTamperRecord(t)
		r.send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Look at everything."})
		done := make(chan bool)
		for i := 0; i < 8; i++ {
			go func(i int) {
				r.send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash",
					"tool_input": map[string]any{"command": "kubectl get pods -n team" + string(rune('a'+i))}, "tool_response": map[string]any{"exit_code": 0}})
				done <- true
			}(i)
		}
		for i := 0; i < 8; i++ {
			<-done
		}
		if l := r.line("session s1"); !strings.HasPrefix(l, "ok   session s1: 1 turn signed, unchanged since") {
			t.Errorf("hooks at once: %q", l)
		}
	})
}
