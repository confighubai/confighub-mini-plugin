package hub

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureOpenSourceToolsPromptsAndInstallsOnYes(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("PATH", "/nonexistent-empty-path")
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CODEX_SANDBOX", "")

	origTerm := toolsStdinIsTerminal
	origIn := toolsPromptIn
	origCub := installRealCubFunc
	origPlug := installCubPlugin
	origReg := registerMiniPlugin
	t.Cleanup(func() {
		toolsStdinIsTerminal = origTerm
		toolsPromptIn = origIn
		installRealCubFunc = origCub
		installCubPlugin = origPlug
		registerMiniPlugin = origReg
	})

	toolsStdinIsTerminal = func() bool { return true }
	toolsPromptIn = strings.NewReader("y\n")

	var installedPlugins []string
	cubInstalled := false
	miniRegistered := false
	installRealCubFunc = func(c string, out io.Writer) (string, error) {
		cubInstalled = true
		p := filepath.Join(c, "bin", "cub")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			return "", err
		}
		return p, nil
	}
	installCubPlugin = func(cubBin, c, source string) error {
		installedPlugins = append(installedPlugins, source)
		return nil
	}
	registerMiniPlugin = func(c string) error {
		miniRegistered = true
		return nil
	}

	var out bytes.Buffer
	got, err := ensureOpenSourceTools(cfg, true, true, &out)
	if err != nil {
		t.Fatalf("ensureOpenSourceTools error: %v", err)
	}
	if !strings.Contains(out.String(), "Install ConfigHub open source tools? [y/N]") {
		t.Fatalf("missing prompt in output:\n%s", out.String())
	}
	if !cubInstalled || !miniRegistered {
		t.Fatalf("cubInstalled=%v miniRegistered=%v; want both true", cubInstalled, miniRegistered)
	}
	if got != filepath.Join(cfg, "bin", "cub") {
		t.Fatalf("got cub=%q", got)
	}
	if strings.Join(installedPlugins, ",") != "server,secret" {
		t.Fatalf("installedPlugins=%v; want cub-server and cub-secret", installedPlugins)
	}
}

func TestEnsureOpenSourceToolsDeclinedInstallsNothing(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("PATH", "/nonexistent-empty-path")
	t.Setenv("CLAUDECODE", "")

	origTerm := toolsStdinIsTerminal
	origIn := toolsPromptIn
	origCub := installRealCubFunc
	t.Cleanup(func() {
		toolsStdinIsTerminal = origTerm
		toolsPromptIn = origIn
		installRealCubFunc = origCub
	})

	toolsStdinIsTerminal = func() bool { return true }
	toolsPromptIn = strings.NewReader("n\n")
	installRealCubFunc = func(c string, out io.Writer) (string, error) {
		t.Fatal("installRealCubFunc must not be called when user declines")
		return "", nil
	}

	var out bytes.Buffer
	_, err := ensureOpenSourceTools(cfg, true, false, &out)
	if err == nil || !strings.Contains(err.Error(), "nothing was installed") {
		t.Fatalf("err=%v; want nothing was installed", err)
	}
	if !strings.Contains(out.String(), "Install ConfigHub open source tools? [y/N]") {
		t.Fatalf("missing prompt:\n%s", out.String())
	}
}

func TestEnsureOpenSourceToolsNonInteractiveNeverDownloadsCub(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("PATH", "/nonexistent-empty-path")

	origTerm := toolsStdinIsTerminal
	origCub := installRealCubFunc
	t.Cleanup(func() {
		toolsStdinIsTerminal = origTerm
		installRealCubFunc = origCub
	})

	toolsStdinIsTerminal = func() bool { return false }
	installRealCubFunc = func(c string, out io.Writer) (string, error) {
		t.Fatal("installRealCubFunc must not run non-interactively")
		return "", nil
	}

	var out bytes.Buffer
	_, err := ensureOpenSourceTools(cfg, true, false, &out)
	if err == nil || !strings.Contains(err.Error(), "hub.confighub.com/cub/install.sh") {
		t.Fatalf("err=%v; want manual install guidance", err)
	}
}
