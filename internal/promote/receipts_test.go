package promote

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// receiptsHub is a fake hub holding production's revision 4, which came by an
// order of type Invoke that an agent made with plain cub in the base's Space:
// the order's draft stage ran in api-file-proposals, where the owner approved
// it, and the owner's promotion wrote revision 4. The hub records who made the
// order as its UserID; order is the order as the hub lists it, so a test can
// leave that out.
func receiptsHub(t *testing.T, order string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"units": `[{"Unit":{"Slug":"app","SpaceID":"live-id","HeadRevisionNum":4}}]`,
		"revisions": `[{"Revision":{"RevisionNum":4,"RevisionID":"rev-4","UserID":"owner-id","CreatedAt":"2026-11-11T10:00:00Z",
			"Description":"Debug logging to diagnose production","ChangeOrders":{"order-1":true}}}]`,
		// An agent's key is a service account: the hub lists its user by a
		// generated name, and the service account by the agent's.
		"users":    `[{"User":{"UserID":"owner-id","Username":"owner"}},{"User":{"UserID":"agent-id","Username":"0f6c-agent-id@serviceaccount.confighub.dev"}}]`,
		"accounts": `[{"ServiceAccount":{"Slug":"probe-agent","UserID":"agent-id"}}]`,
		"orders":   order,
		"approvals": `[{"Attestation":{"AttestationID":"a-1","Type":"Approval","ChangeOrderID":"order-1","UserID":"owner-id","CreatedAt":"2026-11-11T09:59:00Z",
			"Note":"debug logging for the incident","Claims":{"confighub.com/read":"api-live: app: LOG_LEVEL=info → LOG_LEVEL=debug"}}}]`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := fmt.Sprintf(`#!/bin/sh
d=%q
case "$*" in
  *"unit list --space api-live"*) cat $d/units;;
  *"revision list --space api-live app"*) cat $d/revisions;;
  *"revision list --space api-base app"*) echo "[]";;
  *"user list"*) cat $d/users;;
  *"serviceaccount list"*) cat $d/accounts;;
  *"unit blame app --space api-live"*) echo "[]";;
  *"changeorder list"*) cat $d/orders;;
  *"attestation list --space draft-id"*) cat $d/approvals;;
  *"attestation list"*) echo "[]";;
  *) echo "no answer for: $*" >&2; exit 1;;
esac
`, dir)
	cub := filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	return cub
}

const invokeOrderByTheAgent = `[{"ChangeOrder":{"ChangeOrderID":"order-1","Slug":"live-debug","SpaceSlug":"api-base","SpaceID":"base-id","State":"Released",
	"UpdateType":"Invoke","UserID":"agent-id","Promotions":[{"Stage":"file-draft","SpaceIDs":["draft-id"]},{"Stage":"live","SpaceIDs":["live-id"]}]}}]`

// An order an agent made with plain cub carries no sandbox receipt, but the
// hub records whose key made it. The receipt says so, rather than "not known".
func TestReceiptsNameWhoseKeyMadeTheOrder(t *testing.T) {
	cub := receiptsHub(t, invokeOrderByTheAgent)
	var err error
	out := capture(t, func() { err = Receipts(cub, []string{"api-live", "app"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("$ cub mini receipts api-live app\n%s", out)
	if want := "  Proposed by:    probe-agent, whose key made the change order api-base/live-debug\n"; !strings.Contains(out, want) {
		t.Errorf("the receipt does not say who made the order, %q:\n%s", want, out)
	}
	if strings.Contains(out, "not known") {
		t.Errorf("the receipt says the proposer is not known, though the hub records whose key made the order:\n%s", out)
	}
	for _, want := range []string{"written to the hub 2026-11-11 10:00:00 UTC with owner's key", "Approved:", "by owner"} {
		if !strings.Contains(out, want) {
			t.Errorf("the receipt does not say %q:\n%s", want, out)
		}
	}
}

// An order the hub lists with no maker, as an order made before the hub kept
// one, is still said to be not known, with only the key that wrote it.
func TestReceiptsSayNotKnownWhenTheHubRecordsNoMaker(t *testing.T) {
	cub := receiptsHub(t, strings.Replace(invokeOrderByTheAgent, `"UserID":"agent-id",`, "", 1))
	var err error
	out := capture(t, func() { err = Receipts(cub, []string{"api-live", "app"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if want := "  Proposed by:    not known: no receipt names it, only the key that wrote it\n"; !strings.Contains(out, want) {
		t.Errorf("the receipt does not say %q:\n%s", want, out)
	}
}

func TestReceiptsAcceptsAppNameResolvingLive(t *testing.T) {
	cub := receiptsHub(t, invokeOrderByTheAgent)
	var err error
	out := capture(t, func() { err = Receipts(cub, []string{"api"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"api-live/app, revision 4 of 4", "Proposed by:    probe-agent"} {
		if !strings.Contains(out, want) {
			t.Errorf("bare app receipts missing %q:\n%s", want, out)
		}
	}
}
