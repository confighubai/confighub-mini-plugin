package promote

import (
	"encoding/json"
	"strings"
	"testing"
)

// A message in Slack names the change order and what it showed, by a digest
// of the lines cub mini approve keeps with an approval. The person who presses
// Approve is handed cub mini approve ORDER --from-slack CHANNEL/TS/DIGEST, to
// run under her own sign-in; the reference is read here.
func TestASlackReferenceIsReadOrRefused(t *testing.T) {
	r, err := parseSlackRef("C0PLAT/1731590000.000100/9f3c1a2b3c4d")
	if err != nil {
		t.Fatal(err)
	}
	if r.channel != "C0PLAT" || r.ts != "1731590000.000100" || r.digest != "9f3c1a2b3c4d" {
		t.Errorf("read as %+v", r)
	}
	for _, bad := range []string{"", "C0PLAT", "C0PLAT/1731590000.000100", "c0plat/1731590000.000100/9f3c1a2b3c4d",
		"C0PLAT/now/9f3c1a2b3c4d", "C0PLAT/1731590000.000100/xyz", "C0PLAT/1731590000.000100/9f3c1a2b3c4d/x",
		"C0PLAT/1731590000.000100/9F3C1A2B3C4D", "C0 PLAT/1731590000.000100/9f3c1a2b3c4d"} {
		if _, err := parseSlackRef(bad); err == nil {
			t.Errorf("%q was read as a reference", bad)
		}
	}
}

// The digest is of what the person was shown and what it was read against:
// the same order shown the same way has the same digest, and anything she
// would read differently, or a copy that moved since, has another.
func TestTheDigestFollowsWhatWasShown(t *testing.T) {
	w := waitingOrder{base: "api-base", name: "upload-1", scope: []string{"api-live"},
		proposes: []string{"api: Deployment/api/spec.replicas: 2 → 4"}, heads: []string{"api-live:api@2"}}
	d := shownDigest(w)
	if len(d) != 12 || strings.Trim(d, "0123456789abcdef") != "" {
		t.Fatalf("digest %q", d)
	}
	if shownDigest(w) != d {
		t.Error("the same order gave two digests")
	}
	moved := w
	moved.heads = []string{"api-live:api@3"}
	other := w
	other.proposes = []string{"api: Deployment/api/spec.replicas: 2 → 64"}
	renamed := w
	renamed.name = "upload-2"
	for what, o := range map[string]waitingOrder{"production moved since": moved, "another value": other, "another order": renamed} {
		if shownDigest(o) == d {
			t.Errorf("%s, and the digest is the same", what)
		}
	}
}

// What a program such as the Slack add-on reads: each change that waits,
// what it would do to the copy it is for, why, who made it, who may approve
// it, and the digest that the approval from Slack names.
func TestWaitingAsJSONHasWhatAMessageNeeds(t *testing.T) {
	w := waitingOrder{base: "api-base", name: "upload-1", scope: []string{"api-live"},
		description: "Four for Friday's sale\n\nProposes:\napi: Deployment/api/spec.replicas: 2 → 4",
		proposes:    []string{"api: Deployment/api/spec.replicas: 2 → 4"}, heads: []string{"api-live:api@2"},
		maker: "u-bot", createdAt: "2026-11-14T09:00:00Z"}
	who := people{names: map[string]string{"u-bot": "bot", "u-priya": "admin@local.confighub.dev"}, agents: map[string]bool{"u-bot": true}}
	e := waitingEntry(w, who, map[string][]string{"api-live": {"u-priya"}})
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	want := map[string]any{"order": "api-base/upload-1", "reason": "Four for Friday's sale", "made_by": "bot", "made_by_agent": true,
		"made": "2026-11-14T09:00:00Z", "digest": shownDigest(w), "approvable": true}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %v, want %v", k, got[k], v)
		}
	}
	if s, _ := json.Marshal(got["for"]); string(s) != `["api-live"]` {
		t.Errorf("for: %s", s)
	}
	if s, _ := json.Marshal(got["shows"]); !strings.Contains(string(s), "replicas: 2 → 4") {
		t.Errorf("shows: %s", s)
	}
	if s, _ := json.Marshal(got["approvers"]); string(s) != `["admin@local.confighub.dev"]` {
		t.Errorf("approvers: %s", s)
	}
}

// An approval given from Slack says so in its note, with the message and what
// it showed, and in two claims a program can read.
func TestAnApprovalFromSlackKeepsWhereItWasGiven(t *testing.T) {
	w := waitingOrder{base: "api-base", name: "upload-1", scope: []string{"api-live"},
		proposes: []string{"api: Deployment/api/spec.replicas: 2 → 4"}, heads: []string{"api-live:api@2"}}
	r := slackRef{channel: "C0PLAT", ts: "1731590000.000100", digest: shownDigest(w)}
	note := slackNote("Checked with the sale's numbers", r, w)
	for _, want := range []string{"Checked with the sale's numbers", "Given from Slack", "C0PLAT", "1731590000.000100", "replicas: 2 → 4"} {
		if !strings.Contains(note, want) {
			t.Errorf("the note has no %q: %s", want, note)
		}
	}
	claims := strings.Join(slackClaims(r), "\n")
	for _, want := range []string{"confighub.com/given-from=slack:C0PLAT/1731590000.000100", "confighub.com/shown-digest=" + r.digest} {
		if !strings.Contains(claims, want) {
			t.Errorf("the claims have no %q: %s", want, claims)
		}
	}
}

// An approval from Slack is refused, before anything is recorded, for a
// message that showed something else and for anyone the workflow does not
// name, saying who may; hers, of what she was shown, is not.
func TestAnApprovalFromSlackIsRefusedUnlessHersAndAsShown(t *testing.T) {
	w := waitingOrder{base: "api-base", name: "upload-1", scope: []string{"api-live"},
		proposes: []string{"api: Deployment/api/spec.replicas: 2 → 4"}, heads: []string{"api-live:api@2"}}
	r := slackRef{channel: "C0PLAT", ts: "1731590000.000100", digest: shownDigest(w)}
	if err := fromSlackRefusal(w, r, true, nil, "", ""); err != nil {
		t.Errorf("hers, as shown, was refused: %v", err)
	}
	err := fromSlackRefusal(w, r, false, []string{"admin@local.confighub.dev"}, "production", "dana")
	if err == nil || !strings.Contains(err.Error(), "only admin@local.confighub.dev may approve a change to production") || !strings.Contains(err.Error(), "dana") {
		t.Errorf("Dana's was not refused, saying who may: %v", err)
	}
	stale := r
	stale.digest = "000000000000"
	if err := fromSlackRefusal(w, stale, true, nil, "", ""); err == nil || !strings.Contains(err.Error(), "changed since the message in Slack") {
		t.Errorf("an approval of what the message did not show was not refused: %v", err)
	}
	standing := w
	standing.standing = true
	if err := fromSlackRefusal(standing, slackRef{"C0PLAT", "1731590000.000100", shownDigest(standing)}, true, nil, "", ""); err == nil {
		t.Error("a standing order was approved from Slack")
	}
}
