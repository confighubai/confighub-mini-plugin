package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A hub that arrives without being asked for leaves the project as it was:
// its note of what the files match is kept with the hub's data.
func TestANoteKeptOutsidePutsNothingInTheFolder(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", home)
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", "")
	before, _ := os.ReadDir(dir)
	note := AdoptedNote{Name: "api", Last: map[string]map[string]string{"base": {"LIMIT": "60"}}}
	if err := WriteAdoptedNoteOutside(dir, note); err != nil {
		t.Fatal(err)
	}
	read, ok := ReadAdoptedNote(dir)
	if !ok || read.Name != "api" || read.Last["base"]["LIMIT"] != "60" {
		t.Fatalf("the note kept outside was not read back: %+v", read)
	}
	// A later write, as each upload makes, stays where the note is.
	read.Last["staging"] = map[string]string{"LIMIT": "90"}
	if err := WriteAdoptedNote(dir, read); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadDir(dir); len(after) != len(before) {
		t.Fatalf("the folder was given a file: %v", after)
	}
	if again, _ := ReadAdoptedNote(dir); again.Last["staging"]["LIMIT"] != "90" {
		t.Fatal("the later write was lost")
	}
	kept := OutsideNote(dir)
	if !strings.HasPrefix(kept, filepath.Join(home, "servers", "mini")+string(filepath.Separator)) {
		t.Fatalf("the note is not with the hub's data, so removing the hub would leave it: %s", kept)
	}
	if info, err := os.Stat(kept); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("the note outside the folder is readable by others")
	}
	if !adopted(dir) || AdoptedName(dir) != "api" {
		t.Fatal("the folder is not known as an app the hub holds")
	}
	// A hook of the agent's session is told the person's configuration.
	t.Setenv("CUB_CONFIG", t.TempDir())
	if AdoptedName(dir) != "" {
		t.Fatal("another configuration read this one's note")
	}
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", home)
	if AdoptedName(dir) != "api" {
		t.Fatal("the hook did not find the note in the person's configuration")
	}
}

// The team's own note, committed with the app, stays in the folder.
func TestAFoldersOwnNoteStaysInTheFolder(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", "")
	dir := t.TempDir()
	if err := WriteAdoptedNote(dir, AdoptedNote{Name: "api"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, AdoptedFile)); err != nil {
		t.Fatal("cub mini adopt's note is no longer in the folder")
	}
	if err := WriteAdoptedNoteOutside(dir, AdoptedNote{Name: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(OutsideNote(dir)); err == nil {
		t.Fatal("a folder with its own note was given a second one outside")
	}
	if AdoptedName(dir) != "other" {
		t.Fatal("the folder's own note was not the one written")
	}
	// A note in the folder that is not a note is never replaced by another.
	if err := os.WriteFile(filepath.Join(dir, AdoptedFile), []byte("Not A Name\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(OutsideNote(dir)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(OutsideNote(dir), []byte("planted\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if AdoptedName(dir) != "" {
		t.Fatal("an unreadable note in the folder was replaced by one from outside")
	}
}

func TestAnExplicitPrivateNotePreservesTheCheckoutNote(t *testing.T) {
	checkout, state := t.TempDir(), t.TempDir()
	if err := os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(checkout, AdoptedFile)
	if err := os.WriteFile(old, []byte("existing\n"), 0644); err != nil {
		t.Fatal(err)
	}
	path, err := PrivateNotePath(checkout, state)
	if err != nil {
		t.Fatal(err)
	}
	note := AdoptedNote{Name: "api", Last: map[string]map[string]string{"base": {"LIMIT": "60"}}}
	if err := WritePrivateAdoptedNote(path, note); err != nil {
		t.Fatal(err)
	}
	if got, ok := ReadPrivateAdoptedNote(path); !ok || got.Last["base"]["LIMIT"] != "60" {
		t.Fatalf("private note did not round trip: %+v", got)
	}
	if data, err := os.ReadFile(old); err != nil || string(data) != "existing\n" {
		t.Fatalf("checkout note changed: %s, %v", data, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private note is not mode 0600: %v", err)
	}
	inside := filepath.Join(checkout, "state")
	if err := os.Mkdir(inside, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(state, "checkout-link")
	if err := os.Symlink(inside, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := PrivateNotePath(checkout, alias); err == nil {
		t.Fatal("accepted a symlink to a note directory inside the checkout")
	}
	public := filepath.Join(state, "public")
	if err := os.Mkdir(public, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := PrivateNotePath(checkout, public); err == nil {
		t.Fatal("accepted a public note directory")
	}
}
