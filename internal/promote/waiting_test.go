package promote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCoveredRevisionsAreReadFromTheGates(t *testing.T) {
	answer := []byte(`{"DryRun":true,"Stages":[{"Name":"live","Gates":[{"Satisfied":true},{"Satisfied":false,"Attestation":{"Unsatisfied":[{"UnitSlug":"api","RevisionNum":3},{"UnitSlug":"config","RevisionNum":5},{"UnitSlug":"api","RevisionNum":3}]}}]}],"Error":{}}
Failed: POST promote: 409 Conflict`)
	got := coveredRevisions(answer)
	want := []unitRevision{{"api", 3, ""}, {"config", 5, ""}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// The hub names the Space each revision is in: the order's own, or the
	// copy an earlier stage ran in, which is where an approval is read.
	named := coveredRevisions([]byte(`{"Stages":[{"Name":"live","Gates":[{"SpaceSlug":"api-file-proposals","Satisfied":false,"Attestation":{"Unsatisfied":[{"UnitSlug":"app","RevisionNum":3}]}}]}]}`))
	if !reflect.DeepEqual(named, []unitRevision{{"app", 3, "api-file-proposals"}}) {
		t.Errorf("the gate's Space was not read: %v", named)
	}
}

func TestADiffReadsAsOneLineAValue(t *testing.T) {
	out := []byte("\x1b[94m1: \x1b[0m  A=1\n\x1b[94m2: \x1b[0m\x1b[31m-B=1\x1b[0m\n\x1b[94m2: \x1b[0m\x1b[32m+B=3\x1b[0m\n3: +C=4\n4: -D=5\n5:   configHub.configName=api\n6: +configHub.x=y\n7:         - name: api\n")
	got := diffLines("api", out)
	want := []string{"api: B=1 → B=3", "api: C=4 added", "api: D=5 removed"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestASettingIsPairedByItsKey(t *testing.T) {
	out := []byte("1:   PORT=80\n3: -REPLICAS=0\n4: -RELEASE=none\n3: +REPLICAS=2\n4: +RELEASE=notes-1.1.0\n5: +PUBLIC=false\n")
	got := diffLines("app", out)
	want := []string{"app: REPLICAS=0 → REPLICAS=2", "app: RELEASE=none → RELEASE=notes-1.1.0", "app: PUBLIC=false added"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestOrdersMakingTheSameChangeArePutTogether(t *testing.T) {
	order := func(n string, change ...string) waitingOrder {
		return waitingOrder{base: "app-" + n + "-base", name: "proposal-r" + n, scope: []string{"app-" + n + "-live"}, changes: [][]string{change}}
	}
	same := []string{"app: REPLICAS=0 → REPLICAS=2"}
	waiting := []waitingOrder{
		order("1", "app: REPLICAS=0 → REPLICAS=3"),
		order("2", same...),
		order("3", same...),
		order("4"),
		order("5"),
		order("6", same...),
	}
	var got [][]string
	for _, g := range sameChange(waiting) {
		var names []string
		for _, w := range g {
			names = append(names, w.name)
		}
		got = append(got, names)
	}
	// What the hub could not say for 4 and 5 is not taken as the same change.
	want := [][]string{{"proposal-r2", "proposal-r3", "proposal-r6"}, {"proposal-r1"}, {"proposal-r4"}, {"proposal-r5"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCommandsComeAGroupToABlock(t *testing.T) {
	order := func(n string, change ...string) waitingOrder {
		return waitingOrder{base: "app-" + n + "-base", name: "proposal-r" + n, scope: []string{"app-" + n + "-live"}, changes: [][]string{change}}
	}
	var out bytes.Buffer
	writeCommands(&out, sameChange([]waitingOrder{order("1", "app: REPLICAS=0 → REPLICAS=2"), order("2", "app: REPLICAS=0 → REPLICAS=2"), order("3")}))
	got := out.String()
	for _, want := range []string{
		"# 2 change orders, on live:\n#   app: REPLICAS=0 → REPLICAS=2\n" +
			"cub variant approve app-1-base --change-order app-1-base/proposal-r1 --note \"$NOTE\" --claim 'confighub.com/change-order=app-1-base/proposal-r1' --claim 'confighub.com/read=app-1-live: app: REPLICAS=0 → REPLICAS=2' && cub mini promote app-1-live --change-order app-1-base/proposal-r1\n" +
			"cub variant approve app-2-base --change-order app-2-base/proposal-r2 --note \"$NOTE\" --claim 'confighub.com/change-order=app-2-base/proposal-r2' --claim 'confighub.com/read=app-2-live: app: REPLICAS=0 → REPLICAS=2' && cub mini promote app-2-live --change-order app-2-base/proposal-r2\n",
		"# 1 change order, on live:\n#   what it would change could not be read",
		": \"${NOTE:?",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestUnitsTheRulesStopAreGroupedByRule(t *testing.T) {
	unit := func(space, slug string, rules ...string) map[string]any {
		gates := map[string]any{}
		for _, r := range rules {
			gates[r] = true
		}
		return map[string]any{"Space": map[string]any{"Slug": space}, "Unit": map[string]any{"Slug": slug, "ValidationErrors": gates}}
	}
	got := stoppedBy([]map[string]any{
		unit("app-2-live", "app", "pattern-web/release-not-withdrawn/vet-cel"),
		unit("app-2-base", "app", "pattern-web/release-not-withdrawn/vet-cel", "pattern-web/replicas-limit/vet-cel"),
		unit("shop-live", "config", "pattern-web/replicas-limit/vet-cel"),
	})
	want := map[string][]string{
		"pattern-web/release-not-withdrawn/vet-cel": {"app-2-base", "app-2-live"},
		"pattern-web/replicas-limit/vet-cel":        {"app-2-base", "shop-live/config"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	var b bytes.Buffer
	printRules(&b, []string{"app-1-live"}, got)
	for _, line := range []string{
		"1 Space has not read a rule added or taken away since, and is still judged by the rules as they were:",
		"  app-1-live\n",
		"--refresh-triggers",
		"  pattern-web/release-not-withdrawn/vet-cel, on 2 variants: app-2-base, app-2-live\n",
		"policy-exception annotation",
	} {
		if !strings.Contains(b.String(), line) {
			t.Errorf("missing %q in:\n%s", line, b.String())
		}
	}
	b.Reset()
	var many []string
	for i := 1; i <= 14; i++ {
		many = append(many, fmt.Sprintf("s%02d", i))
	}
	printRules(&b, many, nil)
	if !strings.Contains(b.String(), "s12, and 2 more\n") || strings.Contains(b.String(), "s13") {
		t.Errorf("a long list is not cut short: %q", b.String())
	}
	b.Reset()
	printRules(&b, nil, nil)
	if b.Len() != 0 {
		t.Errorf("nothing to say, but said %q", b.String())
	}
}

func TestARuleSetIsTheSameInAnyOrder(t *testing.T) {
	if !sameSet([]string{"a", "b"}, []string{"b", "a"}) || sameSet([]string{"a", "b"}, []string{"a"}) || sameSet([]string{"a", "c"}, []string{"a", "b"}) {
		t.Error("sameSet compares the wrong way")
	}
}

func TestAnApprovalKeepsWhatWasRead(t *testing.T) {
	w := waitingOrder{base: "app-1-base", name: "pattern-2", scope: []string{"app-1-live"},
		changes: [][]string{{"app: LOG_LEVEL=info → LOG_LEVEL=warn", "app: HEALTH_PATH=/healthz added"}},
		heads:   []string{"app-1-live:app@4"}}
	line := approveLine(w, "WHY")
	for _, want := range []string{
		"cub variant approve app-1-base --change-order app-1-base/pattern-2 --note WHY",
		"--claim 'confighub.com/change-order=app-1-base/pattern-2'",
		"--claim 'confighub.com/read=app-1-live: app: LOG_LEVEL=info → LOG_LEVEL=warn; app: HEALTH_PATH=/healthz added'",
		"--claim 'confighub.com/read-against=app-1-live:app@4'",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("the approval line has no %q:\n%s", want, line)
		}
	}
	if got := shellQuote("it's"); got != `'it'\''s'` {
		t.Errorf("quoted: %s", got)
	}
}

func TestAPromotionAfterTheSpaceChangedIsReadAgain(t *testing.T) {
	now := map[string]string{"app-1-live": "app-1-live:app@4", "app-2-live": "app-2-live:app@9"}
	at := func(space string) string { return now[space] }
	if why := changedSince("app-1-live:app@4;app-2-live:app@9", at); why != "" {
		t.Errorf("nothing changed, and it said: %s", why)
	}
	if why := changedSince("app-1-live:app@3;app-2-live:app@9", at); !strings.HasPrefix(why, "app-1-live changed after this was read") {
		t.Errorf("app-1-live changed, and it said: %q", why)
	}
	if why := changedSince("", at); why != "" {
		t.Errorf("an approval that says nothing of what was read is not refused: %s", why)
	}
}

func TestTheNewestApprovalOfTheOrderSaysWhatWasRead(t *testing.T) {
	var found []map[string]any
	if err := json.Unmarshal([]byte(`[
	  {"Type": "Approval", "CreatedAt": "2026-11-04T09:00:00Z", "Claims": {"confighub.com/change-order": "shop-base/proposal-b", "confighub.com/read-against": "shop-live:app@4"}},
	  {"Type": "Approval", "CreatedAt": "2026-11-04T10:00:00Z", "Claims": {"confighub.com/change-order": "shop-base/proposal-b", "confighub.com/read-against": "shop-live:app@6"}},
	  {"Type": "Approval", "CreatedAt": "2026-11-04T11:00:00Z", "Claims": {"confighub.com/change-order": "shop-base/proposal-a", "confighub.com/read-against": "shop-live:app@9"}},
	  {"Type": "SandboxTried", "CreatedAt": "2026-11-04T12:00:00Z", "Claims": {"confighub.com/change-order": "shop-base/proposal-b", "confighub.com/read-against": "shop-live:app@1"}},
	  {"Attestation": {"Type": "Approval", "CreatedAt": "2026-11-04T08:00:00Z", "Claims": {"confighub.com/change-order": "shop-base/proposal-b", "confighub.com/read-against": "shop-live:app@2"}}}
	]`), &found); err != nil {
		t.Fatal(err)
	}
	if got := readAgainst(found, "shop-base", "proposal-b"); got != "shop-live:app@6" {
		t.Errorf("got %q, want the newest approval of proposal-b", got)
	}
	if got := readAgainst(found, "shop-base", "proposal-c"); got != "" {
		t.Errorf("an order with no approval that says what was read: got %q", got)
	}
}

func TestAValueTheCopyKeepsIsShownAsStaying(t *testing.T) {
	lines := []string{"app: LOG_LEVEL=info → LOG_LEVEL=error", "app: REPLICAS=1 → REPLICAS=2", "app: HEALTH_PATH=/healthz added"}
	got := kept(lines, "app", map[string]bool{"REPLICAS": true})
	want := []string{"app: LOG_LEVEL=info → LOG_LEVEL=error", "app: REPLICAS=1 stays, kept as this copy's own", "app: HEALTH_PATH=/healthz added"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if got := kept(lines, "app", nil); !reflect.DeepEqual(got, lines) {
		t.Errorf("with nothing kept, the lines change: %q", got)
	}
}

func TestTheRulesAreNamedAsTheyFound(t *testing.T) {
	var found map[string]any
	_ = json.Unmarshal([]byte(`{"pattern-web/not-public/vet-cel": true, "pattern-web/replicas-limit/vet-cel": false, "pattern-web/log-level/vet-cel": true}`), &found)
	if got, want := rulesFound(found), "broken when it was made: replicas-limit; passed: log-level, not-public"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := rulesFound(nil); got != "none judged it" {
		t.Errorf("with no rules: %q", got)
	}
	if got := when("2026-11-04T10:27:03.247361Z"); got != "2026-11-04 10:27:03 UTC" {
		t.Errorf("when: %q", got)
	}
}

// A need order is taken by cub mini approve, which writes the provider's
// values into the copy, never by a promotion from the base.
func TestWaitingCommandsApproveANeedOrderWithCubMini(t *testing.T) {
	w := waitingOrder{base: "notes-base", name: "need-postgres-x", scope: []string{"notes-live"},
		proposes: []string{"app: DATABASE_URL=postgres://notes@db.example.net:5432/notes added"},
		changes:  [][]string{{"app: DATABASE_URL=postgres://notes@db.example.net:5432/notes added"}},
		need:     needOrder{kind: "postgres", copy: "notes-live", provider: "pg-live"}}
	var out bytes.Buffer
	writeCommands(&out, [][]waitingOrder{{w}})
	got := out.String()
	if !strings.Contains(got, `cub mini approve notes-base/need-postgres-x --yes --note "$NOTE"`) || strings.Contains(got, "cub mini promote") {
		t.Errorf("got:\n%s", got)
	}
}

// A file proposal runs first in its own Space, which already holds what it
// sets by the time the owner reads it. The owner is shown what it changes on
// live, and the approval keeps that: not the draft's "nothing", which the
// receipt would then show beside what was read.
func TestAFileProposalsApprovalKeepsWhatItChangesOnLive(t *testing.T) {
	w := waitingOrder{base: "api-file-proposals", name: "file-1", scope: []string{"api-file-proposals", "api-live"},
		fileOrder: map[string]any{"UpdateType": "Invoke"},
		changes:   [][]string{{"nothing: it would change no value"}, {"app: LIMIT=120 → LIMIT=240"}},
		heads:     []string{"api-file-proposals:app@3", "api-live:app@2"}}
	claims := strings.Join(readClaims(w), "\n")
	if want := "confighub.com/read=api-live: app: LIMIT=120 → LIMIT=240\n"; !strings.Contains(claims+"\n", want) {
		t.Errorf("the approval does not keep what the proposal changes on live, %q:\n%s", want, claims)
	}
	if strings.Contains(claims, "no value") || strings.Contains(claims, "read=api-file-proposals") {
		t.Errorf("the approval keeps the draft copy's line, which the owner was not shown:\n%s", claims)
	}
}
