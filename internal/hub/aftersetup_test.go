package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// The last lines of require-approval --agent, for the agent to pass on as
// they are: what the person has now and what it does next time, then the one
// command they type, by the short cub in their configuration, if a change waits.
func TestTheEndOfSetupSaysWhatThePersonHasAndTheOneCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "greeter")
	_ = os.MkdirAll(dir, 0o755)
	cub := "~/.confighub/mini/cub"
	got := func(c struct {
		dir     string
		waiting []string
		want    string
	}) string {
		return personSaid(c.dir, cub, setupApproval{orders: c.waiting, live: "greeter-live"})
	}
	for _, c := range []struct {
		dir     string
		waiting []string
		want    string
	}{
		{dir, []string{"greeter-base/adopt"}, `
Tell the person this, in these words:
  Production can no longer change without your yes: agents working in ~/greeter change staging at once, and production waits for you.
  One thing to do now: approve production's starting settings. In a terminal of your own, run this; it shows them and asks before it changes anything:
    ~/.confighub/mini/cub variant approve --change-order greeter-live
`},
		{dir, []string{"greeter-base/upload-1"}, `
Tell the person this, in these words:
  Production can no longer change without your yes: agents working in ~/greeter change staging at once, and production waits for you.
  One thing to do now: a change to production waits for you. In a terminal of your own, run this; it shows the change and asks before it changes anything:
    ~/.confighub/mini/cub variant approve --change-order greeter-live
`},
		{dir, nil, `
Tell the person this, in these words:
  Production can no longer change without your yes: agents working in ~/greeter change staging at once, and production waits for you.
  Nothing waits for you now. When a change to production does, you will be given the one command that approves it.
`},
		{"", []string{"greeter-base/a1", "greeter-base/a2"}, `
Tell the person this, in these words:
  Production can no longer change without your yes: an agent's change reaches staging at once, and production waits for you.
  2 changes to production wait for you. In a terminal of your own, run this to see them, with the command that approves each:
    ~/.confighub/mini/cub changeorder list
`},
	} {
		if got := personSaid(c.dir, cub, setupApproval{orders: c.waiting, live: "greeter-live"}); got != c.want {
			t.Errorf("the end of setup says\n%s\nnot\n%s", got, c.want)
		}
		if strings.Count(got(c), " variant approve ") > 1 || strings.Count(got(c), " changeorder list") > 1 {
			t.Errorf("the end of setup hands over more than one command:\n%s", got(c))
		}
	}
}

func TestSetupHandoffOffersStartingValuesBeforeOtherProposals(t *testing.T) {
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
shift 2
case "$1 $2 $3" in
  "space get greeter-live")
    printf '%s\n' '{"Space":{"Annotations":{"confighub.com/StartingValues":"{\"unit\":\"app\",\"revision\":5,\"approvers\":[\"owner\"]}"}}}'
    ;;
  "revision list --space"|"attestation list --space") printf '[]\n' ;;
  "changeorder list --space")
    printf '%s\n' '[{"ChangeOrder":{"State":"New","Slug":"unrelated-upload"}}]'
    ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	const ownerCub = "/home/test/.confighub/mini/package/bin/cub"
	c := cubclient.Client{Cub: cub, Context: "owner"}
	got := personSaid("", ownerCub, readSetupApproval(c, "greeter", "greeter-live"))
	if !strings.Contains(got, ownerCub+" variant approve --change-order greeter-live\n") || strings.Contains(got, "unrelated-upload") {
		t.Fatalf("handoff should offer only the starting-values command:\n%s", got)
	}
}
