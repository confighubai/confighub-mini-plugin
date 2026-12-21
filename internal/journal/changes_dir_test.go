package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCubMiniChangesDirOverridesJournalDir(t *testing.T) {
	cubCfg := t.TempDir()
	customDir := filepath.Join(t.TempDir(), "custom-journal")
	project := t.TempDir()

	t.Setenv("CUB_CONFIG", cubCfg)
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	t.Setenv("CUB_MINI_TIPS", "0")

	// Without CUB_MINI_CHANGES_DIR (or with only whitespace), Dir falls back to CUB_CONFIG/agent-changes.
	t.Setenv("CUB_MINI_CHANGES_DIR", "   ")
	if got, want := Dir(), filepath.Join(cubCfg, "agent-changes"); got != want {
		t.Fatalf("Dir() fallback = %q, want %q", got, want)
	}

	// With CUB_MINI_CHANGES_DIR set, Dir points directly there and writes/reads redirect cleanly.
	t.Setenv("CUB_MINI_CHANGES_DIR", customDir)
	if got := Dir(); got != customDir {
		t.Fatalf("Dir() with CUB_MINI_CHANGES_DIR = %q, want %q", got, customDir)
	}

	envFile := filepath.Join(project, ".env")
	if err := os.WriteFile(envFile, []byte("CACHE_SECONDS=30\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	send := func(ev map[string]any) {
		t.Helper()
		ev["session_id"] = "s-custom-dir"
		ev["cwd"] = project
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
	}

	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Raise CACHE_SECONDS to 120 for launch"})
	send(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": envFile}})
	if err := os.WriteFile(envFile, []byte("CACHE_SECONDS=120\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": envFile}})

	// Verify entries were written inside customDir and NOT under CUB_CONFIG/agent-changes.
	entriesPath := filepath.Join(customDir, key(project), "s-custom-dir", "entries.jsonl")
	if _, err := os.Stat(entriesPath); err != nil {
		t.Fatalf("expected entries written to %s: %v", entriesPath, err)
	}
	if _, err := os.Stat(filepath.Join(cubCfg, "agent-changes")); !os.IsNotExist(err) {
		t.Fatalf("unexpected write under CUB_CONFIG/agent-changes: err=%v", err)
	}

	// Verify reads (RecordHistory and Changes --why) read from customDir.
	history := RecordHistory(project)
	if len(history) == 0 {
		t.Fatalf("RecordHistory returned empty from CUB_MINI_CHANGES_DIR")
	}
	var out bytes.Buffer
	if err := Changes([]string{"--dir", project, "--why", "CACHE_SECONDS"}, &out); err != nil {
		t.Fatalf("Changes --why failed: %v", err)
	}
	if !strings.Contains(out.String(), "CACHE_SECONDS") || !strings.Contains(out.String(), "120") || !strings.Contains(out.String(), "launch") {
		t.Fatalf("Changes output missing recorded edit from CUB_MINI_CHANGES_DIR:\n%s", out.String())
	}
}
