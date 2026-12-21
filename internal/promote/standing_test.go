package promote

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// standingHub is a fake hub holding what a provider starter leaves at adopt:
// the order shop-live/connect, in production's own Space and with that Space
// alone in scope, which the hub marks Released at once. The answers are
// ConfigHub v0.10.7's own. approved says an approval of it is recorded.
func standingHub(t *testing.T, approved bool) (cub, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "cub.log")
	attestations := "[]"
	if approved {
		attestations = `[{"Attestation":{"AttestationID":"a-1","ChangeOrderID":"order-1","Result":"Pass","SpaceSlug":"shop-live","Type":"Approval"}}]`
	}
	files := map[string]string{
		"orders": `[{"ChangeOrder":{"ChangeOrderID":"order-1","Slug":"connect","SpaceID":"live-id","SpaceSlug":"shop-live","State":"Released","UpdateType":"UpgradeUnit",
			"Description":"Connect the existing app without changing its running configuration","StartTagID":"start-tag","EndTagID":"end-tag","InScopeSpaceIDs":["live-id"]}},
			{"ChangeOrder":{"ChangeOrderID":"order-2","Slug":"adopt","SpaceID":"base-id","SpaceSlug":"shop-base","State":"Released","UpdateType":"UpgradeUnit",
			"Description":"An earlier change, approved and promoted","InScopeSpaceIDs":["live-id"]}}]`,
		"spaces":       `[{"Space":{"SpaceID":"base-id","Slug":"shop-base"}},{"Space":{"SpaceID":"live-id","Slug":"shop-live"}}]`,
		"attestations": attestations,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %[1]q
d=%[2]q
case "$*" in
  *"changeorder list"*) cat $d/orders;;
  *"space list"*) cat $d/spaces;;
  *"unit list --space * --where"*) echo "[]";;
  *"unit list --space shop-live"*) echo '[{"Unit":{"Slug":"app","HeadRevisionNum":4}}]';;
  *"attestation list --space shop-live"*) cat $d/attestations;;
  *"attestation list"*) echo "[]";;
  *"variant approve shop-live --change-order shop-live/connect"*) echo "Recorded pass Approval attestation a-1 in shop-live, covering 1 revision(s)";;
  *) echo "no answer for: $*" >&2; exit 1;;
esac
`, log, dir)
	cub = filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	return cub, log
}

// A provider starter's adopt says the order shop-live/connect waits for the
// person, and cub mini waiting shows it. Waiting said "Nothing is waiting
// for you", and cub mini approve refused it, as the hub marks an order that
// changes nothing Released at once.
func TestWaitingShowsAndApproveTakesAnOrderThatChangesNothing(t *testing.T) {
	cub, log := standingHub(t, false)
	var err error
	out := capture(t, func() { err = Waiting(cub, nil) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("$ cub mini waiting\n%s", out)
	want := "A change to production waits for your approval: Connect the existing app without changing its running configuration. Its name is shop-live/connect.\n" +
		"  It changes no setting. Once you approve it, production can be delivered as it is now: revision 4 of app.\n" +
		"  To approve it: cub mini approve shop-live/connect\n"
	if out != want {
		t.Errorf("cub mini waiting says\n%s\nnot\n%s", out, want)
	}
	if strings.Contains(out, "shop-base/adopt") {
		t.Errorf("an order promoted already is shown as waiting:\n%s", out)
	}
	out = capture(t, func() { err = Approve(cub, []string{"shop-live/connect", "--yes", "--note", "Read it"}) })
	t.Logf("$ cub mini approve shop-live/connect --yes --note \"Read it\"\n%scub mini: %v", out, err)
	if err != nil {
		t.Fatal(err)
	}
	calls := logOf(t, log)
	if !strings.Contains(calls, "variant approve shop-live --change-order shop-live/connect --note Read it --claim confighub.com/change-order=shop-live/connect --claim confighub.com/read-against=shop-live:app@4") {
		t.Errorf("the approval was not recorded in shop-live with what was read:\n%s", calls)
	}
	if strings.Contains(calls, "promote") {
		t.Errorf("an order that changes nothing was promoted:\n%s", calls)
	}
	if !strings.Contains(out, "Approved shop-live/connect. Production can now be delivered as it was when you read it.\n") {
		t.Errorf("approve does not say what it did:\n%s", out)
	}
}

// Once its approval is recorded, the order no longer waits.
func TestAnApprovedOrderThatChangesNothingNoLongerWaits(t *testing.T) {
	cub, _ := standingHub(t, true)
	var err error
	out := capture(t, func() { err = Waiting(cub, nil) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out != "Nothing is waiting for you.\n" {
		t.Errorf("an approved order is still shown:\n%s", out)
	}
}

// A provider starter's adopt said of production "nothing waits", then that
// the order it opened waits for the person. It now says once what waits.
func TestAdoptWithAProviderStarterSaysProductionWaitsForItsOrder(t *testing.T) {
	starters, _ := filepath.Abs(filepath.Join("..", "..", "starters"))
	t.Setenv("CUB_MINI_STARTERS", starters)
	files, root := vercelApp(t)
	said, _, _ := strings.Cut(adoptTranscript(t, files, []string{"--provider-root", root}), "--- cub\n")
	want := "  Production has what the folder held. It is not delivered until you approve the order api-live/connect: cub mini approve api-live/connect\n"
	if !strings.Contains(said, want) || strings.Contains(said, "nothing waits") {
		t.Errorf("adopt does not say %q:\n%s", want, said)
	}
}
