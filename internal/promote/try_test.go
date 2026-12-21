package promote

import (
	"strings"
	"testing"
)

func heldOf(pairs ...string) map[string]held {
	m := map[string]held{}
	for _, p := range pairs {
		k, v, _ := strings.Cut(p, "=")
		m[k] = held{"app", v}
	}
	return m
}

// What a try holds differently from the copy it was made from: a value
// changed, one added, one taken out, in key order, with the hub's own line
// left out.
func TestATryIsReadAsWhatItHoldsDifferently(t *testing.T) {
	mine := heldOf("RATE_LIMIT_PER_MINUTE=500", "LOG_LEVEL=info", "FEATURE_Y=on", "configHub.configName=app")
	theirs := heldOf("RATE_LIMIT_PER_MINUTE=120", "LOG_LEVEL=info", "GREETING=hello", "configHub.configName=app")
	got := diffHeld(mine, theirs)
	want := []tryChange{
		{Key: "FEATURE_Y", Now: "on", Unit: "app"},
		{Key: "GREETING", Was: "hello", Unit: "app"},
		{Key: "RATE_LIMIT_PER_MINUTE", Was: "120", Now: "500", Unit: "app"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %v, want %v", i, got[i], want[i])
		}
	}
	line := heldLine(got, "greeter-staging")
	for _, s := range []string{"FEATURE_Y=on, which greeter-staging does not have", "no GREETING, where greeter-staging has hello", "RATE_LIMIT_PER_MINUTE=500 where greeter-staging has 120"} {
		if !strings.Contains(line, s) {
			t.Errorf("the line %q does not say %q", line, s)
		}
	}
	if got := heldLine(nil, "greeter-staging"); got != "nothing greeter-staging does not" {
		t.Errorf("an unchanged try: %q", got)
	}
	if len(diffHeld(theirs, theirs)) != 0 {
		t.Errorf("a copy as its source differs: %v", diffHeld(theirs, theirs))
	}
}

// A try's name is a variant name: lowercase, digits and dashes, so that
// APP-try-NAME is a Space slug the hub takes.
func TestATryNameIsAVariantName(t *testing.T) {
	for name, ok := range map[string]bool{"limit": true, "limit-500": true, "x": true, "Limit": false, "500": false, "a b": false, "": false, "a_b": false} {
		if tryName.MatchString(name) != ok {
			t.Errorf("%q: want %v", name, ok)
		}
	}
}
