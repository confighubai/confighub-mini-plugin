package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// An upload that stops part way puts back what it wrote and leaves nothing
// to approve: a value that was set and empty is set back to empty, not left
// as the upload wrote it, and a change order already made for one copy is
// given up when the one for the next copy cannot be made.
func TestAnUploadThatStopsPutsBackEmptyValuesAndGivesUpItsOrders(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"space list --where Slug = 'notes-base'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}}]' ;;
  *"space list --where ComponentID = 'c1'"*) echo '[{"Space":{"Slug":"notes-base","SpaceID":"s0","ComponentID":"c1"}},{"Space":{"Slug":"notes-staging","SpaceID":"s1","ComponentID":"c1","Labels":{"Variant":"staging"},"Annotations":{"UpstreamSpaceID":"s0"}}},{"Space":{"Slug":"notes-live","SpaceID":"s2","ComponentID":"c1","Labels":{"Variant":"live"},"Annotations":{"UpstreamSpaceID":"s0"}}}]' ;;
  *"unit list --space notes-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}]' ;;
  *"unit data app --space notes-"*) printf 'FIRST=\nGREETING=Hello\n' ;;
  *"space get notes-"*) echo '{"Space":{"Slug":"notes-base","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"notes","AllowedChangeWorkflowIDs":["w1"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"w1","Stages":[{"Name":"staging","Prerequisites":[{}]},{"Name":"live","Prerequisites":[{}]}]}}' ;;
  *"function set"*"--dry-run"*) printf 'Resource: NoSchema app\n  ~ [Update] %s\n' "$(echo "$*" | sed 's/.*set-string-path \* //; s/ .*//')" ;;
  *"function set"*) ;;
  *"changeorder create"*"--in-scope-space notes-live"*) echo "HTTP 500" >&2; exit 1 ;;
  *"changeorder create"*) ;;
  *"changeorder update"*) ;;
  *"changeorder list"*) echo '[]' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	dir := writeApp(t, map[string]string{".env": "FIRST=on\nGREETING=Hi\n"})
	note := journal.AdoptedNote{Name: "notes", Last: map[string]map[string]string{"base": {"FIRST": "", "GREETING": "Hello"}}}
	if err := journal.WriteAdoptedNote(dir, note); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeFiles(cub, c, "notes", []string{dir}, []string{"notes-staging", "notes-live"}, "Turn FIRST on", false)
	})
	if err == nil {
		t.Fatalf("the upload went on though the second order failed:\n%s", out)
	}
	b, _ := os.ReadFile(log)
	calls := strings.Split(string(b), "\n")
	var putBack, gaveUp bool
	for _, l := range calls {
		if strings.Contains(l, "function set") && !strings.Contains(l, "--dry-run") && strings.Contains(l, "Put back") && strings.HasSuffix(l, "FIRST ") {
			putBack = true
		}
		if strings.Contains(l, "changeorder update") && strings.Contains(l, "--aborted-reason") {
			gaveUp = true
		}
	}
	if !putBack {
		t.Errorf("FIRST, which was set and empty, was not put back: %v\n%s", err, b)
	}
	if !gaveUp {
		t.Errorf("the change order made for staging was left to approve: %v", err)
	}
}
