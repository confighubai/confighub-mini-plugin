package promote

import (
	"bytes"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"strings"
	"testing"
)

func TestRenderCompareCardMatchAndDrift(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	sel := selection{
		send:     []string{"APP_BANNER", "APP_SUPPORT_HOURS"},
		secrets:  2,
		defaults: []string{"PORT"},
	}

	var matchOut bytes.Buffer
	renderCompareCard(&matchOut, "shop", "Fly app shop-fly", 4, sel, nil)
	for _, want := range []string{"1:1 live check · shop ↔ Fly app shop-fly", "✓ 1:1 live match", "2 settings", "secrets (2) kept on host only", "read-only 1:1 compare"} {
		if !strings.Contains(matchOut.String(), want) {
			t.Fatalf("match card missing %q:\n%s", want, matchOut.String())
		}
	}

	var driftOut bytes.Buffer
	renderCompareCard(&driftOut, "shop", "Fly app shop-fly", 4, sel, &delivery.Drift{Keys: []string{"APP_SUPPORT_HOURS"}})
	for _, want := range []string{"⚠ drifted", "APP_SUPPORT_HOURS", "approved rev 4", "secrets (2) kept on host only"} {
		if !strings.Contains(driftOut.String(), want) {
			t.Fatalf("drift card missing %q:\n%s", want, driftOut.String())
		}
	}
}
