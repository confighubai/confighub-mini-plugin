package hub

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEchoCommandLineFormattingAndGuards(t *testing.T) {
	t.Setenv("CUB_NO_ECHO", "")
	t.Setenv("CUB_MINI_QUIET", "")
	_ = os.Unsetenv("NO_COLOR")
	t.Setenv("FORCE_COLOR", "1")

	var buf bytes.Buffer
	EchoCommandLine([]string{"agent", "lock", "DB_MAX_CONNS", "--reason", "RDS connection ceiling"}, &buf)
	got := buf.String()
	wantPlain := `❯ cub agent lock DB_MAX_CONNS --reason "RDS connection ceiling"`
	if !strings.Contains(got, wantPlain) {
		t.Fatalf("expected %q in echo output, got %q", wantPlain, got)
	}
	if !strings.Contains(got, "\x1b[36m") {
		t.Fatalf("expected ANSI cyan escape with FORCE_COLOR=1, got %q", got)
	}

	// NO_COLOR strips ANSI escapes cleanly
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("NO_COLOR", "1")
	buf.Reset()
	EchoCommandLine([]string{"agent", "card"}, &buf)
	if strings.TrimSpace(buf.String()) != "❯ cub agent card" {
		t.Fatalf("expected plain echo with NO_COLOR=1, got %q", buf.String())
	}

	// Silent for machine / JSON / protocol / stream-isolated commands
	silentCases := [][]string{
		{"mini", "hook"},
		{"agent", "mcp"},
		{"agent", "share", "shop", "--for", "sam"},
		{"agent", "status", "--json"},
		{"agent", "changes", "--export-md", "diff.md"},
		{"unit", "list", "-o", "json"},
		{"--help"},
		{"agent", "lock", "--help"},
		{"--version"},
	}
	for _, tc := range silentCases {
		buf.Reset()
		EchoCommandLine(tc, &buf)
		if buf.Len() != 0 {
			t.Errorf("expected no echo for %v, got %q", tc, buf.String())
		}
	}

	// CUB_NO_ECHO=1 silences normal commands too
	t.Setenv("CUB_NO_ECHO", "1")
	buf.Reset()
	EchoCommandLine([]string{"agent", "card"}, &buf)
	if buf.Len() != 0 {
		t.Errorf("expected silence with CUB_NO_ECHO=1, got %q", buf.String())
	}
}

func TestDispatchCoreCubProgressiveInstallAndShimCleanup(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", filepath.Join(home, ".confighub"))
	t.Setenv("PATH", localBin)

	// Fake bootstrap shim pointing at our test executable
	self, err := resolvedSelfExecutable()
	if err != nil {
		t.Fatal(err)
	}
	shimPath := filepath.Join(localBin, "cub")
	if err := os.Symlink(self, shimPath); err != nil {
		t.Fatal(err)
	}

	// Stub interactive terminal + progressive installers + execCoreCub
	oldTTY := toolsStdinIsTerminal
	oldPrompt := toolsPromptIn
	oldInstallCub := installRealCubFunc
	oldInstallPlugin := installCubPlugin
	oldRegister := registerMiniPlugin
	oldExec := execCoreCub
	defer func() {
		toolsStdinIsTerminal = oldTTY
		toolsPromptIn = oldPrompt
		installRealCubFunc = oldInstallCub
		installCubPlugin = oldInstallPlugin
		registerMiniPlugin = oldRegister
		execCoreCub = oldExec
	}()

	toolsStdinIsTerminal = func() bool { return true }
	toolsPromptIn = strings.NewReader("y\n")
	realCubPath := filepath.Join(home, ".confighub", "bin", "cub")
	var installedPlugins []string
	var execBin string
	var execArgs []string
	installRealCubFunc = func(cfg string, out io.Writer) (string, error) {
		return realCubPath, nil
	}
	installCubPlugin = func(cubBin, cfg, source string) error {
		installedPlugins = append(installedPlugins, source)
		return nil
	}
	registerMiniPlugin = func(cfg string) error { return nil }
	execCoreCub = func(cubBin string, args []string) error {
		execBin = cubBin
		execArgs = args
		return nil
	}

	var out bytes.Buffer
	if err := dispatchCoreCubTo([]string{"server", "local", "up"}, &out); err != nil {
		t.Fatalf("dispatchCoreCubTo(server local up): %v", err)
	}
	if execBin != realCubPath || strings.Join(execArgs, " ") != "server local up" {
		t.Fatalf("unexpected exec: bin=%q args=%v", execBin, execArgs)
	}
	if len(installedPlugins) != 1 || installedPlugins[0] != "server" {
		t.Fatalf("expected server plugin auto-installed, got %v", installedPlugins)
	}
	if _, err := os.Lstat(shimPath); !os.IsNotExist(err) {
		t.Fatalf("expected bootstrap shim %s to be removed after real cub install", shimPath)
	}
}
