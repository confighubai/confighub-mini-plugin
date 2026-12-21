package journal

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pluginassets "github.com/confighubai/confighub-mini-plugin/plugins/confighub"
)

func TestCodexSetupInstallsTheSharedWorkflowAndReferences(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	var out bytes.Buffer
	if err := CodexSetup(nil, &out); err != nil {
		t.Fatal(err)
	}
	skill, err := os.ReadFile(filepath.Join(workflowPath(home), "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := pluginassets.App.ReadFile("skills/" + workflowName + "/SKILL.md")
	program := filepath.Join(home, "confighub", "bin", "confighub")
	want = bytes.ReplaceAll(want, []byte(`"$CONFIGHUB_PLUGIN_PROGRAM"`), []byte(shellQuote(program)))
	want = bytes.ReplaceAll(want, []byte(`${CODEX_HOME:-$HOME/.codex}/confighub/bin/confighub`), []byte(program))
	if !bytes.Contains(skill, []byte(shellQuote(program)+" mini keep-preview --set")) {
		t.Fatal("Codex cannot run the kept-preview instruction in a shell without the Claude plugin variable")
	}
	if !bytes.Equal(skill, want) {
		t.Fatal("Codex and Claude have different workflow instructions")
	}
	ref, err := os.ReadFile(filepath.Join(workflowPath(home), "references", "app-operations.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ref), `"${PLUGIN_ROOT:-$CLAUDE_PLUGIN_ROOT}/bin/confighub"`) || !strings.Contains(string(ref), filepath.Join(home, "confighub", "bin", "confighub")) {
		t.Fatal("Codex reference requires a Claude-only plugin root")
	}
	if err := CodexSetup(nil, &out); err != nil {
		t.Fatal("repeat setup:", err)
	}
	if err := CodexSetup([]string{"--remove"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(workflowPath(home)); !os.IsNotExist(err) {
		t.Fatal("workflow survived removal")
	}
}

func TestCodexSetupPreservesPersonalAndEditedSkills(t *testing.T) {
	for _, edited := range []bool{false, true} {
		t.Run(map[bool]string{false: "personal", true: "edited-installed"}[edited], func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("CODEX_HOME", home)
			var out bytes.Buffer
			if edited {
				if err := CodexSetup(nil, &out); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(workflowPath(home), 0o755); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(workflowPath(home), "SKILL.md")
			if err := os.WriteFile(file, []byte("my instructions"), 0o644); err != nil {
				t.Fatal(err)
			}
			hooks := filepath.Join(home, "hooks.json")
			before, _ := os.ReadFile(hooks)
			for _, args := range [][]string{nil, {"--dry-run"}} {
				if err := CodexSetup(args, &out); err == nil {
					t.Fatalf("overwrote personal skill with %v", args)
				}
			}
			after, _ := os.ReadFile(hooks)
			if !bytes.Equal(before, after) {
				t.Fatal("changed hooks before discovering skill conflict")
			}
			if err := CodexSetup([]string{"--remove"}, &out); err != nil {
				t.Fatalf("custom skill prevented hook removal: %v", err)
			}
			after, _ = os.ReadFile(hooks)
			if strings.Contains(string(after), "confighub") {
				t.Fatal("ConfigHub hooks survived removal")
			}
			if b, _ := os.ReadFile(file); string(b) != "my instructions" {
				t.Fatal("lost personal instructions")
			}
		})
	}
}
