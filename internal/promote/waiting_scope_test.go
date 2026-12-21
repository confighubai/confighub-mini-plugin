package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// On a shared hub every app's changes wait in one list. In an app's folder
// waiting shows that app's, says how many others there are, and --all shows
// them; a folder whose app is gone says what remains.
func TestWaitingIsScopedToTheAppInTheFolder(t *testing.T) {
	dir := t.TempDir()
	if err := journal.WriteAdoptedNote(dir, journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	orders := []waitingOrder{{base: "notes-base", name: "a"}, {base: "other-base", name: "b"}, {base: "notes-file-proposals", name: "c"}}
	spaces := []map[string]any{{"Slug": "notes-base"}, {"Slug": "other-base"}}
	kept, say := scopeWaiting(orders, spaces, dir)
	if len(kept) != 2 || kept[0].name != "a" || kept[1].name != "c" {
		t.Errorf("kept %v", kept)
	}
	if !strings.Contains(say, "1 change order for other apps") || !strings.Contains(say, "cub mini waiting --all") {
		t.Errorf("said %q", say)
	}
	kept, say = scopeWaiting(orders, []map[string]any{{"Slug": "other-base"}}, dir)
	if len(kept) != 3 || !strings.Contains(say, "which this hub does not have") || !strings.Contains(say, "rm ") {
		t.Errorf("a deleted app's folder: kept %d, said %q", len(kept), say)
	}
	if kept, say = scopeWaiting(orders, spaces, t.TempDir()); len(kept) != 3 || say != "" {
		t.Errorf("a folder with no app was scoped: %d %q", len(kept), say)
	}
}

// The orders kept for the app a folder holds include those owned by one of
// its copies, such as the connect order a provider starter leaves in
// APP-live, not only those in its base.
func TestWaitingForAFolderKeepsOrdersOwnedByItsCopies(t *testing.T) {
	dir := t.TempDir()
	if err := journal.WriteAdoptedNote(dir, journal.AdoptedNote{Name: "api", Last: map[string]map[string]string{"base": {}}}); err != nil {
		t.Fatal(err)
	}
	spaces := []map[string]any{
		{"Slug": "api-base", "ComponentID": "c-api"}, {"Slug": "api-live", "ComponentID": "c-api"},
		{"Slug": "api-gw-base", "ComponentID": "c-gw"}, {"Slug": "api-gw-live", "ComponentID": "c-gw"},
	}
	waiting := []waitingOrder{{base: "api-base", name: "upload-1"}, {base: "api-live", name: "connect"}, {base: "api-gw-live", name: "connect"}}
	kept, _ := scopeWaiting(waiting, spaces, dir)
	var got []string
	for _, w := range kept {
		got = append(got, w.base+"/"+w.name)
	}
	if strings.Join(got, " ") != "api-base/upload-1 api-live/connect" {
		t.Errorf("kept %v", got)
	}
}
