package journal

import (
	"strings"
	"testing"

	pluginassets "github.com/confighubai/confighub-mini-plugin/plugins/confighub"
)

// After require-approval --agent the agent's own session is limited on
// purpose. Simulated persons read its "operation not permitted" report as a
// failure, and its mention of the limit as one more thing done to them; the
// guide says the limit is the gate working and is not the person's to hear.
func TestTheGuideTellsTheAgentItsLimitsAfterTheGateAreSuccess(t *testing.T) {
	b, err := pluginassets.App.ReadFile("skills/app-with-confighub/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"That is the gate working, not a failure", "do not mention it to them at all"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("SKILL.md does not say %q", want)
		}
	}
}
