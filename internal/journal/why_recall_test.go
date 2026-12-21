package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWhySettingRecallWithoutReadingFile(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	project := t.TempDir()
	cfg := filepath.Join(project, "app-config.json")
	if err := os.WriteFile(cfg, []byte("{\"cache\": false}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	send := func(sessionID string, ev map[string]any) string {
		ev["session_id"] = sessionID
		ev["cwd"] = project
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		Hook(bytes.NewReader(raw), &out)
		return out.String()
	}

	// Session 1 records an edit to a non-.env JSON config file.
	send("s1", map[string]any{
		"hook_event_name": "SessionStart",
	})
	send("s1", map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Set cache to true in app-config.json for Saturday's sale.",
	})
	if err := os.WriteFile(cfg, []byte("{\"cache\": true}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send("s1", map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Edit",
		"tool_input": map[string]any{
			"file_path":  cfg,
			"old_string": `"cache": false`,
			"new_string": `"cache": true`,
		},
	})

	// Session 2 asks "Why is the cache on?" without calling Read on the file.
	got := send("s2", map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Why is the cache on?",
	})
	for _, want := range []string{"app-config.json", "cache", "false → true", "Saturday's sale"} {
		if !strings.Contains(got, want) {
			t.Fatalf("UserPromptSubmit recall missing %q in:\n%s", want, got)
		}
	}

	// Ordinary coding prompt does not trigger recall noise.
	ordinary := send("s2", map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Add a health check route to server.js",
	})
	if strings.Contains(ordinary, "Saturday's sale") {
		t.Fatalf("ordinary prompt unexpectedly injected recall:\n%s", ordinary)
	}
}
