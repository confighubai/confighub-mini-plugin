package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersonalFieldLockBlocksPreToolUseAndUnlocks(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("NO_COLOR", "1")
	project := t.TempDir()
	cfg := filepath.Join(project, "app-config.json")
	if err := os.WriteFile(cfg, []byte("{\"STRIPE_MODE\": \"test\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Lock STRIPE_MODE.
	var lockOut bytes.Buffer
	if err := FieldLocks([]string{"--dir", project, "--reason", "Keep test mode locally", "STRIPE_MODE"}, &lockOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lockOut.String(), "STRIPE_MODE") || !strings.Contains(lockOut.String(), "Keep test mode locally") {
		t.Fatalf("unexpected lock output:\n%s", lockOut.String())
	}

	// PreToolUse Edit attempting to overwrite STRIPE_MODE must be denied.
	ev, _ := json.Marshal(map[string]any{
		"session_id":      "s1",
		"cwd":             project,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"tool_input": map[string]any{
			"file_path":  cfg,
			"old_string": `"STRIPE_MODE": "test"`,
			"new_string": `"STRIPE_MODE": "live"`,
		},
	})
	var hookOut bytes.Buffer
	Hook(bytes.NewReader(ev), &hookOut)
	if !strings.Contains(hookOut.String(), `"permissionDecision":"deny"`) || !strings.Contains(hookOut.String(), "Keep test mode locally") {
		t.Fatalf("expected PreToolUse deny for locked field, got:\n%s", hookOut.String())
	}

	// Unlock STRIPE_MODE and verify Edit is no longer denied.
	var unlockOut bytes.Buffer
	if err := FieldLocks([]string{"--dir", project, "--unlock", "STRIPE_MODE"}, &unlockOut); err != nil {
		t.Fatal(err)
	}
	hookOut.Reset()
	Hook(bytes.NewReader(ev), &hookOut)
	if strings.Contains(hookOut.String(), `"permissionDecision":"deny"`) {
		t.Fatalf("unlocked field was still denied:\n%s", hookOut.String())
	}
}

func TestLooksLikeConfigFilenameAllowsK8sAnnotations(t *testing.T) {
	project := t.TempDir()
	for _, allowed := range []string{
		"DB_MAX_CONNS",
		"db.max_conns",
		".env:DB_URL",
		"argocd.argoproj.io/sync-options",
		"kustomize.toolkit.fluxcd.io/ssa",
		"app.kubernetes.io/part-of",
	} {
		if looksLikeConfigFilename(allowed, project) {
			t.Errorf("looksLikeConfigFilename(%q) = true, want false", allowed)
		}
	}
	for _, blocked := range []string{
		".env",
		".env.local",
		"deploy-config.yaml",
		"config/app.yaml",
		"./wrangler.jsonc",
		"apps/checkout/base/deployment.yaml",
	} {
		if !looksLikeConfigFilename(blocked, project) {
			t.Errorf("looksLikeConfigFilename(%q) = false, want true", blocked)
		}
	}
}
