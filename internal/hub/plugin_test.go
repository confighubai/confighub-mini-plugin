package hub

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Without cub or a hub, hub-backed commands print a concise 1-line setup error
// naming confighub/cub-server and where to install cub, while read-only/tear-down
// local commands (status, stop, uninstall --delete-data) report cleanly without
// downloading anything.
func TestThePluginAloneNamesGetForAPackageCommand(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("PATH", "")
	for _, args := range [][]string{{"install"}, {"open"}} {
		err := Plugin(args)
		if err == nil || !strings.Contains(err.Error(), "cub plugin install server") || strings.Contains(err.Error(), "\n") {
			t.Errorf("%v from the plugin alone: %v", args, err)
		}
	}
	for _, args := range [][]string{{"upload", "app.yaml"}, {"copy", "app", "--to-oci", "ghcr.io/x/y:1"}, {"copy", "--from-oci=ghcr.io/x/y:1"}} {
		err := Plugin(args)
		if err == nil || !strings.Contains(err.Error(), "hub.confighub.com/cub/install.sh") || strings.Contains(err.Error(), "\n") {
			t.Errorf("%v from the plugin alone: %v", args, err)
		}
	}
	for _, args := range [][]string{{"status"}, {"stop"}, {"uninstall", "--delete-data"}} {
		if err := Plugin(args); err != nil {
			t.Errorf("%v with no cub-server installed should exit cleanly, got: %v", args, err)
		}
	}
	if err := Plugin([]string{"uninstall"}); err == nil || !strings.Contains(err.Error(), "--delete-data") {
		t.Errorf("uninstall without --delete-data should refuse safely: %v", err)
	}
	if err := Plugin([]string{"no-such-command"}); err == nil || !strings.Contains(err.Error(), `unknown command "no-such-command"`) {
		t.Errorf("an unknown command: %v", err)
	}
}

// The package cub mini runs from is the one get linked into cub's plugins;
// without that link, the newest one get unpacked for this machine.
func TestThePluginFindsTheInstalledPackage(t *testing.T) {
	cfg := t.TempDir()
	if installedProgram(cfg) != "" {
		t.Fatal("found a package in an empty configuration")
	}
	pkg := func(version string) string {
		p := filepath.Join(cfg, "mini", "confighub-mini-"+version+"-"+runtime.GOOS+"-"+runtime.GOARCH)
		os.MkdirAll(filepath.Join(p, "bin"), 0o755)
		os.WriteFile(filepath.Join(p, "manifest.json"), []byte("{}"), 0o644)
		os.WriteFile(filepath.Join(p, "bin", "cub"), make([]byte, 2<<20), 0o755)
		os.WriteFile(filepath.Join(p, "bin", "confighub-mini-app"), []byte("#!/bin/sh\n"), 0o755)
		return p
	}
	pkg("0.10.7-mini.9")
	newest := pkg("0.10.7-mini.10")
	if got := installedProgram(cfg); got != filepath.Join(newest, "bin", "confighub-mini-app") {
		t.Errorf("without cub's plugin, found %q", got)
	}
	linked := filepath.Join(cfg, "plugins", "mini", "bin", "confighub-mini-app")
	os.MkdirAll(filepath.Dir(linked), 0o755)
	os.Symlink(filepath.Join(cfg, "mini", "confighub-mini-0.10.7-mini.9-"+runtime.GOOS+"-"+runtime.GOARCH, "bin", "confighub-mini-app"), linked)
	if got := installedProgram(cfg); got != linked {
		t.Errorf("with cub's plugin, found %q", got)
	}
}

// The plugin's program carries all MIT hub-client commands (including OCI copy
// and review pages), while NEVER linking Kubernetes libraries or any embedded
// ConfigHub server / PostgreSQL lifecycle code.
func TestThePluginsProgramLinksNoPackageOnlyParts(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "github.com/confighubai/confighub-mini-plugin/cmd/confighub-plugin").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, banned := range []string{"k8s.io/", "sigs.k8s.io/"} {
			if strings.HasPrefix(dep, banned) {
				t.Errorf("the plugin's program links %s", dep)
			}
		}
	}
}

// The download of confighub mini works on a Linux machine with no root
// certificates, as a slim image often is, from roots built into the program.
// macOS always verifies with its own, so its programs leave them out.
func TestOnlyTheLinuxProgramsCarryRootCertificates(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		list := exec.Command("go", "list", "-deps", "github.com/confighubai/confighub-mini-plugin/cmd/confighub-plugin")
		list.Env = append(os.Environ(), "GOOS="+goos, "CGO_ENABLED=0")
		out, err := list.Output()
		if err != nil {
			t.Fatal(err)
		}
		carries := strings.Contains(string(out), "golang.org/x/crypto/x509roots/fallback\n")
		if carries != (goos == "linux") {
			t.Errorf("the %s program carries the fallback root certificates: %v", goos, carries)
		}
	}
}

// A command handed to the package runs as the package's program, with the same
// words, and with the cub configuration it was found in.
func TestThePluginHandsACommandToThePackage(t *testing.T) {
	dir := t.TempDir()
	plugin := filepath.Join(dir, "confighub")
	if out, err := exec.Command("go", "build", "-o", plugin, "github.com/confighubai/confighub-mini-plugin/cmd/confighub-plugin").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	home := filepath.Join(dir, "home")
	app := filepath.Join(home, ".confighub", "plugins", "mini", "bin", "confighub-mini-app")
	os.MkdirAll(filepath.Dir(app), 0o755)
	os.WriteFile(app, []byte("#!/bin/sh\necho \"$CUB_CONFIG: $*\"\nexit 3\n"), 0o755)
	cmd := exec.Command(plugin, "mini", "upload", "app.yaml", "--change-desc", "two words")
	cmd.Env = append(os.Environ(), "HOME="+home, "CUB_CONFIG=")
	out, err := cmd.Output()
	if want := "❯ cub mini upload app.yaml --change-desc \"two words\"\n" + filepath.Join(home, ".confighub") + ": mini upload app.yaml --change-desc two words\n"; string(out) != want {
		t.Errorf("ran %q, want %q", out, want)
	}
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 3 {
		t.Errorf("the package's exit status was not kept: %v", err)
	}
}
