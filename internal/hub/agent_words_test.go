package hub

import (
	"strings"
	"testing"
)

// TestAgentKeySaysWhatTheAgentCanDo is what require-approval --agent says
// of the agent's key, word for word.
func TestAgentKeySaysWhatTheAgentCanDo(t *testing.T) {
	said := agentSaid("greeter-agent", "the shared settings (greeter-base) and staging (greeter-staging)", "greeter-live", "CFG-agent-greeter-agent", "greeter",
		"CFG-agent-greeter-agent/claude-settings.json", "the settings for its sessions are in", "", []string{"greeter-staging"}, "CFG-agent-greeter-agent/run-codex")
	for _, want := range []string{
		"\nThe agent, greeter-agent, now has a key of its own: a sign-in that can propose changes and cannot approve them. This cub configuration holds that key and nothing else:\n" +
			"  CUB_CONFIG=CFG-agent-greeter-agent CUB_CONTEXT=greeter-agent\n" +
			"Give the agent's sessions those two settings. Your own sign-in is not in that configuration. It is in your own configuration, next to it, where an agent could find it and offer to use it. Your own configuration also has the context greeter-agent, so you can run cub as the agent too.\n" +
			"With this key the agent can change the shared settings (greeter-base) and staging (greeter-staging), read production (greeter-live), and propose changes for it. It cannot approve a change, or change production itself.\n" +
			"Its uploads reach staging at once, as yours do, until you make staging wait for approval too.\n" +
			"It can also ask another of greeter's agents for a change, with a request ConfigHub keeps in greeter-requests. That is all it can do there.\n" +
			"Signed in as you, it could approve. If you gave it the right to write production, it could change it with no approval.\n" +
			"To take its rights away at once, including from sessions already signed in: cub mini revoke-agent greeter-agent\n" +
			"To see everything this key can reach: cub mini reach greeter-agent\n",
		"Its native sandbox keeps your own configuration out of reach and protects the plugin's record of changes.",
		"  then propose them with a --change-desc that says why. The proposed changes wait for the person's approval:\n",
		"  The upload refuses a request the hub cannot check. A request made only in words, with no ID, does not count.\n",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("require-approval --agent does not say\n%s\nit says\n%s", want, said)
		}
	}
	if got, want := spokenCopy("greeter", "greeter-qa"), "greeter-qa"; got != want {
		t.Errorf("spokenCopy names another copy %q, not %q", got, want)
	}
}

// TestRevokeAndFileSyncSayWhatHappened is what revoke-agent says once the
// agent's rights are gone, and the line about file sync, word for word.
func TestRevokeAndFileSyncSayWhatHappened(t *testing.T) {
	if got, want := revokedSaid("greeter-agent"), "greeter-agent's rights are taken away and its account is deleted. A session it had already signed in is refused from its next request, and its key can no longer sign in."; got != want {
		t.Errorf("revoke says %q, not %q", got, want)
	}
	if got, want := revokingSaid("bot", false), "Taking away bot's rights in ConfigHub:"; got != want {
		t.Errorf("revoke says %q, not %q", got, want)
	}
	if got, want := revokingSaid("bot", true), "bot's rights in ConfigHub, which this would take away:"; got != want {
		t.Errorf("revoke --dry-run says %q, not %q", got, want)
	}
	if want := "Checked with its key: ConfigHub gives it nothing now."; checkedNothing != want {
		t.Errorf("revoke says %q, not %q", checkedNothing, want)
	}
	if got, want := fileSyncSaid("S.json"), "ConfigHub: new Claude Code sessions send their edits of the app's settings files to ConfigHub. Edits for staging are stored at once, and edits for production become proposed changes. To keep edits on this machine only, set CUB_MINI_FILE_SYNC=0 in S.json."; got != want {
		t.Errorf("file sync says %q, not %q", got, want)
	}
}

// TestStopAndUninstallSayWhatHappened checks the line after a no to the setup question.
func TestStopAndUninstallSayWhatHappened(t *testing.T) {
	want := "A hub will not start by itself on this machine, and you will not be asked again. To allow it later: cub mini install --arrival yes."
	if arrivalNoSaid != want {
		t.Errorf("says %q, not %q", arrivalNoSaid, want)
	}
}
