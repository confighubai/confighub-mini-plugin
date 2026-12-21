package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateEditedConfigNoConfigFileIsNoOp(t *testing.T) {
	proj := t.TempDir()
	broken := filepath.Join(proj, "app.json")
	if err := os.WriteFile(broken, []byte("{not valid json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := validateEditedConfig(proj, broken); got != "" {
		t.Fatalf("expected no-op without validator config, got %q", got)
	}
}

func TestValidateEditedConfigSyntaxFailureSurfacesToAgent(t *testing.T) {
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, ".confighub-bundle.yaml"), []byte("validate_cmd: \"exit 0\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("invalid json", func(t *testing.T) {
		p := filepath.Join(proj, "config.json")
		if err := os.WriteFile(p, []byte(`{"port": 8080,}`), 0o600); err != nil {
			t.Fatal(err)
		}
		got := validateEditedConfig(proj, p)
		if !strings.Contains(got, "ConfigHub config validation FAILED for config.json") {
			t.Fatalf("unexpected JSON syntax failure note: %q", got)
		}
		if len(got) > maxValidateNoteLen {
			t.Fatalf("note length %d exceeds %d: %q", len(got), maxValidateNoteLen, got)
		}
	})

	t.Run("invalid yaml", func(t *testing.T) {
		p := filepath.Join(proj, "oncall-router.yaml")
		if err := os.WriteFile(p, []byte("routes:\n  - name: [unclosed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := validateEditedConfig(proj, p)
		if !strings.Contains(got, "ConfigHub config validation FAILED for oncall-router.yaml") {
			t.Fatalf("unexpected YAML syntax failure note: %q", got)
		}
		if !strings.Contains(got, "YAML syntax") {
			t.Fatalf("expected YAML syntax label in note: %q", got)
		}
		if len(got) > maxValidateNoteLen {
			t.Fatalf("note length %d exceeds %d: %q", len(got), maxValidateNoteLen, got)
		}
	})

	t.Run("valid multi-doc yaml passes", func(t *testing.T) {
		p := filepath.Join(proj, "multi.yaml")
		if err := os.WriteFile(p, []byte("a: 1\n---\nb: 2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := validateEditedConfig(proj, p); got != "" {
			t.Fatalf("expected valid multi-doc yaml to pass, got %q", got)
		}
	})
}

func TestValidateEditedConfigRunsValidateCmdPassAndFail(t *testing.T) {
	proj := t.TempDir()
	cfgDir := filepath.Join(proj, ".confighub")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(proj, "check.sh")
	scriptBody := `#!/bin/sh
if [ -z "$CONFIG_FILE" ] || [ -z "$CONFIG_REL" ] || [ -z "$CONFIG_DIR" ]; then
  echo "missing CONFIG env vars" >&2
  exit 2
fi
if grep -q "bad_port" "$CONFIG_FILE"; then
  echo "invalid port: must be between 1 and 65535 (file=$CONFIG_REL)" >&2
  exit 1
fi
exit 0
`
	if err := os.WriteFile(script, []byte(scriptBody), 0o700); err != nil {
		t.Fatal(err)
	}
	validateYAML := "validate_cmd: './check.sh'\npaths:\n  - oncall-router.yaml\n"
	if err := os.WriteFile(filepath.Join(cfgDir, "validate.yaml"), []byte(validateYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(proj, "oncall-router.yaml")
	if err := os.WriteFile(target, []byte("port: 8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := validateEditedConfig(proj, target); got != "" {
		t.Fatalf("expected passing validator to return empty string, got %q", got)
	}

	if err := os.WriteFile(target, []byte("port: bad_port\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := validateEditedConfig(proj, target)
	for _, want := range []string{
		"ConfigHub config validation FAILED for oncall-router.yaml (--validate-config):",
		"invalid port: must be between 1 and 65535 (file=oncall-router.yaml)",
		"Fix this config error before proposing or deploying.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected note to contain %q, got %q", want, got)
		}
	}
	if len(got) > maxValidateNoteLen {
		t.Fatalf("note length %d exceeds %d", len(got), maxValidateNoteLen)
	}
}

func TestValidateEditedConfigRespectsTimeout(t *testing.T) {
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, ".confighub-bundle.yaml"), []byte("validate_cmd: 'sleep 5'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(proj, "app.yaml")
	if err := os.WriteFile(target, []byte("replicas: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	got := validateEditedConfig(proj, target)
	elapsed := time.Since(start)

	if elapsed < 1800*time.Millisecond || elapsed > 3800*time.Millisecond {
		t.Fatalf("expected timeout around 2s, took %s", elapsed)
	}
	if !strings.Contains(got, "ConfigHub config validation FAILED for app.yaml") || !strings.Contains(got, "timed out") {
		t.Fatalf("expected timeout failure note, got %q", got)
	}
}

func TestValidateEditedConfigMatchesPathsOnly(t *testing.T) {
	proj := t.TempDir()
	bundleYAML := `validate_cmd: 'echo "validator ran" >&2; exit 1'
paths:
  - app.yaml
  - dashboards/
  - "*.json"
`
	if err := os.WriteFile(filepath.Join(proj, ".confighub-bundle.yaml"), []byte(bundleYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	write := func(rel, content string) string {
		p := filepath.Join(proj, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Non-matching files must be ignored completely.
	mainGo := write("main.go", "package main\n")
	otherYAML := write("other.yaml", "a: [broken\n")
	if got := validateEditedConfig(proj, mainGo); got != "" {
		t.Fatalf("expected main.go to be ignored, got %q", got)
	}
	if got := validateEditedConfig(proj, otherYAML); got != "" {
		t.Fatalf("expected other.yaml to be ignored, got %q", got)
	}

	// Exact path, directory prefix, and glob patterns must match.
	appYAML := write("app.yaml", "ok: true\n")
	dashYAML := write("dashboards/latency.yaml", "ok: true\n")
	nestedJSON := write("config/settings.json", `{"ok": true}`)
	for _, p := range []string{appYAML, dashYAML, nestedJSON} {
		if got := validateEditedConfig(proj, p); !strings.Contains(got, "validator ran") {
			t.Errorf("expected %s to trigger validator, got %q", p, got)
		}
	}
}

func TestValidateEditedConfigHookPostToolUseIntegration(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")

	// Emit a very long stderr message on failure to verify <= 600 char bound.
	bundleYAML := "validate_cmd: 'if grep -q broken \"$CONFIG_FILE\"; then printf \"err: %0.sX\" $(seq 1 900) >&2; exit 1; fi'\n"
	if err := os.WriteFile(filepath.Join(proj, ".confighub-bundle.yaml"), []byte(bundleYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	app := filepath.Join(proj, "oncall-router.yaml")
	if err := os.WriteFile(app, []byte("greeting: hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = "val-session", proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// Green edit: silent (no validation error in output).
	greenOut := send(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Edit",
		"tool_input":      map[string]any{"file_path": app, "old_string": "hi", "new_string": "hello"},
	})
	if strings.Contains(greenOut, "validation FAILED") {
		t.Fatalf("expected silent green validation, got %q", greenOut)
	}

	// Failing edit: error fed back in hookSpecificOutput.additionalContext and bounded <= 600 chars.
	if err := os.WriteFile(app, []byte("greeting: broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	failOut := send(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Edit",
		"tool_input":      map[string]any{"file_path": app, "old_string": "hello", "new_string": "broken"},
	})
	var resp struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(failOut), &resp); err != nil {
		t.Fatalf("failed to decode hook output %q: %v", failOut, err)
	}
	ctxText := resp.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctxText, "ConfigHub config validation FAILED for oncall-router.yaml (--validate-config):") {
		t.Fatalf("missing validation failure in additionalContext: %q", ctxText)
	}
	if len(ctxText) > maxValidateNoteLen {
		t.Fatalf("additionalContext length %d exceeds %d: %q", len(ctxText), maxValidateNoteLen, ctxText)
	}
}
