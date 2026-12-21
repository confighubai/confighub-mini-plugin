package journal

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A folder with an earlier Claude Code session that raised a value in .env,
// and a send that runs the plugin's hook for one event there.
func switchesFolder(t *testing.T) (project, cfg string, send func(map[string]any) string) {
	project, cfg = t.TempDir(), t.TempDir()
	claude := t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv(RecordEnv, "")
	t.Setenv(EarlierSessionsEnv, "")
	env := filepath.Join(project, ".env")
	if err := os.WriteFile(env, []byte("RATE_LIMIT_PER_MIN=600\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-48 * time.Hour).UTC()
	line := func(v map[string]any) string {
		v["timestamp"] = at.Format(time.RFC3339Nano)
		at = at.Add(time.Second)
		b, _ := json.Marshal(v)
		return string(b) + "\n"
	}
	transcript := line(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "We launch on Product Hunt on Tuesday: raise the rate limit."}}) +
		line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "tool_use", "id": "t1", "name": "Edit",
			"input": map[string]any{"file_path": env, "old_string": "RATE_LIMIT_PER_MIN=60", "new_string": "RATE_LIMIT_PER_MIN=600"}}}}}) +
		line(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "t1", "content": "ok"}}},
			"toolUseResult": map[string]any{"filePath": env, "originalFile": "RATE_LIMIT_PER_MIN=60\n", "type": "update"}})
	dir := claudeTranscripts(project)
	_ = os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "earlier.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	send = func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = "now", project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	return project, cfg, send
}

func withPlanted(fault string, f func()) {
	planted = fault
	defer func() { planted = "" }()
	f()
}

// CUB_MINI_EARLIER_SESSIONS=0: the plugin does not read Claude Code's
// transcripts of the folder's earlier sessions, at the first session or when
// the person asks for the record, and still records the sessions after.
func TestEarlierSessionsAreNotReadWhenTurnedOff(t *testing.T) {
	check := func() []string {
		project, _, send := switchesFolder(t)
		t.Setenv(EarlierSessionsEnv, "0")
		var wrong []string
		if start := send(map[string]any{"hook_event_name": "SessionStart"}); strings.Contains(start, "Product Hunt") {
			wrong = append(wrong, "the first session was told of an earlier session")
		}
		var rec bytes.Buffer
		if err := Changes([]string{"--dir", project}, &rec); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rec.String(), "Product Hunt") {
			wrong = append(wrong, "the record holds an earlier session")
		}
		send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Lower the rate limit to 300 for the weekend."})
		env := filepath.Join(project, ".env")
		_ = os.WriteFile(env, []byte("RATE_LIMIT_PER_MIN=300\n"), 0o600)
		send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
			"tool_input":    map[string]any{"file_path": env, "old_string": "600", "new_string": "300"},
			"tool_response": map[string]any{"filePath": env, "originalFile": "RATE_LIMIT_PER_MIN=600\n"}})
		rec.Reset()
		_ = Changes([]string{"--dir", project}, &rec)
		if !strings.Contains(rec.String(), "for the weekend") {
			wrong = append(wrong, "this session's change was not recorded:\n"+rec.String())
		}
		return wrong
	}
	if wrong := check(); len(wrong) > 0 {
		t.Errorf("with %s=0: %s", EarlierSessionsEnv, strings.Join(wrong, "; "))
	}
	withPlanted("earlier-sessions-switch-ignored", func() {
		if wrong := check(); len(wrong) == 0 {
			t.Errorf("planted fault: the check passed with the switch ignored")
		}
	})
}

// CUB_MINI_RECORD=0: every hook returns at once, saying nothing to the agent
// and writing nothing on this computer.
func TestNothingIsRecordedWhenTheRecordIsTurnedOff(t *testing.T) {
	check := func() []string {
		project, cfg, send := switchesFolder(t)
		t.Setenv(RecordEnv, "0")
		var said strings.Builder
		env := filepath.Join(project, ".env")
		for _, ev := range []map[string]any{
			{"hook_event_name": "SessionStart"},
			{"hook_event_name": "UserPromptSubmit", "prompt": "Lower the rate limit to 300."},
			{"hook_event_name": "PreToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": env}},
			{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env},
				"tool_response": map[string]any{"type": "text", "file": map[string]any{"filePath": env, "content": "RATE_LIMIT_PER_MIN=600\n"}}},
			{"hook_event_name": "Stop", "last_assistant_message": "Done."},
		} {
			said.WriteString(send(ev))
		}
		var wrong []string
		if said.Len() > 0 {
			wrong = append(wrong, "the hooks said: "+said.String())
		}
		_ = filepath.WalkDir(cfg, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				wrong = append(wrong, "wrote "+p)
			}
			return nil
		})
		return wrong
	}
	if wrong := check(); len(wrong) > 0 {
		t.Errorf("with %s=0: %s", RecordEnv, strings.Join(wrong, "; "))
	}
	withPlanted("record-switch-ignored", func() {
		if wrong := check(); len(wrong) == 0 {
			t.Errorf("planted fault: the check passed with the switch ignored")
		}
	})
}
