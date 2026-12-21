package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

// shareRepoSetup writes nothing without --yes (verified with planted fault
// share-setup-writes-without-yes), preserves existing .claude/settings.json
// keys and AGENTS.md content (verified with share-setup-clobbers-existing),
// and is idempotent when run twice.
func TestShareRepoSetupOptInPreserveAndIdempotent(t *testing.T) {
	for _, plant := range []string{"", "share-setup-writes-without-yes"} {
		t.Run("dryrun/planted="+plant, func(t *testing.T) {
			dir := t.TempDir()
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			var out bytes.Buffer
			if err := shareRepoSetup(dir, false, &out); err != nil {
				t.Fatalf("shareRepoSetup dry-run: %v", err)
			}
			_, settingsErr := os.Stat(filepath.Join(dir, ".claude", "settings.json"))
			_, agentsErr := os.Stat(filepath.Join(dir, "AGENTS.md"))
			if plant == "" {
				if settingsErr == nil || agentsErr == nil {
					t.Fatalf("dry-run wrote files without --yes")
				}
				if !strings.Contains(out.String(), "Nothing was written") {
					t.Errorf("expected dry-run message, got:\n%s", out.String())
				}
			} else if settingsErr != nil || agentsErr != nil {
				t.Fatalf("with share-setup-writes-without-yes planted, expected files to be written")
			}
		})
	}

	for _, plant := range []string{"", "share-setup-clobbers-existing"} {
		t.Run("preserve/planted="+plant, func(t *testing.T) {
			dir := t.TempDir()
			claudeDir := filepath.Join(dir, ".claude")
			if err := os.MkdirAll(claudeDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{"permissions":{"allow":["Bash(go test:*)"]}}`+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# Project Rules\n\nAlways run go test.\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			var out bytes.Buffer
			if err := shareRepoSetup(dir, true, &out); err != nil {
				t.Fatalf("shareRepoSetup --yes: %v", err)
			}
			rawSettings, err := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(rawSettings, &doc); err != nil {
				t.Fatal(err)
			}
			rawAgents, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
			if err != nil {
				t.Fatal(err)
			}
			if plant == "" {
				if _, ok := doc["permissions"]; !ok {
					t.Errorf("existing permissions key was clobbered:\n%s", rawSettings)
				}
				enabled, _ := doc["enabledPlugins"].(map[string]any)
				if enabled["confighub@confighub-mini-plugin"] != true {
					t.Errorf("missing confighub plugin offer:\n%s", rawSettings)
				}
				if !strings.Contains(string(rawAgents), "Always run go test.") || !strings.Contains(string(rawAgents), shareBlockBegin) {
					t.Errorf("AGENTS.md missing original or ConfigHub block:\n%s", rawAgents)
				}
				// Re-running is idempotent.
				if err := shareRepoSetup(dir, true, &out); err != nil {
					t.Fatal(err)
				}
				rawAgents2, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
				if strings.Count(string(rawAgents2), shareBlockBegin) != 1 {
					t.Errorf("expected exactly 1 ConfigHub block after second run, got:\n%s", rawAgents2)
				}
			} else {
				if _, ok := doc["permissions"]; ok || strings.Contains(string(rawAgents), "Always run go test.") {
					t.Errorf("with share-setup-clobbers-existing planted, expected existing content to be clobbered")
				}
			}
		})
	}
}
