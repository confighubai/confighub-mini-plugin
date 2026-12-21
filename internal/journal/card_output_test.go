package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangesCardOutput(t *testing.T) {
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

	var whyOut bytes.Buffer
	if err := Changes([]string{"--dir", project, "--why", "cache", "--card"}, &whyOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"╭─", "ConfigHub · Why cache changed", "app-config.json", "true in the file now", "false → true", "Saturday's sale", "╰─"} {
		if !strings.Contains(whyOut.String(), want) {
			t.Fatalf("--why --card missing %q:\n%s", want, whyOut.String())
		}
	}

	var sumOut bytes.Buffer
	if err := Changes([]string{"--dir", project, "--summary", "--card"}, &sumOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"╭─", "ConfigHub · Recorded settings", "app-config.json", "false → true", "╰─"} {
		if !strings.Contains(sumOut.String(), want) {
			t.Fatalf("--summary --card missing %q:\n%s", want, sumOut.String())
		}
	}
}
