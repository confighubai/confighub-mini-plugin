package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// An edit to production's file is production's own change. It is proposed for
// production alone, and the shared base, which every copy that keeps no value
// of its own reads, is not set.
func TestACopiesEditOfLiveAloneDoesNotSetTheSharedBase(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"unit data --space"*) printf 'RATE=100\n' ;;
  *"unit list --space"*) echo '[]' ;;
  *) ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, CopiesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	must := func(path, text string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must(filepath.Join(dir, CopiesDir, "app"), "notes\n")
	must(filepath.Join(dir, CopiesDir, "live.env"), "RATE=100\n")
	must(filepath.Join(dir, "live", "app.env"), "RATE=300\n")
	fileProposalsReady = func(cubclient.Client, string) bool { return true }
	var asked map[string]string
	proposeFileSettings = func(_ cubclient.Client, app string, values map[string]string, why string) (string, error) {
		asked = values
		return "notes-file-proposals/file-1", nil
	}
	defer func() { fileProposalsReady, proposeFileSettings = FileProposalsReady, ProposeFileSettings }()
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	var err error
	out := capture(t, func() { err = takeCopies(c, "notes", []string{"live"}, dir, "More headroom", false, "env") })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	calls, _ := os.ReadFile(log)
	if strings.Contains(string(calls), "--variant base") || strings.Contains(string(calls), "changeorder create") {
		t.Errorf("a live-only edit touched the shared base:\n%s", calls)
	}
	if asked["RATE"] != "300" {
		t.Errorf("production's own proposal was %v", asked)
	}
}

// Once production holds its own value from an approved proposal, a later edit
// of production's file is proposed again the same way: it is not refused for
// differing from the base, which only a change through the base must match.
func TestALaterEditOfLivesOwnValueIsProposedAgain(t *testing.T) {
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
case "$*" in
  *"unit data --space notes-base"*) printf 'RATE=100\n' ;;
  *"unit data --space notes-live"*) printf 'RATE=300\n' ;;
  *"unit list --space"*) echo '[]' ;;
  *) ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for path, text := range map[string]string{
		filepath.Join(dir, CopiesDir, "app"):      "notes\n",
		filepath.Join(dir, CopiesDir, "live.env"): "RATE=300\n",
		filepath.Join(dir, "live", "app.env"):     "RATE=400\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fileProposalsReady = func(cubclient.Client, string) bool { return true }
	var asked map[string]string
	proposeFileSettings = func(_ cubclient.Client, app string, values map[string]string, why string) (string, error) {
		asked = values
		return "notes-file-proposals/file-2", nil
	}
	defer func() { fileProposalsReady, proposeFileSettings = FileProposalsReady, ProposeFileSettings }()
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	var err error
	out := capture(t, func() { err = takeCopies(c, "notes", []string{"live"}, dir, "Still more headroom", false, "env") })
	if err != nil {
		t.Fatalf("refused: %v\n%s", err, out)
	}
	if asked["RATE"] != "400" {
		t.Errorf("production's own proposal was %v", asked)
	}
}
