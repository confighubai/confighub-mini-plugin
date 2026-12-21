package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// TestUploadSaysWhatProductionKeepsAndWhatMatches is what an upload prints,
// word for word, when production's own file changed, when the folder has no
// record of what its files last matched, and when nothing differs.
func TestUploadSaysWhatProductionKeepsAndWhatMatches(t *testing.T) {
	cub := fakeGatedHub(t, map[string]string{
		"notes-base": "PORT=3000\nLOG_LEVEL=info\n",
		"notes-live": "PORT=3000\nLOG_LEVEL=warn\n",
	})
	dir := writeApp(t, map[string]string{".env": "PORT=3000\nLOG_LEVEL=info\n", ".env.production": "LOG_LEVEL=error\n"})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{
		"base": {"PORT": "3000", "LOG_LEVEL": "info"}, "live": {"LOG_LEVEL": "warn"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-live"}, "Fewer logs", true)
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if want := "Production keeps its own settings, and a change to the shared settings does not reach them. Its own file now says LOG_LEVEL=error. Production takes that only as a change you approve. To propose it:\n" +
		"  cub mini set notes LOG_LEVEL=error --variant live --change-desc WHY\n" +
		"Nothing to propose: the shared settings of notes already have the values in your files.\n" +
		"\nNothing has been changed.\n"; out != want {
		t.Errorf("the upload says\n%s\nnot\n%s", out, want)
	}

	if err := journal.WriteAdoptedNote(dir, journal.AdoptedNote{Name: "notes"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("PORT=3001\nLOG_LEVEL=info\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out = capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-live"}, "Fewer logs", true)
	})
	if want := filepath.Join(dir, journal.AdoptedFile) + " has no record of what these files last matched in ConfigHub, so every value that differs from notes is proposed. Without --dry-run, this upload writes that record.\n"; err != nil || !strings.Contains(out, want) {
		t.Errorf("no %q in:\n%v %s", want, err, out)
	}
}

// TestSetSaysWhereItSavedTheValueAndWhy is the line cub mini set ends with,
// word for word, once it has changed a value, and the one it prints when the
// copy had the value already.
func TestSetSaysWhereItSavedTheValueAndWhy(t *testing.T) {
	dir := t.TempDir()
	cub := filepath.Join(dir, "cub")
	script := `#!/bin/sh
case "$*" in
  *"space list --where Slug = 'notes-base'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}}]' ;;
  *"space list --where ComponentID = 'c1'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}},{"Space":{"Slug":"notes-staging","SpaceID":"s1","ComponentID":"c1","Labels":{"Variant":"staging"},"Annotations":{"UpstreamSpaceID":"s0"}}}]' ;;
  *"unit list --space notes-staging"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]' ;;
  *"function set"*"--dry-run"*"LOG_LEVEL"*) printf 'Resource: NoSchema app\n  ~ [Update] LOG_LEVEL\n      debug → warn\n' ;;
  *"function set"*"--dry-run"*) printf 'No changes\n' ;;
  *"function set"*) ;;
  *"unit data"*) printf 'PORT=3000\nLOG_LEVEL=warn\n' ;;
  *"unit get"*) echo '{"Unit":{"Slug":"app","Data":"UE9SVD0zMDAwCg=="}}' ;;
  *"space get"*) echo '{"Space":{"Slug":"notes-staging"}}' ;;
  *) exit 0 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	var err error
	out := capture(t, func() {
		err = Set(cub, []string{"notes", "LOG_LEVEL=warn", "--variant", "staging", "--change-desc", "Quieter logs."})
	})
	if want := "Saved in notes-staging, with the reason: Quieter logs. A later version of what notes-staging is made from will not overwrite this value.\n"; err != nil || !strings.HasSuffix(out, want) {
		t.Errorf("set ends with\n%v %s\nnot\n%s", err, out, want)
	}
	out = capture(t, func() {
		err = Set(cub, []string{"notes", "PORT=3000", "--variant", "staging", "--change-desc", "Quieter logs."})
	})
	if want := "notes-staging already has PORT=3000. A later version of what notes-staging is made from will not overwrite this value now.\n"; err != nil || !strings.HasPrefix(out, want) {
		t.Errorf("set of a value the copy has says\n%v %s\nnot\n%s", err, out, want)
	}
}
