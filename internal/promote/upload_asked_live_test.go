package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func TestAnAskedUploadIsNotRefusedForAnUnrelatedValueProductionKeeps(t *testing.T) {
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
		".env":            "PORT=3000\nGREETING=Hi there\nAPP_NAME=notes\n",
		".env.production": "PORT=3000\nLIMIT=120\n",
	})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{"base": {"PORT": "3000", "GREETING": "Hello", "APP_NAME": "notes"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: "hub"}
	uploadAskedID = "request-1"
	defer func() { uploadAskedID = "" }()
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-staging", "notes-live"}, "Friendlier greeting", false)
	})
	if err != nil && strings.Contains(err.Error(), "what live keeps as its own") {
		t.Errorf("a value production keeps that the request does not name refused the upload: %v", err)
	}
	if !strings.Contains(out, "Left alone: production's own file says something different for LIMIT") {
		t.Errorf("the unrelated value was not said to be left alone:\n%s", out)
	}
}

// A setting the request names is the request's even when the shared file
// already has its value and only production's own file changes it: it is
// not left alone as unrelated, and the upload says how production takes it.
func TestAnAskedUploadKnowsTheSettingsTheRequestNames(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space list --where Slug = 'notes-base'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}}]' ;;
  *"space list --where ComponentID = 'c1'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}},{"Space":{"Slug":"notes-live","SpaceID":"s1","ComponentID":"c1","Labels":{"Variant":"live"},"Annotations":{"UpstreamSpaceID":"s0"}}}]' ;;
  *"unit list --space notes-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]' ;;
  *"unit data app --space notes-"*) printf 'PORT=3000\nGREETING=Hello\n' ;;
  *"space get notes-"*) echo '{"Space":{"Slug":"notes-base","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes"}}' ;;
  *"attestation list --space notes-requests"*) echo '[{"Attestation":{"AttestationID":"request-1","Type":"AgentRequest","Result":"Pass","Claims":{"confighub.com/may-set":"GREETING"}}}]' ;;
  *"changeorder list"*) echo '[]' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	dir := writeApp(t, map[string]string{
		".env":            "PORT=3000\nGREETING=Hello\n",
		".env.production": "PORT=3000\nGREETING=Bonjour\n",
	})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{"base": {"PORT": "3000", "GREETING": "Hello"}, "live": {"PORT": "3000", "GREETING": "Hello"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: "hub"}
	uploadAskedID = "request-1"
	defer func() { uploadAskedID = "" }()
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-live"}, "Greet in French", false)
	})
	if strings.Contains(out, "Left alone") && strings.Contains(out, "GREETING") {
		t.Errorf("GREETING, which the request names, was left alone as unrelated:\n%s", out)
	}
	if !strings.Contains(out, "Production keeps its own settings") || !strings.Contains(out, "GREETING=Bonjour") {
		t.Errorf("the upload did not say how production takes its own GREETING: %v\n%s", err, out)
	}
}
