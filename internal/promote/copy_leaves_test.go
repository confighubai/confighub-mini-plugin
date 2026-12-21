package promote

import (
	"strings"
	"testing"
)

// A person who asked to move an app is told, in their own words, what the
// move leaves behind: the record of how each value changed, and its
// delivery. Persons who moved an app were not told either stays behind.
func TestACopySaysItLeavesHistoryAndDeliveryBehind(t *testing.T) {
	src, dst, _ := newCopyFake(t, "v0.11.1", "v0.11.1")
	out, err := copyBetween(t, src, dst)
	if err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Not copied: history") {
		t.Fatalf("the copy did not say what it leaves:\n%s", out)
	}
	if want := "So the copy has each value and its last reason, not the record of how it changed, and nothing delivers it from there yet: set up its delivery there again.\n"; !strings.Contains(out, want) {
		t.Errorf("the copy does not say what it leaves in plain words:\n%s", out)
	}
}
