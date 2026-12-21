package reviewpage

import (
	"strings"
	"testing"
)

func TestThePageRenders(t *testing.T) {
	var b strings.Builder
	if err := Render(&b, map[string]any{"unavailable": "the hub did not answer"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "The review is unavailable") || !strings.Contains(b.String(), "the hub did not answer") {
		t.Errorf("rendered:\n%s", b.String())
	}
}
