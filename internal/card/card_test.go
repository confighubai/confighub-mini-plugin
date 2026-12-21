package card

import (
	"bytes"
	"strings"
	"testing"
)

func TestRenderPlainAndColor(t *testing.T) {
	var plain bytes.Buffer
	Render(&plain, "ConfigHub · Why cache changed", []string{
		"app-config.json",
		Branch(false) + "cache: false → true",
		SubBranch(false, true) + `asked: "Turn cache on for Saturday's sale"`,
		Branch(true) + "status: recorded locally",
	}, "stored in ~/.confighub (offline, no hub needed)", false)

	got := plain.String()
	for _, want := range []string{"╭─", "ConfigHub · Why cache changed", "├── cache: false → true", "│   └── asked:", "╰─", "~/.confighub"} {
		if !strings.Contains(got, want) {
			t.Fatalf("plain card missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b[") {
		t.Fatalf("plain card unexpectedly emitted ANSI codes:\n%s", got)
	}

	var colored bytes.Buffer
	Render(&colored, "ConfigHub · greeter", []string{
		Branch(true) + Green("staging ready", true),
	}, "", true)
	if !strings.Contains(colored.String(), "\x1b[") {
		t.Fatalf("colored card missing ANSI codes:\n%s", colored.String())
	}
}
