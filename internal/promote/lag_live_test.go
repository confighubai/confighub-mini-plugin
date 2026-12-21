package promote

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

var lagOrderSaid = regexp.MustCompile(`mini approve (lg-base/upload-[a-z0-9-]+)`)

// The base ahead of production with nothing asking for it, here after a
// plain cub write, is noticed: cub mini waiting says so with the one command
// that proposes it, cub mini upload of unchanged files proposes it, and that
// change order brings production the value once approved. Production's own
// value is left out of all of it. STARTER_LIVE_PACKAGE names an unpacked
// package.
func TestProductionBehindTheBaseIsNoticedAndProposed(t *testing.T) {
	h := newBareStarterHub(t, "lag")
	one := h.app("lg", map[string]string{".env": "RATE=70\nNAME=lg\n", ".env.production": "NAME=lg-prod\n"})
	h.adopt(one)
	h.approveLive("lg", "adopt")
	for _, kv := range [][2]string{{"RATE", "30"}, {"NAME", "other"}} {
		h.run("function", "set", "--space", "lg-base", "--unit", "app", "--toolchain", "AppConfig/Env", "--change-desc", "plain cub", "--", "set-string-path", "*", kv[0], kv[1])
	}
	null, _ := os.Open(os.DevNull)
	defer null.Close()
	stdin := os.Stdin
	os.Stdin = null
	defer func() { os.Stdin = stdin }()
	wd, _ := os.Getwd()
	if err := os.Chdir(one); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)

	var err error
	waiting := capture(t, func() { err = Waiting(h.cub, nil) })
	t.Logf("cub mini waiting:\n%s", waiting)
	if err != nil || !strings.Contains(waiting, "Production is behind the shared settings (lg-base), and no change asks for it:\n  RATE: 70 → 30\n") ||
		!strings.Contains(waiting, "cub mini promote lg-live") || strings.Contains(waiting, "NAME") || strings.Contains(waiting, "Nothing is waiting") {
		t.Errorf("cub mini waiting does not say production is behind, with the command, and only what production follows: %v", err)
	}

	said := capture(t, func() {
		err = Upload(h.cub, []string{one, "--component", "lg", "--change-desc", "Bring production along"})
	})
	t.Logf("cub mini upload:\n%s", said)
	if err != nil {
		t.Fatal(err)
	}
	m := lagOrderSaid.FindStringSubmatch(said)
	if m == nil || strings.Contains(said, "NAME") {
		t.Fatalf("the upload did not propose what production lags by, and only that:\n%s", said)
	}
	if got := h.values("lg-live")["RATE"]; got != "70" {
		t.Fatalf("production changed before the approval: RATE=%s", got)
	}
	again := capture(t, func() { err = Mini(h.cub, []string{"lg-live"}) })
	if err == nil || !strings.Contains(err.Error(), "already on its way") || strings.Contains(again, "mini approve") {
		t.Errorf("cub mini promote with an order waiting: %v\n%s", err, again)
	}
	h.run("mini", "approve", m[1], "--yes", "--note", "Bring it along")
	live := h.values("lg-live")
	if live["RATE"] != "30" || live["NAME"] != "lg-prod" {
		t.Errorf("once approved, production has RATE=%s NAME=%s, not 30 and its own lg-prod", live["RATE"], live["NAME"])
	}
	after := capture(t, func() { err = Waiting(h.cub, nil) })
	if strings.Contains(after, "is behind the shared settings") {
		t.Errorf("still said to be behind after the approval:\n%s", after)
	}

	// cub mini promote proposes it too.
	h.run("function", "set", "--space", "lg-base", "--unit", "app", "--toolchain", "AppConfig/Env", "--change-desc", "plain cub", "--", "set-string-path", "*", "RATE", "40")
	said = capture(t, func() { err = Mini(h.cub, []string{"lg-live"}) })
	t.Logf("cub mini promote lg-live:\n%s", said)
	m = lagOrderSaid.FindStringSubmatch(said)
	if err != nil || m == nil || h.values("lg-live")["RATE"] != "30" {
		t.Fatalf("cub mini promote did not propose, or wrote production: %v\n%s", err, said)
	}
	h.run("mini", "approve", m[1], "--yes", "--note", "Forty")
	if got := h.values("lg-live")["RATE"]; got != "40" {
		t.Errorf("once approved, production has RATE=%s, not 40", got)
	}
}
