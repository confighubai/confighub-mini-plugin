package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLocalSpaceMakesEnvAndTomlDurableAcrossFolders verifies that when
// CONFIGHUB_SPACE is set in Zero Hub mode, local config files (.env and
// pyproject.toml) gain durable decision history and pre-write field locks
// scoped to that Space—visible from a brand-new folder/sandbox attached to
// the same Space, while staying completely isolated from other Spaces.
func TestLocalSpaceMakesEnvAndTomlDurableAcrossFolders(t *testing.T) {
	changesDir := t.TempDir()
	t.Setenv("CUB_MINI_CHANGES_DIR", changesDir)
	t.Setenv("CUB_MINI_TIPS", "0")

	sandboxA := t.TempDir()
	sandboxB := t.TempDir()
	unrelatedC := t.TempDir()

	// Seed local .env and pyproject.toml in both sandboxes.
	envA := filepath.Join(sandboxA, ".env")
	tomlA := filepath.Join(sandboxA, "pyproject.toml")
	if err := os.WriteFile(envA, []byte("CHECKOUT_TIMEOUT=30\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tomlA, []byte("[tool.worker]\nmax_retries = 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	envB := filepath.Join(sandboxB, ".env")
	tomlB := filepath.Join(sandboxB, "pyproject.toml")
	if err := os.WriteFile(envB, []byte("CHECKOUT_TIMEOUT=30\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tomlB, []byte("[tool.worker]\nmax_retries = 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Inside Space "shop-staging" in sandboxA: lock a .env key and a TOML key,
	//    and record a .env change reason via hooks.
	t.Setenv("CONFIGHUB_SPACE", "shop-staging")
	t.Chdir(sandboxA)

	var out bytes.Buffer
	if err := FieldLocks([]string{"CHECKOUT_TIMEOUT", "--reason", "Friday launch payment gateway latency"}, &out); err != nil {
		t.Fatalf("lock .env key: %v", err)
	}
	out.Reset()
	if err := FieldLocks([]string{"tool.worker.max_retries", "--reason", "Prevent retry storm on queue"}, &out); err != nil {
		t.Fatalf("lock toml key: %v", err)
	}

	// Verify StatusCard surfaces Space + .env + pyproject.toml.
	out.Reset()
	if err := StatusCard([]string{"--dir", sandboxA}, &out); err != nil {
		t.Fatalf("StatusCard: %v", err)
	}
	cardText := out.String()
	for _, want := range []string{"Space shop-staging", ".env", "pyproject.toml", "CHECKOUT_TIMEOUT", "tool.worker.max_retries"} {
		if !strings.Contains(cardText, want) {
			t.Errorf("StatusCard missing %q:\n%s", want, cardText)
		}
	}

	// 2. Brand-new sandboxB attached to the SAME Space "shop-staging":
	//    both the .env lock and the pyproject.toml lock MUST enforce pre-write holds.
	t.Chdir(sandboxB)
	locksInB := ListLocks(sandboxB)
	if len(locksInB) != 2 {
		t.Fatalf("expected 2 Space locks visible in sandboxB, got %d: %+v", len(locksInB), locksInB)
	}

	runPreWrite := func(cwd, filePath, oldStr, newStr string) string {
		t.Helper()
		ev, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"session_id":      "fresh-sandbox-b",
			"cwd":             cwd,
			"tool_name":       "Edit",
			"tool_input": map[string]any{
				"file_path":  filePath,
				"old_string": oldStr,
				"new_string": newStr,
			},
		})
		var resp bytes.Buffer
		Hook(bytes.NewReader(ev), &resp)
		return resp.String()
	}

	denyEnv := runPreWrite(sandboxB, envB, "CHECKOUT_TIMEOUT=30", "CHECKOUT_TIMEOUT=5")
	if !strings.Contains(denyEnv, `"deny"`) || !strings.Contains(denyEnv, "Friday launch payment gateway latency") {
		t.Fatalf("expected .env pre-write hold in sandboxB, got:\n%s", denyEnv)
	}

	denyToml := runPreWrite(sandboxB, tomlB, "max_retries = 5", "max_retries = 50")
	if !strings.Contains(denyToml, `"deny"`) || !strings.Contains(denyToml, "Prevent retry storm on queue") {
		t.Fatalf("expected pyproject.toml pre-write hold in sandboxB, got:\n%s", denyToml)
	}

	// 3. Unrelated sandboxC in a DIFFERENT Space must NOT see shop-staging locks.
	t.Setenv("CONFIGHUB_SPACE", "other-app")
	t.Chdir(unrelatedC)
	if got := ListLocks(unrelatedC); len(got) != 0 {
		t.Fatalf("expected 0 locks in unrelated Space other-app, got %+v", got)
	}

	// 4. Unlocking inside shop-staging removes the lock cleanly without resurrecting.
	t.Setenv("CONFIGHUB_SPACE", "shop-staging")
	t.Chdir(sandboxB)
	out.Reset()
	if err := FieldLocks([]string{"--unlock", "CHECKOUT_TIMEOUT"}, &out); err != nil {
		t.Fatalf("unlock CHECKOUT_TIMEOUT: %v", err)
	}
	remaining := ListLocks(sandboxA)
	if len(remaining) != 1 || remaining[0].Key != "tool.worker.max_retries" {
		t.Fatalf("expected only tool.worker.max_retries after unlock, got %+v", remaining)
	}
}

// TestSpaceFlagWorksConsistentlyAcrossCLI proves --space works directly as a
// CLI flag on agent lock, agent card, and agent changes/why without requiring
// the user to export CONFIGHUB_SPACE manually, and restores env cleanly.
func TestSpaceFlagWorksConsistentlyAcrossCLI(t *testing.T) {
	changesDir := t.TempDir()
	t.Setenv("CUB_MINI_CHANGES_DIR", changesDir)
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("CONFIGHUB_SPACE", "")

	folderA := t.TempDir()
	folderB := t.TempDir()
	if err := os.WriteFile(filepath.Join(folderA, ".env"), []byte("API_TIMEOUT=45\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folderB, "config.toml"), []byte("timeout = 45\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := FieldLocks([]string{"--dir", folderA, "--space", "checkout-staging", "API_TIMEOUT", "--reason", "Payment webhook SLA"}, &out); err != nil {
		t.Fatalf("FieldLocks --space failed: %v", err)
	}
	if got := os.Getenv("CONFIGHUB_SPACE"); got != "" {
		t.Fatalf("CONFIGHUB_SPACE leaked after FieldLocks: %q", got)
	}

	// Inspect from completely separate folderB via --space checkout-staging.
	out.Reset()
	if err := StatusCard([]string{"--dir", folderB, "--space", "checkout-staging"}, &out); err != nil {
		t.Fatalf("StatusCard --space failed: %v", err)
	}
	cardOut := out.String()
	for _, want := range []string{"Space checkout-staging", "config.toml", "API_TIMEOUT", "Payment webhook SLA"} {
		if !strings.Contains(cardOut, want) {
			t.Errorf("StatusCard --space missing %q:\n%s", want, cardOut)
		}
	}

	out.Reset()
	if err := Changes([]string{"--dir", folderB, "--space", "checkout-staging", "--why", "API_TIMEOUT"}, &out); err != nil {
		t.Fatalf("Changes --space --why failed: %v", err)
	}

	// Invalid --space fails cleanly.
	if err := StatusCard([]string{"--dir", folderB, "--space", "bad space/name"}, &out); err == nil {
		t.Fatalf("expected error for invalid --space")
	}
}
