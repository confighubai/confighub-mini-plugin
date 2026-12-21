package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// config.toml beside an adopted app's .env is not the app's own, and an upload
// never leaves a half-made change.
func TestAnUploadLeavesOutAConfigTomlTheAppWasNotMadeFrom(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space list --where Slug = 'notes-base'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}}]' ;;
  *"space list --where ComponentID = 'c1'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}},{"Space":{"Slug":"notes-staging","SpaceID":"s1","ComponentID":"c1","Labels":{"Variant":"staging"},"Annotations":{"UpstreamSpaceID":"s0"}}}]' ;;
  *"unit list --space notes-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]' ;;
  *"unit data app --space notes-"*) printf 'PORT=3000\nGREETING=Hello\nAPP_NAME=notes\n' ;;
  *"space get notes-"*) echo '{"Space":{"Slug":"notes-base","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes"}}' ;;
  *"function set"*"--dry-run"*) printf 'Resource: NoSchema app\n  ~ [Update] %s\n' "$(echo "$*" | sed 's/.*set-string-path \* //; s/ .*//')" ;;
  *"function set"*) ;;
  *"changeorder list"*) echo '[]' ;;
  *"promote"*) ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	dir := writeApp(t, map[string]string{
		".env":        "PORT=3000\nGREETING=Hi there\nAPP_NAME=notes\n",
		"config.toml": "TIMEOUT=30\nRETRIES=5\n",
	})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{"base": {"PORT": "3000", "GREETING": "Hello", "APP_NAME": "notes"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-staging"}, "Friendlier greeting", false)
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	calls, _ := os.ReadFile(log)
	var sets []string
	for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if strings.Contains(call, "function set") && !strings.Contains(call, "--dry-run") {
			sets = append(sets, call)
		}
	}
	for _, set := range sets {
		if !strings.Contains(set, "set-string-path * GREETING Hi there") {
			t.Errorf("the upload set\n%s\nnot GREETING alone, from .env", strings.Join(sets, "\n"))
			break
		}
	}
	if len(sets) == 0 {
		t.Error("the upload set nothing")
	}
	if !strings.Contains(out, "GREETING: Hello → Hi there") || strings.Contains(out, "TIMEOUT") {
		t.Errorf("the upload says\n%s", out)
	}
}

func TestAnUploadThatFailsHalfWayPutsBackWhatItWrote(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space list --where Slug = 'notes-base'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}}]' ;;
  *"space list --where ComponentID = 'c1'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}},{"Space":{"Slug":"notes-staging","SpaceID":"s1","ComponentID":"c1","Labels":{"Variant":"staging"},"Annotations":{"UpstreamSpaceID":"s0"}}}]' ;;
  *"unit list --space notes-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]' ;;
  *"unit data app --space notes-"*) printf 'FIRST=1\nSECOND=2\n' ;;
  *"space get notes-"*) echo '{"Space":{"Slug":"notes-base","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes"}}' ;;
  *"function set"*"--dry-run"*) printf 'Resource: NoSchema app\n  ~ [Update] %s\n' "$(echo "$*" | sed 's/.*set-string-path \* //; s/ .*//')" ;;
  *"function set"*"SECOND"*) echo "HTTP 500: internal error" >&2; exit 1 ;;
  *"function set"*) ;;
  *"changeorder list"*) echo '[]' ;;
  *"promote"*) ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	dir := writeApp(t, map[string]string{".env": "FIRST=10\nSECOND=20\n"})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{"base": {"FIRST": "1", "SECOND": "2"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-staging"}, "Raise both", false)
	})
	if err == nil || !strings.Contains(err.Error(), "put back") {
		t.Fatalf("a failed upload did not say it put back what it wrote: %v\n%s", err, out)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "set-string-path * FIRST 1") {
		t.Errorf("FIRST was not set back to 1:\n%s", calls)
	}
	if n, _ := journal.ReadAdoptedNote(dir); n.Last["base"]["FIRST"] != "1" {
		t.Errorf("the note says the files already match the hub: %v", n.Last)
	}
}
