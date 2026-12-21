package promote

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

var uploadOrderSaid = regexp.MustCompile(`mini approve (rb-base/upload-[a-z0-9-]+)`)

// Undoing an upload sets back only what that upload wrote, and only where
// the value is still what it wrote: an upload made after another, from a
// clone that had not seen it, goes back to the other's value, not to the
// clone's; a copy that kept its own value is not touched; and every copy that
// took the upload at once, not only staging, goes back.
// STARTER_LIVE_PACKAGE names an unpacked package.
func TestUndoingAnUploadSetsBackOnlyWhatItWrote(t *testing.T) {
	h := newBareStarterHub(t, "rbup")
	one := h.app("rb", map[string]string{".env": "RATE=70\nNAME=rb\n"})
	h.adopt(one)
	h.approveLive("rb", "adopt")
	h.run("variant", "create", "dev", "rb-base")
	// A second clone of the same app, with the note of what it matched.
	two := filepath.Join(h.dir, "rb-two", "rb")
	if err := os.MkdirAll(filepath.Dir(two), 0o700); err != nil {
		t.Fatal(err)
	}
	if b, err := runCmd("cp", "-R", one, two); err != nil {
		t.Fatalf("copying the clone: %v %s", err, b)
	}
	upload := func(dir, env, why string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600); err != nil {
			t.Fatal(err)
		}
		var err error
		said := capture(t, func() { err = Upload(h.cub, []string{dir, "--component", "rb", "--change-desc", why}) })
		if err != nil {
			t.Fatalf("upload: %v\n%s", err, said)
		}
		m := uploadOrderSaid.FindStringSubmatch(said)
		if m == nil {
			t.Fatalf("the upload named no change order:\n%s", said)
		}
		return m[1]
	}
	undo := func(order string) string {
		t.Helper()
		var err error
		said := capture(t, func() { err = Rollback(h.cub, []string{"rb", "--upload", order, "--reason", "Not this one"}) })
		if err != nil {
			t.Fatalf("rollback: %v\n%s", err, said)
		}
		return said
	}
	rate := func(space string) string { return h.values(space)["RATE"] }

	// The second clone sets 30; the first, which still matched 70, then
	// sets 600. Undoing the first's upload goes back to 30 everywhere it
	// wrote, dev included.
	upload(two, "RATE=30\nNAME=rb\n", "Slower")
	order := upload(one, "RATE=600\nNAME=rb\n", "Faster")
	for _, s := range []string{"rb-base", "rb-staging", "rb-dev"} {
		if got := rate(s); got != "600" {
			t.Fatalf("%s took RATE=%s from the upload, not 600", s, got)
		}
	}
	said := undo(order)
	for _, s := range []string{"rb-base", "rb-staging", "rb-dev"} {
		if got := rate(s); got != "30" {
			t.Errorf("undoing the upload left %s with RATE=%s, not the 30 it had before the upload:\n%s", s, got, said)
		}
	}

	// Staging keeps its own 100. An upload of 100 to the base does not
	// reach staging, so undoing it does not touch staging.
	var err error
	if out := capture(t, func() {
		err = Set(h.cub, []string{"rb", "RATE=100", "--variant", "staging", "--unit", "app", "--change-desc", "Staging runs at 100"})
	}); err != nil {
		t.Fatalf("set: %v\n%s", err, out)
	}
	order = upload(two, "RATE=100\nNAME=rb\n", "As staging")
	if got := rate("rb-base"); got != "100" {
		t.Fatalf("the base has RATE=%s after the upload, not 100", got)
	}
	said = undo(order)
	if got := rate("rb-staging"); got != "100" {
		t.Errorf("undoing the upload changed staging's own RATE to %s:\n%s", got, said)
	}
	if got := rate("rb-base"); got != "30" {
		t.Errorf("undoing the upload left the base with RATE=%s, not 30:\n%s", got, said)
	}
}

func runCmd(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// Rolling back a change on a copy behind approval proposes it, as any change
// to that copy is proposed: the values go back in the base, a change order
// waits for the person, and production does not change until the person
// approves that order. A session on the person's own sign-in, with no
// terminal, is the case that wrote production with no approval before.
// STARTER_LIVE_PACKAGE names an unpacked package.
func TestRollingBackProductionWaitsForTheApproval(t *testing.T) {
	h := newBareStarterHub(t, "rbgate")
	one := h.app("rb", map[string]string{".env": "RATE=70\nNAME=rb\n"})
	h.adopt(one)
	h.approveLive("rb", "adopt")
	if err := os.WriteFile(filepath.Join(one, ".env"), []byte("RATE=30\nNAME=rb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	said := capture(t, func() { err = Upload(h.cub, []string{one, "--component", "rb", "--change-desc", "Slower"}) })
	if err != nil {
		t.Fatalf("upload: %v\n%s", err, said)
	}
	m := uploadOrderSaid.FindStringSubmatch(said)
	if m == nil {
		t.Fatalf("the upload named no change order:\n%s", said)
	}
	h.run("mini", "approve", m[1], "--yes", "--note", "Slower for now")
	if got := h.values("rb-live")["RATE"]; got != "30" {
		t.Fatalf("production has RATE=%s after the approval, not 30", got)
	}
	heads := func(space string) string {
		return h.run("unit", "get", "--space", space, "app", "-o", "jq=.Unit.HeadRevisionNum")
	}
	before := heads("rb-live")
	null, _ := os.Open(os.DevNull)
	defer null.Close()
	stdin := os.Stdin
	os.Stdin = null
	said = capture(t, func() { err = Rollback(h.cub, []string{"rb-live", "--change-order", m[1], "--reason", "Back to 70"}) })
	os.Stdin = stdin
	if err != nil {
		t.Fatalf("rollback: %v\n%s", err, said)
	}
	if got := h.values("rb-live")["RATE"]; got != "30" || heads("rb-live") != before {
		t.Fatalf("rolling back wrote production with no approval: RATE=%s, head %s, was %s\n%s", got, heads("rb-live"), before, said)
	}
	if got := h.values("rb-base")["RATE"]; got != "70" {
		t.Errorf("the base was not set back: RATE=%s\n%s", got, said)
	}
	t.Logf("rollback said:\n%s", said)
	w := uploadOrderSaid.FindStringSubmatch(said)
	if w == nil {
		t.Fatalf("no change order waits for the person:\n%s", said)
	}
	h.run("mini", "approve", w[1], "--yes", "--note", "Back to 70")
	if got := h.values("rb-live")["RATE"]; got != "70" {
		t.Errorf("once approved, production has RATE=%s, not 70", got)
	}
}
