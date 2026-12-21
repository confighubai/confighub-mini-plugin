package promote

import "testing"

// A starter's file is YAML, so its change lines read "key: value". They were
// shown as "version:: 1 → 2".
func TestWaitingShowsAYamlKeyAsAName(t *testing.T) {
	for line, want := range map[string]string{
		"web: version: 1 → version: 2":      "web: version: 1 → 2",
		"web: about: A small service added": "web: about: (not set) → A small service",
	} {
		if got := plainLine(line); got != want {
			t.Errorf("%q is shown as %q, want %q", line, got, want)
		}
	}
}
