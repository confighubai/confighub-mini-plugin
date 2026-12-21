package promote

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// invokeHub is a fake hub that holds what an agent using plain cub left as a
// proposal for production only: an order of type Invoke in the base's Space,
// under the file-review workflow, whose draft stage has run in
// api-file-proposals and whose live stage waits for the owner. The answers
// are the hub's own, as ConfigHub v0.10.7 gave them. approve is what the hub
// says to an approval in the draft copy: "ok", or "refused" for a key the
// workflow does not name; "unread" is a hub that cannot say what the order's
// function did where it ran; "not-run" is the same order before its draft
// stage has run.
func invokeHub(t *testing.T, approve string) (cub, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "cub.log")
	files := map[string]string{
		"orders": `[{"ChangeOrder":{"ChangeOrderID":"order-1","Slug":"live-debug","SpaceSlug":"api-base","State":"InProgress","Stage":"file-draft","UpdateType":"Invoke",
			"Description":"Debug logging to diagnose production","StartTagID":"start-tag","EndTagID":"end-tag","InScopeSpaceIDs":["draft-id","live-id"],
			"Promotions":[{"Stage":"file-draft","SpaceIDs":["draft-id"]}]}}]`,
		"spaces": `[{"Space":{"SpaceID":"base-id","Slug":"api-base"}},{"Space":{"SpaceID":"draft-id","Slug":"api-file-proposals"}},{"Space":{"SpaceID":"live-id","Slug":"api-live"}}]`,
		// The draft stage has run: promoting it again changes nothing.
		"preview-draft": `{"DryRun":true,"ChangeOrderID":"order-1","Stages":[{"Name":"file-draft"}],"Spaces":[{"SpaceID":"draft-id","SpaceSlug":"api-file-proposals","Stage":"file-draft","Action":"Unchanged"}]}`,
		// The live stage waits, and the hub names the copy whose revision
		// needs the approval: the draft copy, not the order's own Space.
		"preview-live": `{"DryRun":true,"ChangeOrderID":"order-1","Stages":[{"Name":"live","PreviousStage":"file-draft","Gates":[
			{"Prerequisite":"Promoted","SpaceSlug":"api-file-proposals","Satisfied":true},
			{"Prerequisite":"approval","SpaceSlug":"api-file-proposals","Satisfied":false,"Reason":"AttestationsMissing",
			 "Message":"unable to promote to stage 'live', Variant 'api-file-proposals': requires approval: 1 Approval attestation(s) from eligible attesters; app revision 3 has 0 of 1",
			 "Attestation":{"Type":"Approval","Required":1,"Counted":0,"Unsatisfied":[{"UnitSlug":"app","RevisionNum":3}]}}]}],
			"Error":{"Message":"the gates of stage live do not hold","Type":"Conflict","Status":409}}`,
		"live-data": "PORT=8080\nLOG_LEVEL=info\nREPLICAS=2\nLIMIT=120\n",
		// What the order's function did where it ran, and the draft copy
		// beside production.
		"diff-draft": " 1:   PORT=8080\n 2: -LOG_LEVEL=info\n 2: +LOG_LEVEL=debug\n 3:   REPLICAS=2\n 4:   LIMIT=120\n",
		"diff-live":  " 1:   PORT=8080\n 2: -LOG_LEVEL=info\n 2: +LOG_LEVEL=debug\n 3:   REPLICAS=2\n 4:   LIMIT=120\n",
		// Revision 3 of the base is another change altogether.
		"diff-base": " 1:   PORT=8080\n 2:   LOG_LEVEL=info\n 3: -REPLICAS=2\n 3: +REPLICAS=3\n 4: -LIMIT=120\n",
		"sources":   `[{"PathMutationMap":{"LIMIT":{"Protected":true},"LOG_LEVEL":{"Protected":false}}}]`,
	}
	if approve == "not-run" {
		files["orders"] = `[{"ChangeOrder":{"ChangeOrderID":"order-1","Slug":"live-debug","SpaceSlug":"api-base","State":"New","UpdateType":"Invoke",
			"Description":"Debug logging to diagnose production","StartTagID":"start-tag","EndTagID":"end-tag","InScopeSpaceIDs":["draft-id","live-id"]}}]`
		files["preview-draft"] = `{"DryRun":true,"ChangeOrderID":"order-1","Stages":[{"Name":"file-draft"}],"Spaces":[{"SpaceSlug":"api-file-proposals","Stage":"file-draft","Action":"Promote",
			"Units":[{"Action":"Invoke","Slug":"app","Diff":{"Resources":[{"Resource":{"ResourceNameWithoutScope":"app","ResourceType":"NoSchema"},"Changes":[{"DisplayPath":"LOG_LEVEL","ChangeType":"Update","FromValue":"info","ToValue":"debug"}]}]}}]}]}`
		files["preview-live"] = `{"DryRun":true,"ChangeOrderID":"order-1","Stages":[{"Name":"live","PreviousStage":"file-draft","Gates":[
			{"Prerequisite":"Promoted","SpaceSlug":"api-file-proposals","Satisfied":false,"Reason":"NotPromoted","Message":"unable to promote to stage 'live', Variant 'api-file-proposals' has not taken change order 'live-debug'"}]}],
			"Error":{"Message":"the gates of stage live do not hold","Type":"Conflict","Status":409}}`
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	approval := `echo "Recorded pass Approval attestation a-1 in api-file-proposals, covering 1 revision(s)"`
	// In the order's own Space no revision carries the order, so the hub
	// records nothing there, and says so without failing.
	inBase := `echo "Nothing to record in api-base: no unit has the selected revision"`
	if approve == "refused" {
		approval = `echo "Failed to approve in api-file-proposals: permission denied" >&2; echo "Failed: approval failed in 1 space(s): api-file-proposals" >&2; exit 1`
		inBase = `echo "Failed to approve in api-base: permission denied" >&2; echo "Failed: approval failed in 1 space(s): api-base" >&2; exit 1`
	}
	didInDraft := `cat $d/diff-draft`
	if approve == "unread" {
		didInDraft = `echo "Failed: revision not found" >&2; exit 1`
	}
	script := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %[1]q
d=%[2]q
case "$*" in
  *"api POST promote"*) body=$(cat)
    case "$body" in
      *"'api-live'"*) cat $d/preview-live; echo "Failed: POST promote: 409 Conflict" >&2; exit 1;;
      *) cat $d/preview-draft;;
    esac;;
  *"changeorder list"*) cat $d/orders;;
  *"space list"*) cat $d/spaces;;
  *"unit list --space * --where"*) echo "[]";;
  *"unit list --space api-live"*) echo '[{"Unit":{"Slug":"app","HeadRevisionNum":3}}]';;
  *"unit list --space api-file-proposals"*) echo '[{"Unit":{"Slug":"app","HeadRevisionNum":3}}]';;
  *"unit data --space api-live app"*) cat $d/live-data;;
  *"revision list app --space api-file-proposals --tag start-tag"*) echo '[{"Revision":{"RevisionNum":2}}]';;
  *"unit diff --space api-file-proposals app --from 2 --to 3"*) %[5]s;;
  *"unit diff --space api-live app --with-unit api-file-proposals/app --to 3"*) cat $d/diff-live;;
  *"unit diff --space api-live app --with-unit api-base/app --to 3"*) cat $d/diff-base;;
  *"unit mutation-sources app --space api-live"*) cat $d/sources;;
  *"attestation list"*) echo "[]";;
  *"variant approve api-file-proposals --change-order api-base/live-debug"*) %[3]s;;
  *"variant approve api-base --change-order api-base/live-debug"*) %[4]s;;
  *) echo "no answer for: $*" >&2; exit 1;;
esac
`, log, dir, approval, inBase, didInDraft)
	cub = filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	return cub, log
}

// cub mini waiting says what a valid order of type Invoke, made in the base's
// Space with plain cub, would change on production: the value its function
// set where its draft stage ran. It said "it would change no value" of the
// draft copy, and of production nothing, or revision 3 of the base, which is
// another change.
func TestWaitingShowsWhatAnInvokeOrderMadeInTheBaseWouldChange(t *testing.T) {
	cub, _ := invokeHub(t, "ok")
	var err error
	out := capture(t, func() { err = Waiting(cub, nil) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("$ cub mini waiting\n%s", out)
	for _, want := range []string{
		"A change to production waits for your approval: Debug logging to diagnose production. Its name is api-base/live-debug.\n",
		"  Approving it changes production:\n    LOG_LEVEL: info → debug\n",
		"  To approve it, which puts it in production: cub mini approve api-base/live-debug\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("cub mini waiting does not say %q:\n%s", want, out)
		}
	}
	for _, wrong := range []string{"it would change no value", "REPLICAS", "LIMIT", "change on api-file-proposals", "for api-file-proposals"} {
		if strings.Contains(out, wrong) {
			t.Errorf("cub mini waiting says %q of an order that sets LOG_LEVEL for production:\n%s", wrong, out)
		}
	}
	// The script of commands approves it the same way, in one command that
	// does both halves.
	out = capture(t, func() { err = Waiting(cub, []string{"--commands"}) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("$ cub mini waiting --commands\n%s", out)
	if !strings.Contains(out, "#   app: LOG_LEVEL=info → LOG_LEVEL=debug") || strings.Contains(out, "cub variant approve api-base ") || strings.Contains(out, "cub mini promote api-file-proposals") {
		t.Errorf("the commands approve it in the wrong Space, or promote its draft:\n%s", out)
	}
}

// cub mini approve records the approval in the copy the order's draft stage
// ran in, where the hub's gate reads it, and promotes to production only. It
// recorded the approval in the order's own Space, where no revision carries
// the order, and then tried to promote the draft copy.
func TestApproveRecordsAnInvokeOrdersApprovalWhereItsDraftStageRan(t *testing.T) {
	cub, log := invokeHub(t, "ok")
	var err error
	out := capture(t, func() { err = Approve(cub, []string{"api-base/live-debug", "--yes", "--note", "Read it"}) })
	calls := logOf(t, log)
	t.Logf("$ cub mini approve api-base/live-debug --yes --note \"Read it\"\n%scub mini: %v", out, err)
	if !strings.Contains(calls, "variant approve api-file-proposals --change-order api-base/live-debug --note Read it") {
		t.Errorf("the approval was not recorded in api-file-proposals, where the draft stage ran:\n%s", calls)
	}
	if strings.Contains(calls, "variant approve api-base ") {
		t.Errorf("an approval was recorded in api-base, where the hub does not read it:\n%s", calls)
	}
	if !strings.Contains(calls, "--claim confighub.com/read=api-live: app: LOG_LEVEL=info → LOG_LEVEL=debug") {
		t.Errorf("the approval does not keep what was read:\n%s", calls)
	}
	if !strings.Contains(out, "Approved api-base/live-debug") || !strings.Contains(out, "api-file-proposals") {
		t.Errorf("it does not say where the approval was recorded:\n%s", out)
	}
	// The fake hub answers nothing about a promotion, so that fails here; the
	// check against a real hub carries it through. What matters is which
	// Space it tried: production, and never the draft copy again.
	if err == nil || !strings.Contains(err.Error(), "approved, but api-live did not take the change") || strings.Contains(err.Error(), "api-file-proposals:") {
		t.Errorf("after the approval it did not go on to promote api-live alone: %v", err)
	}
}

// An agent's key is still refused: the hub's workflow names who may approve,
// and cub mini approve neither approves nor promotes when the hub says no.
func TestApproveOfAnInvokeOrderIsRefusedForAKeyTheWorkflowDoesNotName(t *testing.T) {
	cub, log := invokeHub(t, "refused")
	t.Setenv("CUB_CONTEXT", "probe-agent")
	var err error
	out := capture(t, func() { err = Approve(cub, []string{"api-base/live-debug", "--yes"}) })
	t.Logf("agent$ cub mini approve api-base/live-debug --yes\n%scub mini: %v", out, err)
	if err == nil || err.Error() != "ConfigHub did not take your approval: only a person named as an approver for production can approve this change, and probe-agent is not one. Nothing was changed" {
		t.Fatalf("an agent's key was not refused in plain words: %v\n%s", err, out)
	}
	if strings.Contains(out, "Approved") {
		t.Errorf("it said approved:\n%s", out)
	}
	calls := logOf(t, log)
	if !strings.Contains(calls, "variant approve api-file-proposals") {
		t.Errorf("the refusal did not come from the hub, in the copy the approval belongs in:\n%s", calls)
	}
	if strings.Contains(calls, "variant promote") || strings.Contains(calls, "space get") {
		t.Errorf("a promotion was begun after the refusal:\n%s", calls)
	}
	if n := strings.Count(calls, "api POST promote"); n != 1 {
		t.Errorf("%d promote calls, where only the preview for production is expected:\n%s", n, calls)
	}
}

// A promotion refused for want of an approval names the order by the Space it
// is in, so the command it prints finds it. For an order made in the base
// whose approval is wanted in the draft copy it printed "cub mini approve
// api-file-proposals/live-debug", which names no order.
func TestARefusedPromotionNamesAnInvokeOrderByItsOwnSpace(t *testing.T) {
	co, err := decodeOrder(map[string]any{"ChangeOrderID": "order-1", "Slug": "live-debug", "SpaceSlug": "api-base"})
	if err != nil {
		t.Fatal(err)
	}
	answer := []byte(`{"DryRun":true,"Stages":[{"Name":"live","Gates":[{"Prerequisite":"approval","SpaceSlug":"api-file-proposals","Satisfied":false,
		"Message":"unable to promote to stage 'live', Variant 'api-file-proposals': requires approval: 1 Approval attestation(s) from eligible attesters; app revision 3 has 0 of 1",
		"Attestation":{"Unsatisfied":[{"UnitSlug":"app","RevisionNum":3}]}}]}]}`)
	got := refusal(answer, co, "api-live")
	if !strings.Contains(got, "cub mini approve api-base/live-debug") || strings.Contains(got, "cub mini approve api-file-proposals/live-debug") {
		t.Errorf("the order is not named by its own Space:\n%s", got)
	}
	// What it changes is still read from the copy the hub's gate names.
	if !strings.Contains(got, "cub unit diff --space api-live app --with-unit api-file-proposals/app --to 3") {
		t.Errorf("the diff is not read from the draft copy:\n%s", got)
	}
}

// An order whose change the hub cannot say is shown as unread, and is not
// approved: cub mini approve keeps what was read with the approval, and
// nothing was read. Revision 3 of the base is never shown in its place.
func TestAnInvokeOrderThatCannotBeReadIsSaidSoAndNotApproved(t *testing.T) {
	cub, log := invokeHub(t, "unread")
	var err error
	out := capture(t, func() { err = Waiting(cub, nil) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("$ cub mini waiting\n%s", out)
	if !strings.Contains(out, "  ConfigHub could not read what it would change in production. To see what it runs: cub changeorder get live-debug --space api-base -o json\n") || strings.Contains(out, "REPLICAS") || strings.Contains(out, "To approve it, which puts it in production: cub mini approve") ||
		!strings.Contains(out, "cub variant approve api-file-proposals --change-order api-base/live-debug --note WHY, then cub mini promote api-live --change-order api-base/live-debug") {
		t.Errorf("an order that could not be read is not said to be:\n%s", out)
	}
	out = capture(t, func() { err = Approve(cub, []string{"api-base/live-debug", "--yes"}) })
	t.Logf("$ cub mini approve api-base/live-debug --yes\n%scub mini: %v", out, err)
	if err == nil || !strings.Contains(err.Error(), "could not be read from the hub") || !strings.Contains(err.Error(), "Nothing was approved or promoted") {
		t.Errorf("an order that could not be read was not refused: %v", err)
	}
	if calls := logOf(t, log); strings.Contains(calls, "variant approve") {
		t.Errorf("an order nobody could read was approved:\n%s", calls)
	}
}

// The script of commands approves a file proposal, which cub mini upload
// makes in a Space of its own, with cub mini approve. It wrote cub variant
// approve and then cub mini promote, which looks for the order in the base,
// so the script approved the order and promoted nothing: "change order not
// found in space".
func TestCommandsApproveAFileProposalWithCubMini(t *testing.T) {
	w := waitingOrder{
		base: "api-file-proposals", name: "file-1", description: "More for batch traffic",
		fileOrder: map[string]any{"UpdateType": "Invoke"},
		scope:     []string{"api-live", "api-file-proposals"},
		changes:   [][]string{{"app: LIMIT=120 → LIMIT=240"}, {"nothing: it would change no value"}},
		heads:     []string{"api-live:app@3", "api-file-proposals:app@3"},
	}
	var b strings.Builder
	writeCommands(&b, [][]waitingOrder{{w}})
	out := b.String()
	t.Logf("$ cub mini waiting --commands\n%s", out)
	if !strings.Contains(out, "cub mini approve api-file-proposals/file-1 --yes --note \"$NOTE\"\n") {
		t.Errorf("a file proposal is not approved with cub mini approve:\n%s", out)
	}
	if strings.Contains(out, "cub mini promote") || strings.Contains(out, "cub variant approve") {
		t.Errorf("the script promotes a file proposal with cub mini promote, which does not find it:\n%s", out)
	}
	if !strings.Contains(out, "# 1 change order, on api-live:\n#   app: LIMIT=120 → LIMIT=240\n") || strings.Contains(out, "it would change no value") {
		t.Errorf("the script shows the draft as a place the order changes:\n%s", out)
	}
}

// An order whose draft stage has not run has nothing to approve yet: the
// approval is of the revision that stage makes. cub mini waiting says so,
// with the command that runs the stage, and cub mini approve approves
// nothing. It recorded an approval in the base, where none counts, and said
// "Approved".
func TestAnInvokeOrderWhoseFirstStageHasNotRunIsNotApproved(t *testing.T) {
	cub, log := invokeHub(t, "not-run")
	var err error
	out := capture(t, func() { err = Waiting(cub, nil) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("$ cub mini waiting\n%s", out)
	for _, want := range []string{
		"A change to api-file-proposals and production waits for your approval: Debug logging to diagnose production. Its name is api-base/live-debug.\n",
		"  Approving it changes api-file-proposals:\n    LOG_LEVEL: info → debug\n",
		"  It has to run on api-file-proposals before production can take it, so there is nothing to approve yet.\n",
		"cub variant promote api-file-proposals --change-order api-base/live-debug",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("cub mini waiting does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "To approve it") || strings.Contains(out, "cub variant approve") {
		t.Errorf("an order with nothing to approve yet is offered for approval:\n%s", out)
	}
	out = capture(t, func() { err = Approve(cub, []string{"api-base/live-debug", "--yes"}) })
	t.Logf("$ cub mini approve api-base/live-debug --yes\n%scub mini: %v", out, err)
	if err == nil || !strings.Contains(err.Error(), "has not run on api-file-proposals yet") || !strings.Contains(err.Error(), "cub variant promote api-file-proposals --change-order api-base/live-debug") || !strings.Contains(err.Error(), "Nothing was approved or promoted") {
		t.Errorf("an order whose first stage has not run was not refused with the command that runs it: %v", err)
	}
	if calls := logOf(t, log); strings.Contains(calls, "variant approve") || strings.Contains(out, "Approved") {
		t.Errorf("an approval was recorded for an order with nothing to approve:\n%s", calls)
	}
}
