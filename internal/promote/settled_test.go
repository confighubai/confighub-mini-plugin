package promote

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
)

// The hub's answer for a change order a later promotion already took to the
// variant, in its own words: promote says what happened, not that the key
// cannot write.
func TestAChangeOrderAlreadyPromotedIsSaidSo(t *testing.T) {
	// As the hub wrote it, promoting a change order another's promotion overtook.
	msg := "unit api-live/api: change order raise-timeout-60 starts at revision 3 of api-base/api, but its link upgrade-api has already merged as far as revision 4; " +
		"revision 4 of api-base/api is already in this unit: 4 (Invoke) \"anabot: more logs for the launch| Functions: set-string-path\". " +
		"The change order cannot be promoted into a unit that has taken revisions after its start; restore the unit to before them, or promote a change order that starts where this unit is"
	answer, _ := json.Marshal(map[string]any{"Spaces": []any{map[string]any{"SpaceSlug": "api-live", "Units": []any{
		map[string]any{"Slug": "api", "Error": map[string]any{"Message": msg}}}}}})
	_, err := decodePreview("api-live", answer)
	if err == nil {
		t.Fatal("no error")
	}
	got := err.Error()
	for _, want := range []string{
		"change order raise-timeout-60 cannot be promoted to api-live: api-live/api has already taken revisions of api-base/api that it holds, with a later promotion",
		`cub changeorder update raise-timeout-60 --space api-base --aborted-reason "Already on api-live"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "with this key") {
		t.Errorf("said to be the key's fault: %q", got)
	}

	// ConfigHub v0.11.24+ succeeds the dry-run promote with empty Diff and
	// MergeSelections carrying no Taken/AlreadyHere/DeclinedHeld/SkipsOverridden.
	v24Preview := []byte(`{"DryRun":true,"ChangeOrderID":"co-1","Spaces":[{"SpaceSlug":"api-live","UpstreamSpaceSlug":"api-base","Action":"Promote","Units":[{"Slug":"api","Action":"Upgrade","Diff":{"Resources":[]},"MergeSelections":[{"LinkID":"l-1"}]}]}]}`)
	sp, up, unit, ok := alreadyMergedOrder(v24Preview)
	if !ok || sp != "api-live" || up != "api-base" || unit != "api" {
		t.Errorf("alreadyMergedOrder(v24Preview) = (%q, %q, %q, %v), want api-live/api-base/api/true", sp, up, unit, ok)
	}

	w := waitingOrder{base: "api-base", name: "raise-timeout-60", scope: []string{"api-live"}, changes: [][]string{{alreadyThere}}}
	out := capture(t, w.print)
	if !strings.Contains(out, "  Nothing is left to approve: production has this change already, from a later change.\n") || strings.Contains(out, "cub variant approve") {
		t.Errorf("a settled order:\n%s", out)
	}
	var b bytes.Buffer
	writeCommands(&b, [][]waitingOrder{{w}})
	if strings.Contains(b.String(), "cub variant approve") || !strings.Contains(b.String(), "cannot be promoted as it is") {
		t.Errorf("a settled order written to be approved:\n%s", b.String())
	}
}

// Overtaken in part: what is left is named, with the order that would take it.
func TestAChangeOrderOvertakenInPartSaysWhatIsLeft(t *testing.T) {
	w := waitingOrder{base: "api-base", name: "launch-capacity", scope: []string{"api-live"}, changes: [][]string{{leftPrefix + "config: rate_limit 100 → 200"}}}
	out := capture(t, w.print)
	for _, want := range []string{
		"  It cannot be applied as it is: a later change already took some or all of it to production. What the shared settings (api-base) have now and production does not:\n",
		"    config: rate_limit: 100 → 200\n",
		"  To apply that, make a new change that starts where production is, then close this one:\n",
		"cub changeorder create --space api-base launch-capacity-rest --in-scope-space api-live --change-workflow workflows/api-live-approval",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "cub variant approve") {
		t.Errorf("offered to approve as it is:\n%s", out)
	}
}

func capture(t *testing.T, f func()) string {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	f()
	w.Close()
	os.Stdout = old
	b, _ := io.ReadAll(r)
	return string(b)
}

// What an order would change is shown, and kept with an approval, with no
// credential's value in it, in either form the hub gives it.
func TestWaitingShowsNoCredential(t *testing.T) {
	for _, l := range []string{
		"app: API_TOKEN=tok-original-0000 → API_TOKEN=tok-rotated-1111",
		"app: DATABASE_URL=postgres://u:hunter2@db/shop → DATABASE_URL=postgres://u:n3w-pass@db/shop",
		"config: password = old-secret → password = new-secret",
		"app: API_TOKEN tok-original-0000 → tok-rotated-1111",
		leftPrefix + "app: API_TOKEN=tok-original-0000 → API_TOKEN=tok-rotated-1111",
	} {
		got := maskedLine(l)
		for _, secret := range []string{"tok-original-0000", "tok-rotated-1111", "hunter2", "n3w-pass", "old-secret", "new-secret"} {
			if strings.Contains(got, secret) {
				t.Errorf("%q shows %s: %q", l, secret, got)
			}
		}
		if !strings.Contains(got, "is a credential, and its value is not shown") {
			t.Errorf("%q: %q", l, got)
		}
	}
	if got := maskedLine("app: LOG_LEVEL=info → LOG_LEVEL=warn"); got != "app: LOG_LEVEL=info → LOG_LEVEL=warn" {
		t.Errorf("an ordinary value masked: %q", got)
	}
}
