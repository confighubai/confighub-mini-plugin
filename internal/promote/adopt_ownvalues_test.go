package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// Agents added --own-values to the starter's adopt line for a Kustomize app,
// which holds nothing but its own values, and adopt refused the line. It now
// says the flag changes nothing there, and goes on.
func TestOwnValuesChangesNothingForAKustomizeApp(t *testing.T) {
	needsRenderer(t)
	dir := filepath.Join(t.TempDir(), "orders")
	for path, text := range kustomizeFixture {
		p := filepath.Join(dir, path)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": rendered(t, filepath.Join(dir, "overlays/prod"))}
	cub, _ := hubStandIn(t, "orders", copies)
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "orders", "--own-values", "--dry-run"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, said)
	}
	for _, want := range []string{
		"--own-values changes nothing for orders: a Kustomize repository is adopted from what it renders, which holds only its own values, so adopt goes on without it.\n",
		"Nothing was changed. Without --dry-run, ConfigHub would keep orders's configuration",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("adopt does not say %q:\n%s", want, said)
		}
	}
}

// Where --own-values does not apply, the refusal gives the same line
// without it.
func TestOwnValuesRefusedWithTheLineWithoutIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "web app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("PORT=8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(startersSetting, "")
	err := Adopt("cub", []string{dir, "--name", "web", "--own-values", "--change-desc", "Adopt web as it is"})
	want := "nothing was changed, because --own-values does not apply to this app. To adopt it, run the same line without --own-values:\n  cub mini adopt '" + dir + "' --name web --change-desc 'Adopt web as it is'"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
}

// Adopted with --note-dir, the app's folder gets no note, and the note's
// place is remembered outside it, so that require-approval --dir knows the
// folder is the app's.
func TestAdoptWithANoteDirRemembersWhereTheNoteIs(t *testing.T) {
	needsRenderer(t)
	dir := filepath.Join(t.TempDir(), "orders")
	for path, text := range kustomizeFixture {
		p := filepath.Join(dir, path)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	notes := filepath.Join(t.TempDir(), "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": rendered(t, filepath.Join(dir, "overlays/prod"))}
	cub, _ := hubStandIn(t, "orders", copies)
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "orders", "--note-dir", notes}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, said)
	}
	if _, err := os.Stat(filepath.Join(dir, journal.AdoptedFile)); err == nil {
		t.Fatal("the app's folder got a note")
	}
	if got := journal.PrivateNoteName(dir); got != "orders" {
		t.Fatalf("the private note's place was not remembered: %q", got)
	}
}
