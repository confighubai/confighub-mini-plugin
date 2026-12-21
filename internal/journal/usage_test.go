package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// transcriptLine is one line of a Claude Code transcript: an assistant
// message's part, with the call's usage, as Claude Code writes it.
func transcriptLine(id, model string, at time.Time, sidechain bool, in, cacheWrite, cacheRead, out int64) string {
	b, _ := json.Marshal(map[string]any{
		"type": "assistant", "isSidechain": sidechain, "timestamp": at.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"id": id, "model": model, "role": "assistant",
			"content": []any{map[string]any{"type": "text", "text": "a part of the answer"}},
			"usage":   map[string]any{"input_tokens": in, "cache_creation_input_tokens": cacheWrite, "cache_read_input_tokens": cacheRead, "output_tokens": out}},
	})
	return string(b) + "\n"
}

// Priya's nightly agent: each turn's model calls are kept in the record, read
// from the session's transcript; each call is counted once though Claude Code
// writes a line for each part of it; calls before the request and the
// stand-in model's are not counted; a subagent's are counted apart from the
// main agent's; and a Stop hook keeping the agent going does not count the
// same calls twice.
func TestTokenUseKeptWithEachTurn(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("CUB_MINI_USAGE", "")
	t.Setenv("CUB_MINI_ASK_REASONS", "")
	t.Setenv("CUB_MINI_TIPS", "0")
	if err := os.WriteFile(filepath.Join(project, "trainer.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: trainer}\ndata:\n  workers: \"4\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(t.TempDir(), "night.jsonl")
	appendLines := func(lines ...string) {
		f, err := os.OpenFile(transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for _, l := range lines {
			if _, err := f.WriteString(l); err != nil {
				t.Fatal(err)
			}
		}
	}
	send := func(m map[string]any) {
		m["session_id"], m["cwd"], m["transcript_path"] = "night", project, transcript
		b, _ := json.Marshal(m)
		Hook(bytes.NewReader(b), &bytes.Buffer{})
	}
	const model = "claude-opus-5-5"
	appendLines(transcriptLine("before", model, time.Now().Add(-time.Hour), false, 100, 0, 0, 10))
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The training queue is backing up: raise the batch workers from 4 to 6"})
	time.Sleep(5 * time.Millisecond)
	now := time.Now()
	appendLines(
		transcriptLine("m1", model, now, false, 3, 2000, 50000, 100),
		transcriptLine("m1", model, now, false, 3, 2000, 50000, 100), // the same call's next part
		transcriptLine("sub", model, now, true, 7, 0, 9000, 40),      // a subagent's
		transcriptLine("syn", "<synthetic>", now, false, 0, 0, 0, 0),
	)
	if err := os.WriteFile(filepath.Join(project, "trainer.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: trainer}\ndata:\n  workers: \"6\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": filepath.Join(project, "trainer.yaml"), "old_string": "workers: \"4\"", "new_string": "workers: \"6\""}})
	appendLines(transcriptLine("m2", model, time.Now(), false, 2, 0, 52000, 30))
	send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Set workers to 6."})
	// Another Stop hook keeps the agent going: one more call, counted once.
	time.Sleep(5 * time.Millisecond)
	appendLines(transcriptLine("m3", model, time.Now(), false, 1, 0, 52100, 20))
	send(map[string]any{"hook_event_name": "Stop", "stop_hook_active": true, "last_assistant_message": "Done."})

	s := session{dir: filepath.Join(Dir(), key(project), "night"), project: project}
	got := sessionUsage(s.entries())
	want := Usage{Models: []string{model}, Calls: 3, Input: 6, CacheWrite: 2000, CacheRead: 154100, Output: 150}
	if got.Sub == nil || fmt.Sprint(*got.Sub) != fmt.Sprint(Usage{Models: []string{model}, Calls: 1, Input: 7, CacheRead: 9000, Output: 40}) {
		t.Errorf("the subagent's model use is %+v", got.Sub)
	}
	got.Sub = nil
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the session's model use is %+v, not %+v", got, want)
	}

	var out bytes.Buffer
	if err := Changes([]string{"--dir", project}, &out); err != nil {
		t.Fatal(err)
	}
	if line := "Model use: claude-opus-5-5, 3 calls; 156,106 tokens in (154,100 from the cache), 150 out; its subagents, claude-opus-5-5, 1 call; 9,007 tokens in (9,000 from the cache), 40 out."; !strings.Contains(out.String(), line) {
		t.Errorf("changes does not say %q:\n%s", line, out.String())
	}
	out.Reset()
	if err := Changes([]string{"--dir", project, "--usage"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"session night", "first asked: The training queue is backing up", "In all, 1 session: claude-opus-5-5, 3 calls"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("--usage does not say %q:\n%s", want, out.String())
		}
	}
	records := otelRecords("night", project, s.entries(), 0)
	b, _ := json.Marshal(records)
	if !bytes.Contains(b, []byte("confighub.model_use")) || !bytes.Contains(b, []byte(`"tokens.cache_read"`)) {
		t.Errorf("no confighub.model_use event: %s", b)
	}
	// Nothing from the transcript but the counts is kept.
	entries, _ := os.ReadFile(filepath.Join(s.dir, "entries.jsonl"))
	if bytes.Contains(entries, []byte("a part of the answer")) {
		t.Error("text from the transcript was kept")
	}
}

// With CUB_MINI_USAGE=0, nothing is read or kept.
func TestTokenUseOff(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("CUB_MINI_USAGE", "0")
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	send := func(m map[string]any) {
		m["session_id"], m["cwd"], m["transcript_path"] = "s", project, transcript
		b, _ := json.Marshal(m)
		Hook(bytes.NewReader(b), &bytes.Buffer{})
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "hello"})
	time.Sleep(5 * time.Millisecond)
	if err := os.WriteFile(transcript, []byte(transcriptLine("m1", "claude-opus-5-5", time.Now(), false, 1, 0, 0, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Hi."})
	s := session{dir: filepath.Join(Dir(), key(project), "s"), project: project}
	if s.has("usage") {
		t.Error("model use was kept with CUB_MINI_USAGE=0")
	}
}
