package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSoloConfigOnlyUndo(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("NO_COLOR", "1")
	project := t.TempDir()
	cfg := filepath.Join(project, "app-config.json")
	if err := os.WriteFile(cfg, []byte("{\"cache\": false}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send := func(ev map[string]any) {
		ev["session_id"] = "s1"
		ev["cwd"] = project
		raw, _ := json.Marshal(ev)
		Hook(bytes.NewReader(raw), &bytes.Buffer{})
	}
	send(map[string]any{"hook_event_name": "SessionStart"})
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Enable cache for Saturday's sale."})
	_ = os.WriteFile(cfg, []byte("{\"cache\": true}\n"), 0o600)
	send(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Edit",
		"tool_input": map[string]any{
			"file_path":  cfg,
			"old_string": `"cache": false`,
			"new_string": `"cache": true`,
		},
	})

	var out bytes.Buffer
	if err := Undo([]string{"--dir", project, "cache"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Config-only undo", "app-config.json", "true → false", "code & Git untouched"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("undo card missing %q:\n%s", want, out.String())
		}
	}
	after, _ := os.ReadFile(cfg)
	if !strings.Contains(string(after), `"cache": false`) {
		t.Fatalf("expected file reverted to false, got:\n%s", string(after))
	}
}
