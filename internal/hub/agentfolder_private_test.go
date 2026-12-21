package hub

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// An app adopted with --note-dir keeps its note in a private directory, and
// its folder has none. require-approval --dir naming the folder takes it,
// as the note adopt remembered for it says; agents were refused there 9
// times, and named the private directory instead.
func TestAgentSettingsGoIntoAFolderWhoseNoteIsPrivate(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	app := filepath.Join(t.TempDir(), "orders")
	notes := filepath.Join(t.TempDir(), "notes")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(notes, journal.AdoptedFile)
	if err := os.WriteFile(note, []byte("orders\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"orders", "--variant", "live"}
	if _, err := findAppFolder(args, app); err == nil {
		t.Fatal("a folder with no note, and none remembered, was taken")
	}
	if err := journal.RememberPrivateNote(app, note); err != nil {
		t.Fatal(err)
	}
	folder, err := findAppFolder(args, app)
	if err != nil || folder.dir != app {
		t.Fatalf("folder %+v, %v; want %s", folder, err, app)
	}
	// The remembered note names the app; another app's name is refused.
	if _, err := findAppFolder([]string{"billing", "--variant", "live"}, app); err == nil {
		t.Fatal("the folder was taken for another app")
	}
	t.Chdir(app)
	if folder, err := findAppFolder(args, ""); err != nil || folder.dir != app {
		t.Fatalf("run in the folder: %+v, %v", folder, err)
	}
}
