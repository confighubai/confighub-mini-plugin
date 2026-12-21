package hub

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// Finding #51: `confighub local status` (and stop / uninstall --delete-data)
// MUST NOT download or install `confighub/cub-server` when it is not installed.
func TestLocalStatusWithoutCubServerDoesNotInstallPlugin(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".confighub")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")

	logFile := filepath.Join(t.TempDir(), "cub.log")
	bin := t.TempDir()
	cubScript := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %q
echo "UNEXPECTED cub invocation: $*" >&2
exit 99
`, logFile)
	if err := os.WriteFile(filepath.Join(bin, "cub"), []byte(cubScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	// 1. local status must report cleanly without calling `cub plugin install`.
	var out bytes.Buffer
	err := captureStdout(&out, func() error {
		return RunPluginCLI([]string{"local", "status"})
	})
	if err != nil {
		t.Fatalf("local status without cub-server failed: %v\noutput:\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Local Hub is not installed") || !strings.Contains(out.String(), "cub plugin install server && cub server local up") {
		t.Errorf("local status output did not give install/start guidance:\n%s", out.String())
	}
	if logged, _ := os.ReadFile(logFile); len(logged) != 0 {
		t.Fatalf("local status must NOT invoke cub (especially cub plugin install), got:\n%s", logged)
	}

	// 2. local stop and local uninstall --delete-data also must NOT install cub-server.
	for _, args := range [][]string{{"local", "stop"}, {"local", "uninstall", "--delete-data"}} {
		out.Reset()
		err := captureStdout(&out, func() error {
			return RunPluginCLI(args)
		})
		if err != nil {
			t.Fatalf("%v without cub-server failed: %v", args, err)
		}
		if !strings.Contains(out.String(), "No Local Hub is installed") {
			t.Errorf("%v unexpected output:\n%s", args, out.String())
		}
	}
	if logged, _ := os.ReadFile(logFile); len(logged) != 0 {
		t.Fatalf("stop/uninstall without cub-server must NOT invoke cub, got:\n%s", logged)
	}
}

// Finding #58: `confighub local staging --help` (and start-from --help) must
// print help and return nil instead of treating `--help` as a folder path.
func TestLocalStagingHelpViaRunPluginCLI(t *testing.T) {
	project, _ := jobFolder(t, "me@example.com")
	_ = project
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"local", "staging", "--help"}, "cub local staging [FOLDER]"},
		{[]string{"local", "staging", "-h"}, "cub local staging [FOLDER]"},
		{[]string{"local", "start-from", "--help"}, "cub local start-from [APP [FOLDER]]"},
		{[]string{"mini", "staging", "--help"}, "cub local staging [FOLDER]"},
	} {
		var out bytes.Buffer
		err := captureStdout(&out, func() error {
			return RunPluginCLI(tc.args)
		})
		if err != nil {
			t.Errorf("RunPluginCLI(%v) returned error: %v", tc.args, err)
		}
		if strings.Contains(out.String(), "is not a folder") {
			t.Errorf("RunPluginCLI(%v) treated help flag as folder: %s", tc.args, out.String())
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("RunPluginCLI(%v) output %q missing %q", tc.args, out.String(), tc.want)
		}
	}
}

// Finding #43: All hub-client commands (adopt, inbox list, deliver, set, preview,
// staging) dispatch in-process via RunPluginCLI without any legacy
// ~/.confighub/mini tarball and NEVER hit the retired releasesAPI.
func TestPluginHubClientDispatchWithoutLegacyTarball(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".confighub")
	project := filepath.Join(home, "greeter")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".env"), []byte("PORT=8080\nGREETING=hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", "")

	if installedProgram(cfg) != "" {
		t.Fatalf("expected no legacy confighub-mini package in %s", cfg)
	}

	logFile := filepath.Join(t.TempDir(), "cub.log")
	bin := t.TempDir()
	cubScript := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %q
case "$*" in
  *"context get -o json"*)
    echo '{"name":"local","coordinate":{"serverURL":"http://127.0.0.1:32180","user":"admin@local.confighub.dev","organizationID":"org-1"}}'
    exit 0
    ;;
  *"space get "*)
    exit 1
    ;;
  *"space list"*)
    echo '[]'
    exit 0
    ;;
  *"component list"*)
    echo '[]'
    exit 0
    ;;
  *"changeorder list"*)
    echo '[]'
    exit 0
    ;;
  *"unit list"*)
    echo '[]'
    exit 0
    ;;
  *"-o json"*)
    echo '[]'
    exit 0
    ;;
esac
exit 0
`, logFile)
	if err := os.WriteFile(filepath.Join(bin, "cub"), []byte(cubScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	// 1. inbox list (`waiting`) runs in-process against stub cub and succeeds!
	var out bytes.Buffer
	if err := captureStdout(&out, func() error { return RunPluginCLI([]string{"inbox", "list"}) }); err != nil {
		t.Fatalf("RunPluginCLI(inbox list) failed: %v\noutput:\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Nothing") && !strings.Contains(out.String(), "waiting") {
		t.Logf("inbox list output: %s", out.String())
	}

	// 2. adopt --dry-run runs in-process without legacy tarball!
	out.Reset()
	if err := captureStdout(&out, func() error { return RunPluginCLI([]string{"repo", "adopt", project, "--dry-run"}) }); err != nil {
		t.Fatalf("RunPluginCLI(repo adopt --dry-run) failed: %v\noutput:\n%s", err, out.String())
	}

	// 3. set / deliver / preview all dispatch directly to promote.* (not failing with "carries no server"!).
	for _, args := range [][]string{
		{"repo", "set", "greeter", "PORT=9090", "--change-desc", "test"},
		{"repo", "deliver", "greeter"},
		{"env", "preview", "--staging"},
	} {
		out.Reset()
		err := captureStdout(&out, func() error { return RunPluginCLI(args) })
		if err != nil {
			msg := err.Error()
			if strings.Contains(msg, "carries no server") || strings.Contains(msg, "no confighub mini release") || strings.Contains(msg, "confighub-mini-app") {
				t.Errorf("RunPluginCLI(%v) failed on retired legacy tarball path: %v", args, err)
			}
		}
	}

	// 4. local staging uses the already-reachable active hub in-process without calling `cub server local up` or `releasesAPI`!
	oldSteps := appJobSteps
	t.Cleanup(func() { appJobSteps = oldSteps })
	connected := false
	appJobSteps.connect = func(pkg, owner, context, dir, name, role, own string, adoptArgs []string) (string, bool, error) {
		connected = true
		if context != "local" {
			t.Errorf("staging got context %q, want local", context)
		}
		return "Production has what the folder held, so nothing waits for your approval now.\n", false, journal.WriteAdoptedNoteOutside(dir, journal.AdoptedNote{Name: name})
	}
	appJobSteps.apps = func(cubclient.Client) ([]string, error) { return nil, nil }
	appJobSteps.waiting = func(cub, dir string) (string, error) { return "Nothing is waiting for you.\n", nil }

	out.Reset()
	if err := captureStdout(&out, func() error { return RunPluginCLI([]string{"local", "staging"}) }); err != nil {
		t.Fatalf("RunPluginCLI(local staging) failed: %v\noutput:\n%s", err, out.String())
	}
	if !connected {
		t.Fatalf("expected RunPluginCLI(local staging) to connect folder in-process")
	}
	logged, _ := os.ReadFile(logFile)
	if !strings.Contains(string(logged), "context get -o json") {
		t.Errorf("expected stub cub to be invoked, log was:\n%s", logged)
	}
	if strings.Contains(string(logged), "server local up") {
		t.Errorf("should NOT start a second Local Hub when active hub is already reachable:\n%s", logged)
	}
}

// Finding #43 & #49: When cub is installed on a clean home with only its default
// unauthenticated context, hub commands report a clear actionable message naming
// both Local Hub (`cub plugin install confighub/cub-server && cub server local up`)
// and Cloud Hub (`cub auth login`).
func TestPluginHubCommandsGuideWhenNoHubConfigured(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".confighub")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")

	bin := t.TempDir()
	cubScript := `#!/bin/sh
echo '{"name":"default","metadata":{"description":"Default context created by cub"},"coordinate":{"serverURL":"https://hub.confighub.com"}}'
`
	if err := os.WriteFile(filepath.Join(bin, "cub"), []byte(cubScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	for _, args := range [][]string{
		{"inbox", "list"},
		{"repo", "adopt", "."},
		{"repo", "deliver", "shop"},
	} {
		err := RunPluginCLI(args)
		if err == nil {
			t.Errorf("RunPluginCLI(%v) succeeded with unconfigured default context, want guidance error", args)
			continue
		}
		for _, want := range []string{"cub plugin install server && cub server local up", "Cloud Hub", "cub auth login"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("RunPluginCLI(%v) error %q missing %q", args, err.Error(), want)
			}
		}
	}
}

// Finding #49: Verify user-facing help in internal/hub uses "Cloud Hub", not "Remote Hub".
func TestNoUserFacingRemoteHubStringsInHubHelp(t *testing.T) {
	if strings.Contains(CoreHubGuidance, "Remote Hub") || !strings.Contains(CoreHubGuidance, "Cloud Hub") {
		t.Errorf("CoreHubGuidance should use Cloud Hub, got: %q", CoreHubGuidance)
	}
	if strings.Contains(TopLevelHelp, "Remote Hub") || !strings.Contains(TopLevelHelp, "Cloud Hub") {
		t.Errorf("TopLevelHelp should use Cloud Hub, got:\n%s", TopLevelHelp)
	}
	for _, noun := range CanonicalNouns() {
		h, _ := NounHelp(noun)
		if strings.Contains(h, "Remote Hub") || strings.Contains(h, "Local/Remote") || strings.Contains(h, "Local <-> Remote") {
			t.Errorf("NounHelp(%q) still mentions Remote Hub:\n%s", noun, h)
		}
	}
}
