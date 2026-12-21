package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// The hub previews a change from the value its function replaced in the base.
// The line the person approves from says what production holds now, which may
// be its own value, and leaves out a value it already has.
func TestWaitingShowsWhatProductionHoldsAsTheFromValue(t *testing.T) {
	dir := t.TempDir()
	preview := `{"Spaces":[{"SpaceSlug":"app-live","Action":"Update","Units":[{"Slug":"app.env","Action":"Update","Diff":{"Resources":[{"Resource":{"ResourceType":"AppConfig/Env","ResourceNameWithoutScope":"app.env"},"Changes":[` +
		`{"DisplayPath":"RATE","ChangeType":"update","FromValue":"1000","ToValue":"2000"},` +
		`{"DisplayPath":"BURST","ChangeType":"update","FromValue":"5","ToValue":"30"}]}]}}]}]}`
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"*\" promote \"*) cat <<'EOF'\n" + preview + "\nEOF\n;;\n" +
		"*\"unit data\"*) printf 'RATE=100\\nBURST=30\\n';;\n" +
		"*) exit 1;;\nesac\n"
	cub := filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: dir, Context: "hub"}
	w := &waitingOrder{base: "app-base", name: "upload-1", id: "co-1", scope: []string{"app-live"}}
	lines, _, _ := shipped(c, w, "app-live")
	got := strings.Join(lines, "\n")
	if want := "app.env: RATE 100 → 2000"; got != want {
		t.Errorf("got %q, want %q (BURST is already 30 in production and must not be listed)", got, want)
	}
}
