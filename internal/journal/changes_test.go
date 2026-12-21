package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What the agent said is shown by its start, so a long answer does not bury
// what changed.
func TestFirstWordsOfWhatTheAgentSaid(t *testing.T) {
	long := "I changed `precision` from `bf16` to `fp32`.\n\nCheck these against the paper:\n- learning_rate\n- batch_size"
	if got := firstWords(long); got != "I changed `precision` from `bf16` to `fp32`. …" {
		t.Errorf("got %q", got)
	}
	if got := firstWords("Done."); got != "Done." {
		t.Errorf("got %q", got)
	}
	if got := []rune(firstWords(strings.Repeat("a", 500))); len(got) != 302 {
		t.Errorf("a long first paragraph is %d characters", len(got))
	}
}

// The summary tells a folder's story: every value agents changed, across
// sessions, each change with the request behind it, the latest first.
func TestSummaryOfEveryChangeInTheFolder(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "0")
	env := filepath.Join(project, ".env.local")
	turn := func(id, prompt, from, to string) {
		send := func(ev map[string]any) {
			ev["session_id"], ev["cwd"] = id, project
			b, _ := json.Marshal(ev)
			Hook(bytes.NewReader(b), io.Discard)
		}
		send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": prompt})
		_ = os.WriteFile(env, []byte("RATE_LIMIT_PER_MIN="+to+"\nLOG_LEVEL=info\n"), 0o600)
		send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env},
			"tool_response": map[string]any{"type": "update", "originalFile": "RATE_LIMIT_PER_MIN=" + from + "\nLOG_LEVEL=info\n"}})
		send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done. Model use: 4 calls; 131,920 tokens."})
	}
	turn("one", "We launch on Product Hunt on Tuesday; raise the rate limit.", "60", "5000")
	turn("two", "Someone is hammering the API; tighten the rate limit.", "5000", "100")
	var out bytes.Buffer
	if err := Changes([]string{"--dir", project, "--summary"}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"1 value in 2 sessions", ".env.local", "RATE_LIMIT_PER_MIN  60 → 5000 → 100\n", "→ 100  asked: \"Someone is hammering", "→ 5000  asked: \"We launch on Product Hunt", "/confighub:why RATE_LIMIT_PER_MIN"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
	if strings.Index(got, "hammering") > strings.Index(got, "Product Hunt") {
		t.Errorf("not latest first:\n%s", got)
	}
	if strings.Contains(got, "tokens") || strings.Contains(got, "Done.") || strings.Contains(got, "outside") {
		t.Errorf("the summary carries what the agent said or what the turn cost:\n%s", got)
	}
}
