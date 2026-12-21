package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// TestHarnessParityAcrossClaudeCodexAndAntigravity verifies that
// `cub agent status --json` and `cub repo attach --json` work identically
// across Claude Code, Codex CLI, and Google Antigravity.
func TestHarnessParityAcrossClaudeCodexAndAntigravity(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("STRIPE_MODE=test\nRATE_LIMIT=600\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fly.toml"), []byte("app = \"demo-api\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())

	harnesses := []struct {
		name     string
		envKey   string
		envVal   string
		wantHint string
	}{
		{"claude", "CONFIGHUB_AGENT", "claude-code", "claude"},
		{"codex", "CONFIGHUB_AGENT", "codex-cli", "codex"},
		{"agy", "CONFIGHUB_AGENT", "antigravity", "antigravity"},
	}

	for _, h := range harnesses {
		t.Run(h.name, func(t *testing.T) {
			t.Setenv(h.envKey, h.envVal)
			t.Setenv("CONFIGHUB_SESSION_ID", "sess-"+h.name)

			var statusBuf bytes.Buffer
			if err := journal.AgentStatus([]string{"--dir", dir, "--json"}, &statusBuf); err != nil {
				t.Fatalf("AgentStatus(%s): %v", h.name, err)
			}
			var st map[string]any
			if err := json.Unmarshal(statusBuf.Bytes(), &st); err != nil {
				t.Fatalf("AgentStatus(%s) invalid JSON: %v\n%s", h.name, err, statusBuf.String())
			}
			raw := strings.ToLower(statusBuf.String())
			if !strings.Contains(raw, h.wantHint) {
				t.Errorf("AgentStatus(%s) missing harness hint %q in %s", h.name, h.wantHint, raw)
			}

			var attachBuf bytes.Buffer
			if err := journal.Attach([]string{"--dir", dir, "--json"}, &attachBuf); err != nil {
				t.Fatalf("Attach(%s): %v", h.name, err)
			}
			var rep map[string]any
			if err := json.Unmarshal(attachBuf.Bytes(), &rep); err != nil {
				t.Fatalf("Attach(%s) invalid JSON: %v\n%s", h.name, err, attachBuf.String())
			}
			if !strings.Contains(strings.ToLower(attachBuf.String()), "fly") {
				t.Errorf("Attach(%s) failed to detect fly.toml: %s", h.name, attachBuf.String())
			}
		})
	}
}
