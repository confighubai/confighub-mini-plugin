package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// starterFile writes the web starter at a version, as a person proposes it.
func starterFile(t *testing.T, version string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "starters", "web.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "web.yaml")
	if err := os.WriteFile(f, []byte(strings.Replace(string(b), "version: 1", "version: "+version, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// One command proposes a starter's next version: the file in the hub, and a
// change order under the starters' rule, with the approve line printed. It
// approves nothing.
func TestStarterProposePutsTheVersionBehindItsApproval(t *testing.T) {
	approving(t, nil)
	cub, log := fake(t, "cub", map[string]string{
		"space get starters-approved":      "!no such space",
		"space get starters":               `{}`,
		"unit get --space starters web":    `{"Unit":{"Slug":"web"}}`,
		"unit update --space starters web": `{}`,
		"changeorder create":               `{}`,
	})
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "owner")
	var err error
	out := capture(t, func() {
		err = StarterCommand(cub, []string{"propose", "web", starterFile(t, "2"), "--change-desc", "Warn keeps what an incident needs"})
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	commands := logOf(t, log)
	for _, want := range []string{
		"unit update --space starters web",
		"--change-desc Warn keeps what an incident needs",
		"changeorder create --space starters web-v2 --in-scope-space starters --change-workflow workflows/starters-approval --description Warn keeps what an incident needs",
	} {
		if !strings.Contains(commands, want) {
			t.Errorf("did not run %q:\n%s", want, commands)
		}
	}
	if strings.Contains(commands, " variant approve ") {
		t.Errorf("it approved:\n%s", commands)
	}
	if !strings.Contains(out, "cub mini approve starters/web-v2") {
		t.Errorf("no approve line:\n%s", out)
	}
}

// A file that is not the starter named, or not newer than the version the
// hub holds, is refused, and nothing is written.
func TestStarterProposeRefusals(t *testing.T) {
	approving(t, nil)
	hubVersions = func(cubclient.Client) map[string]int { return map[string]int{"web": 2} }
	cub, log := fake(t, "cub", map[string]string{"space get": `{}`})
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "owner")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"propose", "api", starterFile(t, "3"), "--change-desc", "x"}, "is the starter web, not api"},
		{[]string{"propose", "web", starterFile(t, "2"), "--change-desc", "x"}, "holds version 2 of web approved already"},
		{[]string{"propose", "web", starterFile(t, "3")}, "--change-desc"},
	} {
		if err := StarterCommand(cub, c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
	if w := writesIn(logOf(t, log)); w != "" || strings.Contains(logOf(t, log), "create") {
		t.Errorf("a refusal wrote:\n%s", logOf(t, log))
	}
}
