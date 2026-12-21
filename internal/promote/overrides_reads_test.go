package promote

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func TestAppStateReadsRevisionsForItsCopiesTogether(t *testing.T) {
	cub, log := fake(t, "cub", map[string]string{
		"component get board": `{"Component":{"ComponentID":"id-board"}}`,
		"space list":          `[{"Space":{"ComponentID":"id-board","Slug":"board-base","SpaceID":"base"}},{"Space":{"ComponentID":"id-board","Slug":"board-live","SpaceID":"live"}},{"Space":{"ComponentID":"another","Slug":"shop-live","SpaceID":"unrelated"}}]`,
		"unit list --space * --where Space.ComponentID = 'id-board'": `[{"Space":{"Slug":"board-base"},"Unit":{"Slug":"app","SpaceID":"base","HeadRevisionNum":6}},{"Space":{"Slug":"board-live"},"Unit":{"Slug":"app","SpaceID":"live","HeadRevisionNum":2}}]`,
	})
	state, base, err := appState(cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}, "board")
	if err != nil || cubclient.String(base, "Slug") != "board-base" || len(state.Units) != 2 || state.Units["board-base/app"] != 6 || state.Units["board-live/app"] != 2 {
		t.Fatalf("revisions for the app: %#v %v %v", state, base, err)
	}
	calls, err := os.ReadFile(log)
	if err != nil || strings.Count(string(calls), "unit list ") != 1 {
		t.Fatalf("unit reads: %s (%v)", calls, err)
	}
}

func TestAppStateReadsCopiesMissingFromTheJoinedList(t *testing.T) {
	cub, log := fake(t, "cub", map[string]string{
		"component get board": `{"Component":{"ComponentID":"c1"}}`,
		"space list":          `[{"Space":{"ComponentID":"c1","Slug":"board-base","Annotations":{"mini.confighub.com/setup-seen":"{\"units\":{\"board-base/app\":3}}"}}},{"Space":{"ComponentID":"c1","Slug":"board-live"}}]`,
		"unit list --space * --where Space.ComponentID = 'c1'": `[{"Space":{"Slug":"board-base"},"Unit":{"Slug":"app","HeadRevisionNum":4}},{"Space":{"Slug":"other-live"},"Unit":{"Slug":"private","HeadRevisionNum":1}}]`,
		"unit list --space board-live":                         `[{"Unit":{"Slug":"app","HeadRevisionNum":2}}]`,
		"space update --patch board-base":                      "{}",
	})
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "owner"}
	st, base, err := appState(c, "board")
	prev, found := readSeen(base)
	if err != nil || len(st.Units) != 2 || st.Units["board-live/app"] != 2 || !found || prev.Units["board-base/app"] != 3 {
		t.Fatalf("incomplete snapshot: %#v, previous %#v, found %t, error %v", st, prev, found, err)
	}
	if err := os.WriteFile(log, nil, 0600); err != nil {
		t.Fatal(err)
	}
	(&Outside{c: c, app: "board", ok: true}).Say(io.Discard)
	calls, err := os.ReadFile(log)
	if err != nil || strings.Count(string(calls), "component get board") != 1 || strings.Count(string(calls), "space update --patch board-base") != 1 {
		t.Fatalf("expected one compared snapshot to be saved: %s (%v)", calls, err)
	}
}
