package promote

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

var setOrderSaid = regexp.MustCompile(`mini approve (sg-(?:base/upload|file-proposals/file)-[a-z0-9-]+)`)

// On a hub of its own, a session on the person's own sign-in with no
// terminal, as an agent runs in it, sets a value in the shared settings and a
// value of production's own. Production changes for neither until the person
// approves each change order; then it has both, and staging and the base are
// as they were set. STARTER_LIVE_PACKAGE names an unpacked package.
func TestSettingProductionOnThePersonsSignInWaitsForTheApproval(t *testing.T) {
	h := newBareStarterHub(t, "setgate")
	one := h.app("sg", map[string]string{".env": "RATE=70\nNAME=sg\n"})
	h.adopt(one)
	h.approveLive("sg", "adopt")
	head := func() string {
		return h.run("unit", "get", "--space", "sg-live", "app", "-o", "jq=.Unit.HeadRevisionNum")
	}
	null, _ := os.Open(os.DevNull)
	defer null.Close()
	stdin := os.Stdin
	os.Stdin = null
	defer func() { os.Stdin = stdin }()
	set := func(args ...string) (string, error) {
		var err error
		said := capture(t, func() { err = Set(h.cub, args) })
		t.Logf("cub mini set %s\n%s%v", strings.Join(args, " "), said, err)
		return said, err
	}

	// Production's own value: proposed, never written.
	before := head()
	said, err := set("sg", "NAME=billing", "--variant", "live", "--change-desc", "Its real name")
	if got := h.values("sg-live")["NAME"]; got != "sg" || head() != before {
		t.Fatalf("setting production wrote it with no approval: NAME=%s\n%s", got, said)
	}
	if err != nil {
		if !strings.Contains(err.Error(), "nothing was changed") || !strings.Contains(err.Error(), "--variant base") {
			t.Fatalf("the refusal does not say what to do: %v", err)
		}
		t.Fatalf("production's own value was not proposed: %v", err)
	}
	m := setOrderSaid.FindStringSubmatch(said)
	if m == nil {
		t.Fatalf("no change order waits for the person:\n%s", said)
	}
	if out := capture(t, func() { err = Approve(h.cub, []string{m[1], "--yes", "--note", "Its real name"}) }); err != nil {
		t.Fatalf("approve: %v\n%s", err, out)
	}
	if got := h.values("sg-live")["NAME"]; got != "billing" {
		t.Errorf("once approved, production has NAME=%s, not billing", got)
	}
	// The reason goes with the value, kept as production's own, as a set
	// written at once kept it: a copy of the hub carries it from there.
	var blame []map[string]any
	if err := json.Unmarshal([]byte(h.run("unit", "blame", "app", "--space", "sg-live", "-o", "json")), &blame); err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, f := range blame {
		if f["Path"] == "NAME" {
			b, _ := json.Marshal(f)
			kept = isBlameMapProtected(f) && strings.Contains(string(b), "Its real name")
		}
	}
	if !kept {
		t.Errorf("production's own NAME is not kept with its reason")
	}
	if got := h.values("sg-base")["NAME"]; got != "sg" {
		t.Errorf("production's own value reached the base: NAME=%s", got)
	}

	// The shared settings: the base takes it, and production is asked.
	before = head()
	said, err = set("sg", "RATE=30", "--variant", "base", "--change-desc", "Slower")
	if err != nil {
		t.Fatal(err)
	}
	if got := h.values("sg-base")["RATE"]; got != "30" {
		t.Errorf("the base has RATE=%s, not 30", got)
	}
	if got := h.values("sg-live")["RATE"]; got != "70" || head() != before {
		t.Fatalf("setting the base wrote production with no approval: RATE=%s", got)
	}
	m = setOrderSaid.FindStringSubmatch(said)
	if m == nil || !strings.HasPrefix(m[1], "sg-base/upload-") {
		t.Fatalf("no change order waits for the person:\n%s", said)
	}
	h.run("mini", "approve", m[1], "--yes", "--note", "Slower is fine")
	if got := h.values("sg-live")["RATE"]; got != "30" {
		t.Errorf("once approved, production has RATE=%s, not 30", got)
	}

}
