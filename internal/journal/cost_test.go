package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// costWorld is a folder an agent works in, with a transcript the test writes
// the way Claude Code writes one.
type costWorld struct {
	t          *testing.T
	project    string
	transcript string
}

func newCostWorld(t *testing.T) costWorld {
	t.Helper()
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("CUB_MINI_USAGE", "")
	t.Setenv("CUB_MINI_ASK_REASONS", "0")
	t.Setenv("CUB_MINI_TIPS", "0")
	dir := t.TempDir()
	return costWorld{t: t, project: project, transcript: filepath.Join(dir, "night.jsonl")}
}

func (w costWorld) append(path string, lines ...string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		w.t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		if _, err := f.WriteString(l); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w costWorld) send(session string, m map[string]any) {
	m["session_id"], m["cwd"], m["transcript_path"] = session, w.project, w.transcript
	b, _ := json.Marshal(m)
	Hook(bytes.NewReader(b), io.Discard)
}

func (w costWorld) edit(session, file, from, to string) {
	w.t.Helper()
	path := filepath.Join(w.project, file)
	if err := os.WriteFile(path, []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: trainer}\ndata:\n  workers: \""+to+"\"\n"), 0o644); err != nil {
		w.t.Fatal(err)
	}
	w.send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": path, "old_string": "workers: \"" + from + "\"", "new_string": "workers: \"" + to + "\""}})
}

func (w costWorld) file(name, workers string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.project, name), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: trainer}\ndata:\n  workers: \""+workers+"\"\n"), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// subagentLine is a line of a subagent's own transcript.
func subagentLine(id string, at time.Time, in, out int64) string {
	return transcriptLine(id, "claude-sonnet-5-5", at, true, in, 0, 0, out)
}

// Priya's nightly agent changes two values in two files in one turn, and
// starts a subagent to check them. The turn's cost goes with each change into
// the record of what was changed, as one cost: the same turn, with exactly
// the transcript's figures, the subagent's apart; and a turn that changed
// nothing gives no step at all.
func TestTheTurnsCostGoesWithItsChanges(t *testing.T) {
	w := newCostWorld(t)
	w.file("trainer.yaml", "4")
	w.file("scorer.yaml", "2")
	const model = "claude-opus-5-5"
	w.send("night", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The queue is backing up: more workers for the trainer and the scorer"})
	time.Sleep(5 * time.Millisecond)
	now := time.Now()
	w.append(w.transcript,
		transcriptLine("m1", model, now, false, 3, 2000, 50000, 100),
		transcriptLine("m1", model, now, false, 3, 2000, 50000, 100),
		transcriptLine("m2", model, now, false, 2, 0, 52000, 30))
	// A subagent the turn started, in a transcript of its own.
	sub := filepath.Join(strings.TrimSuffix(w.transcript, ".jsonl"), "subagents", "agent-a1.jsonl")
	w.append(sub, subagentLine("s1", now, 900, 40), subagentLine("s2", now, 1100, 60))
	w.edit("night", "trainer.yaml", "4", "6")
	w.edit("night", "scorer.yaml", "2", "3")
	w.send("night", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Six trainer workers and three scorer workers."})
	time.Sleep(5 * time.Millisecond)
	// A second turn that changes nothing.
	w.send("night", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "How long is the queue now?"})
	time.Sleep(5 * time.Millisecond)
	w.append(w.transcript, transcriptLine("m3", model, time.Now(), false, 5, 0, 60000, 200))
	w.send("night", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Twelve jobs."})

	files := RecordHistory(Project(w.project))
	if len(files) != 2 {
		t.Fatalf("want two files' histories, got %d", len(files))
	}
	keys := map[string]bool{}
	for _, f := range files {
		if len(f.Steps) != 1 {
			t.Fatalf("%s: want one step, got %d", f.File, len(f.Steps))
		}
		c := f.Steps[0].Cost
		if c == nil {
			t.Fatalf("%s: the step carries no cost", f.File)
		}
		keys[c.Key] = true
		want := "claude-opus-5-5, 2 calls; 104,005 tokens in (102,000 from the cache), 130 out; its subagents, claude-sonnet-5-5, 2 calls; 2,000 tokens in, 100 out"
		if c.Line() != want {
			t.Errorf("%s: the cost is\n  %s\nnot\n  %s", f.File, c.Line(), want)
		}
		if c.TokensIn() != 106005 || c.TokensOut() != 230 || c.AllCalls() != 4 {
			t.Errorf("%s: totals %d in, %d out, %d calls", f.File, c.TokensIn(), c.TokensOut(), c.AllCalls())
		}
		cl := c.Claims()
		if cl[ClaimTokensIn] != "104005" || cl[ClaimCacheRead] != "102000" || cl[ClaimCacheWrite] != "2000" || cl[ClaimTokensOut] != "130" ||
			cl[ClaimCalls] != "2" || cl[ClaimSubCalls] != "2" || cl[ClaimSubIn] != "2000" || cl[ClaimSubOut] != "100" || cl[ClaimModels] != model {
			t.Errorf("%s: claims %v", f.File, cl)
		}
		back, why := CostFromClaims(cl)
		if why != "" || back.Line() != c.Line() || back.Key != c.Key {
			t.Errorf("%s: read back from the claims as %q (%s)", f.File, back.Line(), why)
		}
	}
	if len(keys) != 1 {
		t.Errorf("one turn changed two files, and has %d costs: %v", len(keys), keys)
	}
	// What a hub can be given is figures and names: nothing of the request
	// or the answer.
	for _, f := range files {
		b, _ := json.Marshal(f.Steps[0].Cost.Claims())
		for _, said := range []string{"queue", "workers", "a part of the answer"} {
			if bytes.Contains(b, []byte(said)) {
				t.Errorf("the claims carry %q: %s", said, b)
			}
		}
	}
}

// With CUB_MINI_USAGE=0, no step carries a cost, and no turn is sent.
func TestNoCostCarriedWhenUsageIsOff(t *testing.T) {
	w := newCostWorld(t)
	w.file("trainer.yaml", "4")
	w.send("s", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "six workers"})
	time.Sleep(5 * time.Millisecond)
	w.append(w.transcript, transcriptLine("m1", "claude-opus-5-5", time.Now(), false, 1, 0, 0, 1))
	w.edit("s", "trainer.yaml", "4", "6")
	w.send("s", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
	t.Setenv("CUB_MINI_USAGE", "0")
	for _, f := range RecordHistory(Project(w.project)) {
		for _, st := range f.Steps {
			if st.Cost != nil {
				t.Errorf("a cost is carried with CUB_MINI_USAGE=0: %+v", st.Cost)
			}
		}
	}
	if files, _ := ToKeep(Project(w.project), "s"); len(files) == 0 || len(files[0].Costs) != 0 {
		t.Errorf("keeping carries a cost with CUB_MINI_USAGE=0: %+v", files)
	}
	if _, _, ok := SentCost(Project(w.project), "s"); ok {
		t.Error("a turn's cost would be sent with CUB_MINI_USAGE=0")
	}
}

// The turn whose cost is sent with the agent's own key is one in which its own
// cub commands changed a hub; a turn whose cub commands only read, or were
// refused, sends nothing.
func TestOnlyATurnThatChangedAHubSendsItsCost(t *testing.T) {
	w := newCostWorld(t)
	var started []string
	was := sendCostLater
	sendCostLater = func(project, session string) error { started = append(started, session); return nil }
	t.Cleanup(func() { sendCostLater = was })
	turn := func(session, command string, failed bool) {
		w.send(session, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "debug logging in staging"})
		time.Sleep(5 * time.Millisecond)
		w.append(w.transcript, transcriptLine(session+"-m", "claude-opus-5-5", time.Now(), false, 10, 0, 1000, 50))
		resp := map[string]any{"stdout": "ok", "stderr": "", "interrupted": false}
		ev := map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": command}, "tool_response": resp}
		if failed {
			ev["hook_event_name"] = "PostToolUseFailure"
			ev["error"] = "Error: permission denied"
		}
		w.send(session, ev)
		w.send(session, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
	}
	turn("reads", "cub unit list --space orders-staging", false)
	turn("writes", "cub mini set orders LOG_LEVEL=debug --variant staging --change-desc 'debug the checkout'", false)
	turn("refused", "cub mini set orders LOG_LEVEL=debug --variant live --change-desc 'debug the checkout'", true)
	if fmt.Sprint(started) != "[writes]" {
		t.Errorf("the cost was sent for %v; want only the turn whose cub command changed the hub", started)
	}
	c, _, ok := SentCost(Project(w.project), "writes")
	if !ok || c.Calls != 1 || c.TokensIn() != 1010 || c.Output != 50 {
		t.Errorf("the turn sent: %+v %v", c, ok)
	}
}

// Hostile transcripts. Each is handled, or refused for its stated reason, and
// what reaches the record, and so a hub, is only what is true of the turn.
func TestHostileTranscripts(t *testing.T) {
	const model = "claude-opus-5-5"
	at := func(d time.Duration) time.Time { return time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC).Add(d) }
	start := at(0)
	write := func(t *testing.T, lines ...string) string {
		path := filepath.Join(t.TempDir(), "t.jsonl")
		if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	raw := func(m map[string]any) string { b, _ := json.Marshal(m); return string(b) + "\n" }
	cases := []struct {
		name, why string
		lines     []string
		want      string // usageLine of what is counted
		refused   int
	}{
		{name: "no usage fields", why: "a line with no usage is not a call, so nothing is counted and nothing is sent",
			lines: []string{raw(map[string]any{"type": "assistant", "timestamp": at(time.Second).Format(time.RFC3339Nano), "message": map[string]any{"id": "m1", "model": model, "content": "hi"}})},
			want:  ""},
		{name: "absurdly large counts", why: "no call reads more than ten million tokens, so the line is refused and said to be",
			lines: []string{transcriptLine("m1", model, at(time.Second), false, 5_000_000_000, 0, 0, 10), transcriptLine("m2", model, at(2*time.Second), false, 10, 0, 0, 10)},
			want:  "claude-opus-5-5, 1 call; 10 tokens in, 10 out; 1 transcript line not counted, as no call uses what it says", refused: 1},
		{name: "negative counts", why: "a count below zero is not true of any call, so the line is refused",
			lines: []string{transcriptLine("m1", model, at(time.Second), false, -400, 0, 0, 10), transcriptLine("m2", model, at(2*time.Second), false, 10, 0, 0, -1), transcriptLine("m3", model, at(3*time.Second), false, 7, 0, 0, 3)},
			want:  "claude-opus-5-5, 1 call; 7 tokens in, 3 out; 2 transcript lines not counted, as no call uses what they say", refused: 2},
		{name: "a turn split by compaction", why: "the calls before and after the compaction are the turn's; a call written again after it is the same call, counted once",
			lines: []string{
				transcriptLine("m1", model, at(time.Second), false, 100, 0, 0, 10),
				raw(map[string]any{"type": "system", "subtype": "compact_boundary", "timestamp": at(2 * time.Second).Format(time.RFC3339Nano)}),
				raw(map[string]any{"type": "user", "isCompactSummary": true, "timestamp": at(3 * time.Second).Format(time.RFC3339Nano), "message": map[string]any{"content": "summary"}}),
				transcriptLine("m1", model, at(time.Second), false, 100, 0, 0, 10),
				transcriptLine("m2", model, at(4*time.Second), false, 0, 0, 80, 20)},
			want: "claude-opus-5-5, 2 calls; 180 tokens in (80 from the cache), 30 out"},
		{name: "a credential where the model's name goes", why: "the call is counted, and the name is not kept: only names shaped as a model's are",
			lines: []string{transcriptLine("m1", "sk-" + "ant-api03-abcdefghijklmnopqrstuvwxyz0123456789", at(time.Second), false, 10, 0, 0, 5), transcriptLine("m2", "ghp_abcdefghijklmnopqrstuvwxyz0123456789", at(2*time.Second), false, 10, 0, 0, 5)},
			want:  "a model not named, 2 calls; 20 tokens in, 10 out"},
		{name: "a transcript that is not Claude Code's", why: "Codex writes its use in another form, which is not read: nothing is counted, and nothing is sent",
			lines: []string{
				raw(map[string]any{"timestamp": at(time.Second).Format(time.RFC3339Nano), "type": "session_meta", "payload": map[string]any{"id": "x", "originator": "codex_cli_rs"}}),
				raw(map[string]any{"timestamp": at(2 * time.Second).Format(time.RFC3339Nano), "type": "event_msg", "payload": map[string]any{"type": "token_count", "info": map[string]any{"total_token_usage": map[string]any{"input_tokens": 5000, "output_tokens": 300}, "last_token_usage": map[string]any{"input_tokens": 5000}}}}),
				raw(map[string]any{"timestamp": at(3 * time.Second).Format(time.RFC3339Nano), "type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "usage": map[string]any{"input_tokens": 5000}}})},
			want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := transcriptUsage(write(t, c.lines...), start)
			if got := usageLine(u); got != c.want || u.Refused != c.refused {
				t.Errorf("%s:\n got  %q (%d refused)\n want %q (%d refused)", c.why, got, u.Refused, c.want, c.refused)
			}
			if b, _ := json.Marshal(u); bytes.Contains(b, []byte("sk-ant")) || bytes.Contains(b, []byte("ghp_")) {
				t.Errorf("a credential is kept: %s", b)
			}
		})
	}
}

// Two sessions with one ID, one after the other in the same record: each
// turn is its own cost, named by when its request was made, and neither is
// counted in the other.
func TestTwoSessionsWithOneIDKeepTheirOwnTurns(t *testing.T) {
	w := newCostWorld(t)
	w.file("trainer.yaml", "4")
	turn := func(prompt, from, to string, in int64) {
		w.send("same", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": prompt})
		time.Sleep(5 * time.Millisecond)
		w.append(w.transcript, transcriptLine(fmt.Sprint("m", in), "claude-opus-5-5", time.Now(), false, in, 0, 0, 1))
		w.edit("same", "trainer.yaml", from, to)
		w.send("same", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
		time.Sleep(5 * time.Millisecond)
	}
	turn("six workers", "4", "6", 100)
	turn("eight workers", "6", "8", 300)
	steps := RecordHistory(Project(w.project))[0].Steps
	if len(steps) != 2 || steps[0].Cost == nil || steps[1].Cost == nil {
		t.Fatalf("want two steps with costs: %+v", steps)
	}
	if steps[0].Cost.Key == steps[1].Cost.Key {
		t.Errorf("two turns share a key: %s", steps[0].Cost.Key)
	}
	if steps[0].Cost.TokensIn() != 100 || steps[1].Cost.TokensIn() != 300 {
		t.Errorf("each turn's own calls: %d and %d tokens in", steps[0].Cost.TokensIn(), steps[1].Cost.TokensIn())
	}
}

// A hub's claims can be written by anyone with the right to; figures that
// cannot be true of a turn are refused when they are read back, with why.
func TestCostClaimsThatCannotBeTrueAreRefused(t *testing.T) {
	good := TurnCost{Key: "night@2026-11-11T09:00:00Z", Session: "night", Usage: Usage{Models: []string{"claude-opus-5-5"}, Calls: 2, Input: 10, CacheRead: 90, Output: 5}}.Claims()
	if _, why := CostFromClaims(good); why != "" {
		t.Fatalf("a true cost is refused: %s", why)
	}
	for name, change := range map[string][2]string{
		"negative":          {ClaimTokensOut, "-5"},
		"absurd":            {ClaimTokensIn, "99999999999999999"},
		"not a number":      {ClaimCalls, "two"},
		"cache over all":    {ClaimCacheRead, "1000"},
		"no turn":           {ClaimTurn, ""},
		"a turn not a time": {ClaimTurn, "night@yesterday"},
	} {
		cl := map[string]string{}
		for k, v := range good {
			cl[k] = v
		}
		cl[change[0]] = change[1]
		if _, why := CostFromClaims(cl); why == "" {
			t.Errorf("%s: %s=%s is not refused", name, change[0], change[1])
		}
	}
}

// cub mini changes --usage gives the same as JSON, and with a file of the
// person's own prices, about what the tokens cost; a model the file does not
// price is said to be not priced.
func TestUsageAsJSONAndPriced(t *testing.T) {
	w := newCostWorld(t)
	w.send("s", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "hello"})
	time.Sleep(5 * time.Millisecond)
	w.append(w.transcript, transcriptLine("m1", "claude-opus-5-5", time.Now(), false, 1000, 0, 0, 100))
	w.send("s", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Hi."})
	w.send("s", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "again"})
	time.Sleep(5 * time.Millisecond)
	w.append(w.transcript, transcriptLine("m2", "some-other-model", time.Now(), false, 10, 0, 0, 1))
	w.send("s", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Hi."})
	prices := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(prices, []byte(`{"claude-opus-5-5": {"in": 5, "out": 25}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Changes([]string{"--dir", w.project, "--usage", "--prices", prices}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"about $0.01, 1 count not priced", "about what the tokens cost at the prices in " + prices} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := Changes([]string{"--dir", w.project, "--usage", "--json", "--prices", prices}, &out); err != nil {
		t.Fatal(err)
	}
	var r struct {
		Total   Usage   `json:"total"`
		Dollars float64 `json:"aboutDollars"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if r.Total.Calls != 2 || r.Total.Input != 1010 || r.Total.Output != 101 || fmt.Sprintf("%.4f", r.Dollars) != "0.0075" {
		t.Errorf("as JSON: %+v, $%f", r.Total, r.Dollars)
	}
	if err := Changes([]string{"--dir", w.project, "--json"}, &out); err == nil {
		t.Error("--json without --usage was taken")
	}
}
