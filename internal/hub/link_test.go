package hub

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A hub's runtime uses no second copy of the package, and outlives it. On
// macOS each file is a clone, a file of its own sharing the disk, so that no
// file has a name in another hub's runtime; elsewhere it is a hard link.
func TestLinkTreeSharesFilesAndOutlivesTheSource(t *testing.T) {
	base := t.TempDir()
	src, dst := filepath.Join(base, "pkg"), filepath.Join(base, "runtime")
	if err := os.MkdirAll(filepath.Join(src, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(src, "lib", "a")
	if err := os.WriteFile(file, []byte("data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a", filepath.Join(src, "lib", "b")); err != nil {
		t.Fatal(err)
	}
	linkTree(src, dst)
	from, _ := os.Stat(file)
	to, err := os.Stat(filepath.Join(dst, "lib", "a"))
	switch {
	case err != nil:
		t.Errorf("not there: %v", err)
	case runtime.GOOS == "darwin" && os.SameFile(from, to):
		t.Error("hard-linked on macOS, where it should be a clone of its own")
	case runtime.GOOS != "darwin" && !os.SameFile(from, to):
		t.Error("not linked")
	}
	if target, err := os.Readlink(filepath.Join(dst, "lib", "b")); err != nil || target != "a" {
		t.Errorf("symlink: %q %v", target, err)
	}
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "lib", "a")); err != nil || string(b) != "data" {
		t.Errorf("gone with its source: %q %v", b, err)
	}
}

func TestInterruptedAgentSignInUsesOnlyItsOriginalHub(t *testing.T) {
	config := t.TempDir()
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
case "$*" in
  "context get app-agent -o json") cat "$CUB_CONFIG/existing" ;;
  "--context app-agent auth login --private-key=test-key") touch "$CUB_CONFIG/logged-in" ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	server := "http://127.0.0.1:9090"
	if err := os.WriteFile(filepath.Join(config, "existing"), []byte(`{"coordinate":{"serverURL":"http://127.0.0.1:8080"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := signInWithKey(cub, config, "app-agent", "test-key", server); err == nil || exists(filepath.Join(config, "logged-in")) {
		t.Fatal("attempted agent sign-in against the wrong hub", err)
	}
	if err := os.WriteFile(filepath.Join(config, "existing"), []byte(`{"coordinate":{"serverURL":"http://127.0.0.1:9090"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := signInWithKey(cub, config, "app-agent", "test-key", server); err != nil || !exists(filepath.Join(config, "logged-in")) {
		t.Fatal("left the existing context without its agent sign-in", err)
	}
}

func TestPreviewIdentityRefusesAnExistingAccount(t *testing.T) {
	c := cubclient.Client{Config: t.TempDir(), Context: "owner", Cub: filepath.Join(t.TempDir(), "cub")}
	script := `#!/bin/sh
case "$*" in
  "--context owner serviceaccount create app-agent --display-name agent app-agent on "*' --org-role none -o json')
    mkdir "$CUB_CONFIG/new-account" || exit 1
    echo '{"ServiceAccount":{"UserID":"fresh"}}' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(c.Cub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if account, err := createPreviewAgent(c, "app-agent"); err != nil || cubclient.String(account, "UserID") != "fresh" {
		t.Fatal(account, err)
	}
	if _, err := createPreviewAgent(c, "app-agent"); err == nil {
		t.Fatal("a duplicate setup adopted the existing account")
	}
}
