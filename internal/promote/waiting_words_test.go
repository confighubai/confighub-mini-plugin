package promote

import (
	"strings"
	"testing"
)

// TestWaitingSaysEachChangeAsKeyOldNew is how cub mini waiting and cub mini
// approve show each line of the hub's preview, word for word.
func TestWaitingSaysEachChangeAsKeyOldNew(t *testing.T) {
	for line, want := range map[string]string{
		"app: GREETING=Hello → GREETING=howdy":                   "GREETING: Hello → howdy",
		"app: PORT=1 added":                                      "PORT: (not set) → 1",
		"app: TRACE=on removed":                                  "TRACE: on → (removed)",
		"app: APP_ENV=production stays, kept as this copy's own": "APP_ENV=production",
		"app: GREETING=Welcome stays, kept as this copy's own, not the howdy it proposes": "GREETING=Welcome (not the howdy this change proposes)",
		"app: Deployment/shop/spec.replicas 2 → 3":                                        "Deployment/shop/spec.replicas: 2 → 3",
		"config: rate_limit 100 → 200":                                                    "config: rate_limit: 100 → 200",
		"config: rate_limit = 250 → rate_limit = 300":                                     "config: rate_limit: 250 → 300",
		"config: rate_limit = 250 added":                                                  "config: rate_limit: (not set) → 250",
		"app: API_TOKEN changed; it is a credential, and its value is not shown":          "API_TOKEN changed; it is a credential, and its value is not shown",
		"nothing: it would change no value":                                               "no value would change",
	} {
		if got := plainLine(line); got != want {
			t.Errorf("plainLine(%q) = %q, want %q", line, got, want)
		}
	}
}

// TestWaitingSaysWhatProductionKeepsApart is the whole of what cub mini
// waiting says of an upload whose proposal production's own value overrides.
func TestWaitingSaysWhatProductionKeepsApart(t *testing.T) {
	w := waitingOrder{base: "greeter-base", name: "upload-1", description: "A warmer greeting", made: "just now", scope: []string{"greeter-live"},
		proposes: []string{"app: GREETING=Hello → GREETING=howdy"},
		changes:  [][]string{{"app: APP_ENV=production stays, kept as this copy's own", "app: GREETING=Welcome stays, kept as this copy's own"}}}
	want := "A change to production waits for your approval: A warmer greeting. It was made just now; its name is greeter-base/upload-1.\n" +
		"  It proposes for production, from the app's files:\n" +
		"    GREETING: Hello → howdy\n" +
		"  Production keeps its own value for these, so approving does not change them there:\n" +
		"    APP_ENV=production\n" +
		"    GREETING=Welcome (not the howdy this change proposes)\n" +
		"  To approve it, which puts it in production: cub mini approve greeter-base/upload-1\n" +
		"  To refuse it: cub mini refuse greeter-base/upload-1 --reason WHY\n"
	if got := capture(t, w.print); got != want {
		t.Errorf("waiting says\n%s\nnot\n%s", got, want)
	}
	if got, want := approveQuestion([]string{"greeter-live"}), "Approve it, and put it in production now? [y/N] "; got != want {
		t.Errorf("approve asks %q, not %q", got, want)
	}
	if got, want := waitingCount(3, 2), "3 proposed changes wait for your approval, making 2 different changes."; got != want {
		t.Errorf("waiting opens with %q, not %q", got, want)
	}
}

// TestApprovedChangeSaysWhereToReadItAndThatOwnValuesStayed is what an
// approval prints once production has the change, word for word.
func TestApprovedChangeSaysWhereToReadItAndThatOwnValuesStayed(t *testing.T) {
	out := capture(t, func() {
		printResults(Review{App: "greeter-base", ChangeOrder: "greeter-base/upload-1"}, []StageResult{{Space: "greeter-live", Promoted: true, Unpublished: true}}, true, true)
	})
	want := "greeter-live: updated\n" +
		"To see the approval and what was reviewed: cub mini receipts greeter-live\n" +
		"Done. Each copy kept its own values.\n"
	if out != want {
		t.Errorf("the approval ends\n%s\nnot\n%s", out, want)
	}
}

// An order that changes no value says so before what the copy keeps.
func TestWaitingSaysWhenApprovingChangesNoValue(t *testing.T) {
	w := waitingOrder{base: "greeter-base", name: "adopt", made: "just now", scope: []string{"greeter-live"},
		changes: [][]string{{"app: GREETING=Welcome stays, kept as this copy's own"}}}
	want := "A change to production waits for your approval. It was made just now; its name is greeter-base/adopt.\n" +
		"  Approving it changes no value in production; it only records your approval.\n" +
		"  Production keeps its own value for these, so approving does not change them there:\n" +
		"    GREETING=Welcome\n" +
		"  To approve it, which puts it in production: cub mini approve greeter-base/adopt\n" +
		"  To refuse it: cub mini refuse greeter-base/adopt --reason WHY\n"
	if got := capture(t, w.print); got != want {
		t.Errorf("waiting says\n%s\nnot\n%s", got, want)
	}
}

// TestRequireApprovalSaysWhoApprovesAndHow is what require-approval says of
// the copy it puts behind approval and of the copies that wait for nobody.
func TestRequireApprovalSaysWhoApprovesAndHow(t *testing.T) {
	if got, want := gatedSaid("greeter-live", []string{"admin@local.confighub.dev"}, "greeter-live-approval"), "Production (greeter-live) now changes only when admin@local.confighub.dev approves a proposed change to it. ConfigHub calls a proposed change a change order; the rule that it waits is workflows/greeter-live-approval."; got != want {
		t.Errorf("says %q, not %q", got, want)
	}
	if got, want := openSaid("greeter-staging", "greeter-staging"), "Staging (greeter-staging) needs no approval: a change to the shared settings can reach it at once, under workflows/greeter-staging."; got != want {
		t.Errorf("says %q, not %q", got, want)
	}
	want := "\nAfter someone, an agent or a person, changes the shared settings (greeter-base), a change order proposes the change for production:\n" +
		"  cub changeorder create --space greeter-base NAME --in-scope-space greeter-live --change-workflow workflows/greeter-live-approval --description WHY\n" +
		"To see what it would change there, and who must approve it:\n" +
		"  cub mini promote greeter-live --change-order greeter-base/NAME --dry-run\n" +
		"To approve it, which shows it first, records what you read, and puts it in production:\n" +
		"  cub mini approve greeter-base/NAME\n" +
		"To refuse it, with a reason the agent can read:\n" +
		"  cub mini refuse greeter-base/NAME --reason WHY\n"
	if got := approvalCommands("greeter-base", "greeter", "greeter-live-approval", "greeter-live"); got != want {
		t.Errorf("says\n%s\nnot\n%s", got, want)
	}
}

// TestReceiptSaysWhatWasReadAsWaitingShowedIt is the Read line of a receipt,
// from what an approval kept, word for word.
func TestReceiptSaysWhatWasReadAsWaitingShowedIt(t *testing.T) {
	read := "greeter-live: app: GREETING=Hello → GREETING=howdy; also app: APP_ENV=production stays, kept as this copy's own; also app: GREETING=Welcome stays, kept as this copy's own, not the howdy it proposes"
	want := "production (greeter-live): GREETING: Hello → howdy; its own values stayed: APP_ENV=production, GREETING=Welcome (not the howdy this change proposes)"
	if got := readSaid(read); got != want {
		t.Errorf("read says\n%s\nnot\n%s", got, want)
	}
	if got, want := againstSaid("greeter-live:app@6"), "read against revision 6 of greeter-live/app"; got != want {
		t.Errorf("read against says %q, not %q", got, want)
	}
}

// The line saying a copy now changes only on approval comes after the write
// that makes it so: a write the hub refuses is not announced as done.
func TestRequireApprovalDoesNotSayItWorkedWhenTheWriteIsRefused(t *testing.T) {
	c, _ := newFakeHub(t)
	t.Setenv("MINI_FAKE_REFUSE_COMPONENT", "1")
	var err error
	out := capture(t, func() { err = RequireApproval(c.Cub, []string{"api", "--variant", "live"}, false) })
	if err == nil {
		t.Fatalf("a refused write did not fail: %s", out)
	}
	if strings.Contains(out, "now changes only when") {
		t.Errorf("said it worked before the write was refused:\n%s", out)
	}
	t.Setenv("MINI_FAKE_REFUSE_COMPONENT", "")
	out = capture(t, func() { err = RequireApproval(c.Cub, []string{"api", "--variant", "live"}, false) })
	if err != nil || !strings.Contains(out, "now changes only when") {
		t.Errorf("a write that succeeded was not said: %v\n%s", err, out)
	}
}
