package promote

import (
	"bytes"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"strings"
	"testing"
)

func TestRenderWaitingCardEmptyAndPopulated(t *testing.T) {
	t.Setenv("NO_COLOR", "1")

	var empty bytes.Buffer
	renderWaitingCard(&empty, nil, 0, nil, "")
	for _, want := range []string{"╭─", "Decision Inbox (⏳ waiting)", "Nothing is waiting for your approval", "╰─"} {
		if !strings.Contains(empty.String(), want) {
			t.Fatalf("empty waiting card missing %q:\n%s", want, empty.String())
		}
	}

	groups := [][]waitingOrder{{
		{
			base:        "shop-base",
			name:        "upload-123",
			description: "Queue spike load test",
			scope:       []string{"shop-live"},
			changes:     [][]string{{"app: BATCH_SIZE: 120 → 240"}},
		},
	}}
	var populated bytes.Buffer
	renderWaitingCard(&populated, groups, 0, nil, "")
	for _, want := range []string{"⏳", "shop-base/upload-123", "Queue spike load test", "BATCH_SIZE", "mini approve NAME"} {
		if !strings.Contains(populated.String(), want) {
			t.Fatalf("populated waiting card missing %q:\n%s", want, populated.String())
		}
	}

	var withSandbox bytes.Buffer
	renderWaitingCard(&withSandbox, nil, 0, nil, "", journal.SandboxHandoff{
		Env:    "daytona",
		Reason: "Tuned batch size before teardown",
		Changes: []journal.SandboxChange{
			{File: "app-config.json", Key: "BATCH_SIZE", Old: "120", New: "240"},
		},
	})
	for _, want := range []string{"⏳ sandbox (daytona)", "1 setting change", "Tuned batch size before teardown", "BATCH_SIZE: 120 → 240"} {
		if !strings.Contains(withSandbox.String(), want) {
			t.Fatalf("sandbox handoff waiting card missing %q:\n%s", want, withSandbox.String())
		}
	}
}
