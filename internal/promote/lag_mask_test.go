package promote

import (
	"strings"
	"testing"
)

// What a copy lags the base by is shown as cub mini waiting shows an order:
// a credential's value is never printed, only that it changed.
func TestACopyBehindTheBaseNeverShowsACredential(t *testing.T) {
	said := behindSaid("api", behind{space: "api-live", workflow: "api-live-approval", lines: []string{
		proposalLine("app", proposed{path: "API_TOKEN", from: "tok-original-0000", to: "tok-rotated-1111"}),
		proposalLine("app", proposed{path: "LOG_LEVEL", from: "info", to: "warn"}),
	}})
	if strings.Contains(said, "tok-original-0000") || strings.Contains(said, "tok-rotated-1111") {
		t.Errorf("a credential's value is shown:\n%s", said)
	}
	if !strings.Contains(said, "LOG_LEVEL: info → warn") || !strings.Contains(said, "API_TOKEN") {
		t.Errorf("what the copy lags by is not said:\n%s", said)
	}
}
