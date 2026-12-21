package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// An app made from a starter that builds on the web one has the web pattern
// made underneath. Saying only "a starter pattern ... for a small web service"
// told the person the web starter was chosen.
func TestAdoptNamesTheStarterWhenItMadeTheWebPatternUnderneath(t *testing.T) {
	use := &starterUse{plan: &starter.Plan{Starter: &starter.Manifest{Starter: "temporal-worker"}}}
	got := patternMadeSaid(use, "pattern-temporal-worker/temporal-worker", false)
	for _, want := range []string{"temporal-worker starter", "pattern-temporal-worker/temporal-worker", "the web starter's pattern, pattern-web"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
	if web := patternMadeSaid(nil, patternSpace+"/"+patternUnit, false); !strings.HasPrefix(web, "Made a starter pattern, pattern-web:") {
		t.Errorf("the web starter's own pattern is said differently: %q", web)
	}
}
