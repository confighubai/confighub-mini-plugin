package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A Space's Triggers come across, and a Space copied earlier that selects them
// selects them again, since a selection is worked out when it is set.
func TestCopiedRulesReachSpacesCopiedEarlier(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$*\" in\n  *\"space list\"*) echo '[{\"Space\":{\"Slug\":\"notes-base\",\"WhereTrigger\":\"Space.Slug = '\"'\"'pattern-web'\"'\"'\"}}]' ;;\n  *\"trigger list\"*) echo '[]' ;;\nesac\n"
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s := copySpace{Slug: "pattern-web", Triggers: []copyTrigger{{Slug: "limit", Event: "Mutation", Toolchain: "AppConfig/Env", Function: "vet-cel", Args: []string{"true"}, Warn: true}}}
	if err := writeRules(cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}, &s); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{"trigger create --space pattern-web --warn limit Mutation AppConfig/Env vet-cel true", "space update notes-base --where-trigger Space.Slug = 'pattern-web'"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
}
