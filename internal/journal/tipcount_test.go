package journal

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// The count says how often each moment came up and was shown, and which line
// was last shown before confighub mini was installed; installing again later
// does not move it.
func TestTipCount(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	now := time.Now()
	countTip("replaced", true, now.Add(-2*time.Hour))
	countTip("replaced", false, now.Add(-time.Hour))
	countTip("helm-set", true, now.Add(-3*time.Hour))
	NoteInstalled("/confighub:staging")
	NoteInstalled("cub mini install")
	c := readTipCount()
	if m := c.Moments["replaced"]; m == nil || m.CameUp != 2 || m.Shown != 1 {
		t.Errorf("replaced: %+v", m)
	}
	if c.After != "replaced" || c.Via != "/confighub:staging" {
		t.Errorf("installed after %q via %q", c.After, c.Via)
	}
	var out bytes.Buffer
	TipCounts(&out)
	for _, want := range []string{"nothing is sent anywhere", "a value set for a reason, replaced in a file", "with /confighub:staging, 2h0m0s after the line for \"a value set for a reason, replaced in a file\""} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("want %q in:\n%s", want, out.String())
		}
	}
}

// Each flow started is counted on this machine, and --tips says how often;
// with CUB_MINI_COUNT=0 nothing is counted.
func TestFlowsCountedOnThisMachine(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_COUNT", "")
	CountFlow("P4")
	CountFlow("P4")
	CountFlow("P2")
	var out bytes.Buffer
	TipCounts(&out)
	for _, want := range []string{"How often each flow was started on this machine:", "what a repository deploys: /confighub:inventory", "why a value is set: /confighub:why"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("--tips does not say %q:\n%s", want, out.String())
		}
	}
	if c := readTipCount(); c.Flows["P4"].Count != 2 || c.Flows["P2"].Count != 1 {
		t.Errorf("counted %+v", c.Flows)
	}
	t.Setenv("CUB_MINI_COUNT", "0")
	CountFlow("P4")
	if c := readTipCount(); c.Flows["P4"].Count != 2 {
		t.Errorf("counted with CUB_MINI_COUNT=0: %d", c.Flows["P4"].Count)
	}
}
