package journal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAdoptedNoteCannotReadOrOverwriteASymlinkTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "owner-fixture")
	original := []byte("private owner fixture, not an app name\n")
	if err := os.WriteFile(target, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, AdoptedFile)); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadAdoptedNote(dir); ok {
		t.Error("a project note followed an outside symlink")
	}
	if err := WriteAdoptedNote(dir, AdoptedNote{Name: "api"}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(target)
	if err != nil || string(after) != string(original) {
		t.Error("writing the note changed its symlink target")
	}
}

func TestAdoptedNoteRejectsUntrustedTextAsAnAppName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, AdoptedFile), []byte("{private fixture, not a slug}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if name := AdoptedName(dir); name != "" {
		t.Fatal("arbitrary file text was returned for interpolation into agent context")
	}
}
