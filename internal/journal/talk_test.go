package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A change made after the person talked it through keeps the talk with its
// request, where the reason was given; a request that changed something
// already is not carried into the next.
func TestTheRequestOfAChangeTakesInTheTalkBeforeIt(t *testing.T) {
	at := time.Now()
	es := []Entry{
		{At: at, What: "prompt", Text: "Black Friday is next week and we expect 4x traffic. How many gunicorn workers should we run?"},
		{At: at, What: "said", Text: "On 4 vCPUs, 8 is sensible."},
		{At: at, What: "prompt", Text: "Go with 8 workers."},
		{At: at, What: "change", File: ".env", Values: []Value{{Path: "GUNICORN_WORKERS", Old: "2", New: "8"}}},
		{At: at, What: "prompt", Text: "Set LOG_LEVEL to debug."},
		{At: at, What: "change", File: ".env", Values: []Value{{Path: "LOG_LEVEL", Old: "info", New: "debug"}}},
	}
	ts := turns(es)
	if len(ts) != 2 {
		t.Fatalf("want 2 turns, got %d", len(ts))
	}
	if a := ts[0].asked; !strings.Contains(a, "Black Friday") || !strings.HasSuffix(a, "Then: Go with 8 workers.") {
		t.Errorf("the change lost the talk before it: %q", a)
	}
	if a := ts[1].asked; a != "Set LOG_LEVEL to debug." {
		t.Errorf("an earlier request was carried past a change: %q", a)
	}
}

// The next agent to look at the value is given the talk, and so the reason.
func TestTheNextAgentIsGivenTheTalkBeforeAChange(t *testing.T) {
	proj := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	env := filepath.Join(proj, ".env")
	send := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	if err := os.WriteFile(env, []byte("GUNICORN_WORKERS=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Black Friday is next week and we expect 4x traffic. How many gunicorn workers should we run?"})
	send("first", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "On 4 vCPUs, 8 is sensible."})
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Go with 8 workers."})
	if err := os.WriteFile(env, []byte("GUNICORN_WORKERS=8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": env, "old_string": "GUNICORN_WORKERS=2", "new_string": "GUNICORN_WORKERS=8"}})
	send("second", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The VPS is swapping; slim things down."})
	given := send("second", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env}})
	for _, want := range []string{"2 → 8", "Black Friday", "Go with 8 workers."} {
		if !strings.Contains(given, want) {
			t.Errorf("the next agent was not given %q:\n%s", want, given)
		}
	}
}

// A request quoted in a line keeps as many whole sentences as fit, since the
// reason is often in the second; a long first sentence is cut at the count.
func TestFirstSentencesThatFit(t *testing.T) {
	req := "Build a small Node booking page for the studio. The room fits 20 mats, so put MAX_BOOKINGS_PER_DAY=20 in .env. Also add a README that explains how to run it locally and what each setting means."
	if got, want := firstSentence(req, 120), "Build a small Node booking page for the studio. The room fits 20 mats, so put MAX_BOOKINGS_PER_DAY=20 in .env."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := firstSentence(req, 40); got != "Build a small Node booking page for the …" && !strings.HasSuffix(got, "…") {
		t.Errorf("a first sentence longer than the count is cut at the count: %q", got)
	}
	if got := firstSentence("Short.", 100); got != "Short." {
		t.Errorf("a request that fits is whole: %q", got)
	}
}
