package promote

import (
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A file proposal is prepared in a Space of its own. The person approves it
// for the copy, so that is all the list names: "what it would change on
// api-file-proposals: nothing" read as a second, empty change.
func TestWaitingNamesTheCopyAFileProposalIsForAndNotItsDraft(t *testing.T) {
	w := waitingOrder{
		base: "api-file-proposals", name: "file-1", description: "For batch traffic",
		fileOrder: map[string]any{"UpdateType": "Invoke"},
		scope:     []string{"api-file-proposals", "api-live"},
		changes:   [][]string{{"nothing: it would change no value"}, {"app: LIMIT=120 → LIMIT=240"}},
		heads:     []string{"", ""},
	}
	out := capture(t, func() { w.print() })
	if strings.Contains(out, "api-file-proposals and") || strings.Contains(out, "changes api-file-proposals") || strings.Contains(out, "no value would change") {
		t.Fatalf("the draft is shown as a place the order changes:\n%s", out)
	}
	for _, want := range []string{"A change to production waits for your approval: For batch traffic. Its name is api-file-proposals/file-1.\n", "  Approving it changes production:\n    LIMIT: 120 → 240\n", "  To approve it, which puts it in production: cub mini approve api-file-proposals/file-1\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// An ordinary order in a Space of that name keeps every Space it is for.
	w.fileOrder = nil
	if out := capture(t, func() { w.print() }); !strings.Contains(out, "A change to api-file-proposals and production waits") {
		t.Fatalf("an order that is no file proposal lost a Space:\n%s", out)
	}
}

// An agent's key is not shown the Space the rules are in, and reads none of
// them. That is not a rule taken away: the list said "3 Spaces have not read
// a rule" at every look, with a command that changes every Space.
func TestAKeyNotShownTheRulesIsNotToldTheyAreUnread(t *testing.T) {
	spaces := []map[string]any{{"Slug": "api-live", "WhereTrigger": "Space.Slug = 'pattern-web'", "TriggerIDs": []any{"t1", "t2"}}}
	agent, _ := fake(t, "cub", map[string]string{
		"trigger list": "[]",
		"api GET me":   `{"Username":"arrival-1@serviceaccount.confighub.dev","ExternalID":"confighub:serviceaccount:arrival-1"}`,
	})
	if unread := unreadRules(cubclient.Client{Cub: agent, Config: t.TempDir(), Context: "agent"}, spaces); len(unread) != 0 {
		t.Fatalf("a key that reads no rule was told they are unread: %v", unread)
	}
	// The person, who is shown every Space, is still told when the rules a
	// Space reads are gone.
	person, _ := fake(t, "cub", map[string]string{
		"trigger list": "[]",
		"api GET me":   `{"Username":"admin@local.confighub.dev","ExternalID":"local:admin"}`,
	})
	if unread := unreadRules(cubclient.Client{Cub: person, Config: t.TempDir(), Context: "hub"}, spaces); len(unread) != 1 || unread[0] != "api-live" {
		t.Fatalf("the person is no longer told of rules taken away: %v", unread)
	}
	// And the agent is still told of a rule it can see and the Space lacks.
	sees, _ := fake(t, "cub", map[string]string{
		"trigger list": `[{"Trigger":{"TriggerID":"t1"}},{"Trigger":{"TriggerID":"t3"}}]`,
		"api GET me":   `{"Username":"arrival-1@serviceaccount.confighub.dev"}`,
	})
	if unread := unreadRules(cubclient.Client{Cub: sees, Config: t.TempDir(), Context: "agent"}, spaces); len(unread) != 1 {
		t.Fatalf("a rule the key can see and the Space lacks went unsaid: %v", unread)
	}
}

// The rules an app that starts from its own settings reads are the one that
// needs no setting of the starter's.
func TestAnAppOfItsOwnSettingsReadsOnlyTheSecretRule(t *testing.T) {
	if got := rulesFor(true); got != "Space.Slug = 'pattern-web' AND Slug = 'no-secret-values'" {
		t.Fatalf("own settings read %q", got)
	}
	if got := rulesFor(false); got != "Space.Slug = 'pattern-web'" {
		t.Fatalf("cub mini adopt's own rules changed: %q", got)
	}
	found := false
	for _, r := range starterRules {
		found = found || r.name == ownRule
	}
	if !found {
		t.Fatal("the rule named is not one the starter pattern makes")
	}
}
