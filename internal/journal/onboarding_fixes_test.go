package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentSetupAutoDetectsAndRemovesCleanly(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	codexDir := filepath.Join(home, ".codex")
	agyPlugins := filepath.Join(home, ".gemini", "config", "plugins")
	_ = os.MkdirAll(claudeDir, 0o755)
	_ = os.MkdirAll(codexDir, 0o755)
	_ = os.MkdirAll(agyPlugins, 0o755)

	// Pre-populate an unrelated Claude Code hook to ensure setup & remove preserve it.
	existingSettings := map[string]any{
		"theme": "dark",
		"hooks": map[string]any{
			"SessionStart": []any{
				map[string]any{
					"hooks": []any{map[string]any{"type": "command", "command": "echo keep-me"}},
				},
			},
		},
	}
	raw, _ := json.MarshalIndent(existingSettings, "", "  ")
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Setenv("CODEX_HOME", codexDir)
	t.Setenv("AGY_PLUGINS_DIR", agyPlugins)
	t.Setenv("CUB_MINI_CHANGES_DIR", filepath.Join(home, "changes"))

	var out bytes.Buffer
	if err := AgentSetup(nil, &out); err != nil {
		t.Fatalf("AgentSetup failed: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{"Claude Code: wired hooks", "Codex CLI: wired hooks", "Google Antigravity: wired hooks", "Local Hook Self-Test", "blocked silent revert"} {
		if !strings.Contains(got, want) {
			t.Errorf("AgentSetup output missing %q:\n%s", want, got)
		}
	}

	wired := WiredClients()
	if len(wired) != 3 {
		t.Fatalf("WiredClients() = %v, want 3 clients", wired)
	}

	// Verify existing user Claude hook and theme were preserved.
	afterSettings, _ := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
	if !strings.Contains(string(afterSettings), "echo keep-me") || !strings.Contains(string(afterSettings), `"theme": "dark"`) {
		t.Fatalf("AgentSetup clobbered existing Claude settings:\n%s", afterSettings)
	}

	// Remove cleanly across all 3 assistants while preserving unrelated hooks.
	out.Reset()
	if err := AgentSetup([]string{"--remove"}, &out); err != nil {
		t.Fatalf("AgentSetup --remove failed: %v\n%s", err, out.String())
	}
	if wiredAfter := WiredClients(); len(wiredAfter) != 0 {
		t.Fatalf("expected 0 wired clients after --remove, got %v", wiredAfter)
	}
	afterRemove, _ := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
	if !strings.Contains(string(afterRemove), "echo keep-me") || !strings.Contains(string(afterRemove), `"theme": "dark"`) {
		t.Fatalf("AgentSetup --remove clobbered unrelated Claude settings:\n%s", afterRemove)
	}
	if strings.Contains(string(afterRemove), "mini hook") {
		t.Fatalf("AgentSetup --remove left ConfigHub hook behind:\n%s", afterRemove)
	}
}

func TestAgentTestSelfContainedProof(t *testing.T) {
	home := t.TempDir()
	changesDir := filepath.Join(home, "changes")
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("AGY_PLUGINS_DIR", filepath.Join(home, ".gemini", "config", "plugins"))
	t.Setenv("CUB_MINI_CHANGES_DIR", changesDir)

	var out bytes.Buffer
	if err := AgentTest([]string{"--json"}, &out); err != nil {
		t.Fatalf("AgentTest --json failed: %v\n%s", err, out.String())
	}
	var res AgentTestResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if !res.OK || !res.FileUntouched || !res.Offline || res.RepoFilesTouched != 0 {
		t.Fatalf("unexpected AgentTestResult: %+v", res)
	}
	// Self-test must never pollute the user's real changesDir.
	if _, err := os.Stat(changesDir); !os.IsNotExist(err) {
		t.Fatalf("AgentTest polluted user changesDir %s", changesDir)
	}
}

func TestFirstChatConfirmationOnceOnly(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	changesDir := filepath.Join(home, "changes")
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_CHANGES_DIR", changesDir)
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")

	sendStart := func(sessionID string) string {
		b, _ := json.Marshal(map[string]any{
			"session_id":      sessionID,
			"cwd":             proj,
			"hook_event_name": "SessionStart",
		})
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// First fresh session gets the 1-line confirmation.
	first := sendStart("s-first")
	if !strings.Contains(first, "ConfigHub: local hooks active") {
		t.Fatalf("expected first-chat confirmation on first SessionStart, got: %q", first)
	}

	// Second session stays completely silent.
	second := sendStart("s-second")
	if strings.TrimSpace(second) != "" {
		t.Fatalf("expected silence on second SessionStart, got: %q", second)
	}

	// Respects CUB_MINI_TIPS=0 even on a fresh install.
	t.Setenv("CUB_MINI_CHANGES_DIR", filepath.Join(home, "changes-quiet"))
	t.Setenv("CUB_MINI_TIPS", "0")
	if quiet := sendStart("s-quiet"); strings.TrimSpace(quiet) != "" {
		t.Fatalf("expected silence when CUB_MINI_TIPS=0, got: %q", quiet)
	}
}
