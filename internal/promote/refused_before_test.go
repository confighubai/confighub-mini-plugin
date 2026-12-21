package promote

import (
	"io"
	"os"
	"strings"
	"testing"
)

func stdoutOfPrint(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	f()
	os.Stdout = old
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

// Refusing a change order leaves its change in the base, so the next order
// from that base carries it to live too. What waits, and what approve shows,
// says of that value that it was refused before, where and why, so that it is
// never approved as though it were new. A value set otherwise, or removed
// where the refused order added it, is not named.
func TestARefusedValueIsNamedWhenItComesBack(t *testing.T) {
	refused := []map[string]any{
		{"ChangeOrder": map[string]any{"SpaceSlug": "shop-base", "Slug": "upload-1", "State": "Aborted",
			"AbortedReason": "Debug logs leak\ncustomer emails \x1b[31m", "UpdatedAt": "2026-11-11T15:09:30Z",
			"Description": "Debug logs to chase a bug\n\nProposes:\napp: LOG_LEVEL=info → LOG_LEVEL=debug\napp: TRACE=on added"}},
		{"ChangeOrder": map[string]any{"SpaceSlug": "other-base", "Slug": "upload-9", "State": "Aborted", "AbortedReason": "Not this app",
			"Description": "x\n\nProposes:\napp: TIMEOUT_SECONDS=60 added"}},
		{"ChangeOrder": map[string]any{"SpaceSlug": "shop-base", "Slug": "upload-0", "State": "Released",
			"Description": "y\n\nProposes:\napp: PORT=1 added"}},
	}
	w := waitingOrder{base: "shop-base", name: "upload-2", description: "Longer timeout", scope: []string{"shop-live"},
		proposes: []string{"app: TIMEOUT_SECONDS=60 added"},
		changes:  [][]string{{"app: TIMEOUT_SECONDS=60 added", "app: LOG_LEVEL=info → LOG_LEVEL=debug", "app: TRACE=on removed", "app: PORT=1 added"}},
		heads:    []string{""}, gates: []string{""}, after: []string{""}}
	waiting := []waitingOrder{w}
	noteRefusals(waiting, refused)
	said := stdoutOfPrint(t, waiting[0].print)
	want := "A change to production waits for your approval: Longer timeout. Its name is shop-base/upload-2.\n" +
		"  It proposes for production, from the app's files:\n" +
		"    TIMEOUT_SECONDS: (not set) → 60\n" +
		"  Approving it also brings what the shared settings (shop-base) took from earlier changes:\n" +
		"    LOG_LEVEL: info → debug (refused before, in shop-base/upload-1: Debug logs leak customer emails [31m)\n" +
		"    TRACE: on → (removed)\n" +
		"    PORT: (not set) → 1\n" +
		"  To approve it, which puts it in production: cub mini approve shop-base/upload-2\n" +
		"  To refuse it: cub mini refuse shop-base/upload-2 --reason WHY\n"
	if said != want {
		t.Errorf("said\n%s\nwant\n%s", said, want)
	}
	if strings.Contains(said, "60 (refused") {
		t.Errorf("named another app's refusal:\n%s", said)
	}
	said = stdoutOfPrint(t, waiting[0].show)
	if !strings.Contains(said, "(refused before, in shop-base/upload-1: ") {
		t.Errorf("approve showed\n%s", said)
	}
}

// Refusing says what refusing does not do: the change stays in the base.
func TestRefuseSaysTheChangeStaysInTheBase(t *testing.T) {
	want := "Refused shop-base/upload-1, with your reason: Too noisy\n" +
		"The refused value stays in the shared settings (shop-base) until someone changes it back, so the next change proposed from them includes it too. cub mini waiting and cub mini approve will show it as a value you refused, with your reason.\n"
	if got := refusedSaid(waitingOrder{base: "shop-base", name: "upload-1"}, "Too noisy", nil); got != want {
		t.Errorf("said\n%q\nwant\n%q", got, want)
	}
}
