package hub

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// What the agent is given after an edit holds the person's line word for
// word, so an agent that repeats it to the person repeats what she was shown.
// The agent's copy said "the person's approval" where hers said "your
// approval"; an agent quoted its own, and she then checked every quote.
func TestTheAgentsCopyOfTheLineCanBeQuotedToThePersonAsItIs(t *testing.T) {
	for name, outcome := range map[string]promote.FileOutcome{
		"a production value that waits": {Proposed: []promote.FileChange{{Copy: "live", Key: "LIMIT", From: "120", To: "240"}}, Orders: []string{"api-file-proposals/file-1"}},
		"a shared file, staging at once and production waiting": {
			Stored:   []promote.FileChange{{Copy: "staging", Key: "LIMIT", From: "", To: "70"}},
			Proposed: []promote.FileChange{{Copy: "live", Key: "LIMIT", From: "60", To: "70"}},
		},
		"a staging value":              {Stored: []promote.FileChange{{Copy: "staging", Key: "LIMIT", From: "90", To: "110"}}},
		"production not set up for it": {OwnerSetup: true},
	} {
		t.Run(name, func(t *testing.T) {
			said := syncSaid(outcome)
			if said.person == "" {
				t.Fatal("nothing was said")
			}
			t.Logf("the person is shown: %s\nthe agent is given:  %s", said.person, said.agent)
			if !strings.HasSuffix(said.agent, said.person) {
				t.Errorf("the agent's copy does not hold the person's line as she was shown it:\n  person: %s\n  agent:  %s", said.person, said.agent)
			}
			if strings.Contains(said.agent, "the person's approval") {
				t.Errorf("the agent's copy has a wording of its own for the approval: %s", said.agent)
			}
			lead := strings.TrimSuffix(said.agent, said.person)
			if strings.Contains(said.person, "your") {
				// "your" is the person's, and the agent is told so before the line.
				if !strings.Contains(lead, "the person") || !strings.Contains(lead, `"your"`) {
					t.Errorf("the agent is not told whose \"your\" is: %q", lead)
				}
			} else if lead != "" {
				t.Errorf("a line that needs no explaining was given one: %q", lead)
			}
			if strings.Count(said.agent, "\n") != 0 {
				t.Errorf("the agent's copy is more than one line: %q", said.agent)
			}
		})
	}
}
