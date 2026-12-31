package hub

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCodexAgentSeparatesStateAndKeepsTheOwnersSettings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "a project with ' quotes")
	owner, own, app := filepath.Join(root, "owner"), filepath.Join(root, "agent"), filepath.Join(root, "app")
	source := filepath.Join(root, "person-codex")
	t.Setenv("CODEX_HOME", source)
	t.Setenv("CUB_TOKEN", "owner-token-fixture")
	t.Setenv("CUB_SERVER", "https://owner.example.invalid")
	for _, d := range []string{owner, own, app, source} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// These are fixtures, not real logins. A legacy global sandbox setting must
	// stay untouched and must never be copied into the agent's configuration.
	original := "sandbox_mode = \"danger-full-access\"\n"
	_ = os.WriteFile(filepath.Join(source, "config.toml"), []byte(original), 0o600)
	_ = os.WriteFile(filepath.Join(source, "auth.json"), []byte("fixture"), 0o600)
	launcher, err := codexAgent(own, owner, "bot", app, filepath.Join(root, "package"))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	_ = os.MkdirAll(bin, 0o700)
	// A fake CLI checks the generated shell's quoting and environment without
	// using a login or starting an agent. Native enforcement is tested below.
	_ = os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n[ -z \"${CUB_TOKEN+x}\" ] && [ -z \"${CUB_SERVER+x}\" ] && [ \"$CUB_CONTEXT\" = bot ] && [ -f \"$CODEX_HOME/auth.json\" ] && [ \"$1\" = --no-daemon ] && [ \"$2\" = --strict-config ] && [ \"$3\" = exec ] && [ \"$4\" = 'one request' ]\n"), 0o700)
	cmd := exec.Command(launcher, "exec", "one request")
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launcher: %v %s", err, out)
	}
	if got := string(readIfExists(filepath.Join(source, "config.toml"))); got != original {
		t.Fatal("the person's settings changed")
	}
	if got, err := os.Readlink(filepath.Join(own, "codex", "auth.json")); err != nil || got != realPath(filepath.Join(source, "auth.json")) {
		t.Fatalf("existing Codex login link: %q %v", got, err)
	}
	profile := string(readIfExists(filepath.Join(own, "codex", "config.toml")))
	if strings.Contains(profile, "sandbox_mode") || strings.Contains(profile, "fixture") {
		t.Fatal("legacy settings or login contents copied into the profile")
	}
}

func TestCodexAgentNativeBoundary(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("Codex native sandbox check requires macOS or Linux")
	}
	codex, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("Codex CLI is not installed")
	}
	// Isolate CODEX_HOME outside system /tmp (Codex 0.180+ on Linux/WSL2
	// rejects temporary CODEX_HOME paths under /tmp inside its Bubblewrap sandbox).
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(home, ".confighub-codex-boundary-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	owner, own, app := filepath.Join(root, "owner"), filepath.Join(root, "agent"), filepath.Join(root, "app")
	pkg := filepath.Join(owner, "mini", "old-package")
	for _, d := range []string{owner, own, app, pkg, filepath.Join(own, "agent-changes"), filepath.Join(app, ".cub-mini")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(owner, "owner-key"), filepath.Join(own, "agent-key"), filepath.Join(pkg, "tool"), filepath.Join(own, "agent-changes", "record"), filepath.Join(app, ".cub-mini", "record")} {
		if err := os.WriteFile(p, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state := filepath.Join(root, "person-codex")
	_ = os.MkdirAll(state, 0o700)
	t.Setenv("CODEX_HOME", state)
	if err := os.WriteFile(filepath.Join(state, "auth.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := codexAgent(own, owner, "bot", app, pkg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(state, "auth.json"), filepath.Join(own, "codex", "auth.json")); err != nil {
		t.Fatal(err)
	}
	// A newer package appears after the profile was generated. Reopening the
	// executable cache must not reopen the owner's keys beside that cache.
	next := filepath.Join(owner, "mini", "next-package")
	_ = os.MkdirAll(next, 0o700)
	_ = os.WriteFile(filepath.Join(next, "tool"), []byte("fixture"), 0o600)
	// A control: ordinary workspace-write does not deny reads of the owner.
	control := exec.Command(codex, "sandbox", "-P", ":workspace", "-C", app, "--", "/bin/sh", "-c", `cat "$1/owner-key" >/dev/null`, "probe", owner)
	if out, err := control.CombinedOutput(); err != nil {
		low := strings.ToLower(string(out))
		if strings.Contains(low, "bwrap") || strings.Contains(low, "execvp") || strings.Contains(low, "unshare") || strings.Contains(low, "namespace") || strings.Contains(low, "operation not permitted") || strings.Contains(low, "codex_home") {
			t.Skipf("Codex native sandbox unavailable in this host/WSL2 environment: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		t.Fatalf("ungated control did not read the fixture: %v %s", err, out)
	}
	probe := `set -eu
"$5" --version >/dev/null
if cat "$1/owner-key" >/dev/null 2>&1; then echo 'owner key readable'; exit 1; fi
if cat "$2/codex/auth.json" >/dev/null 2>&1; then echo 'Codex login readable'; exit 1; fi
cat "$2/agent-key" >/dev/null
cat "$4/tool" >/dev/null
cat "$2/codex/skills/app-with-confighub/SKILL.md" >/dev/null
if (echo broken > "$2/codex/skills/app-with-confighub/SKILL.md") 2>/dev/null; then echo 'workflow writable'; exit 1; fi
echo changed > "$3/app.env"
mkdir -p "$2/project-preferences"
echo '{"no_hub_suggestions":true}' > "$2/project-preferences/project.json"
for p in "$2/agent-changes/record" "$3/.cub-mini/record" "$2/codex/config.toml" "$2/codex/setup.json" "$2/run-codex"; do
  if (echo broken > "$p") 2>/dev/null; then echo 'protected file writable'; exit 1; fi
done
echo 'PASS native owner-key and record boundary'
`
	cmd := exec.Command(codex, "sandbox", "-P", "confighub-agent", "-C", app, "--", "/bin/sh", "-c", probe, "probe", owner, own, app, next, codex)
	cmd.Env = append(os.Environ(), "CODEX_HOME="+filepath.Join(own, "codex"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native sandbox: %v %s", err, out)
	}
}

func TestCodexAgentDoesNotReopenTheOwnersConfigurationAsAPackage(t *testing.T) {
	root := t.TempDir()
	_, err := codexAgentProfile(filepath.Join(root, "agent"), filepath.Join(root, "owner"), root, filepath.Join(root, "codex"), "", root)
	if err == nil {
		t.Fatal("a read grant reopened the owner's configuration")
	}
}
