package hub

import (
	"strings"
	"testing"
)

// Claude Code reads the folder's settings again while a session runs, so a
// session started in the app's folder is under the agent's sandbox from its
// next command, and its own cub fails to read the person's configuration.
// Run from Claude Code, require-approval --agent says so before that
// happens, and what to use instead; from a terminal it does not.
func TestRequireApprovalSaysThisSessionNowRunsAsTheAgent(t *testing.T) {
	_, app := appRepo(t)
	agent := agentSettings(t)
	want := "If this Claude Code session started in " + app + ", it now runs under that file too: its cub can no longer read your sign-in, and fails with \"operation not permitted\".\n" +
		"Here, run cub as the agent, CUB_CONFIG=/agent/cfg CUB_CONTEXT=bot cub ..., and approve in your own terminal.\n"
	t.Setenv("CLAUDECODE", "1")
	said, err := sessionsIn(agent, app)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, want) {
		t.Errorf("from Claude Code, said\n%s\nwithout\n%s", said, want)
	}
	t.Setenv("CLAUDECODE", "")
	said, err = sessionsIn(agent, app)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(said, "this Claude Code session") {
		t.Errorf("from a terminal, said\n%s", said)
	}
	if want := "Every Claude Code session started from now on in " + app + " runs as the agent:\nit can propose changes, and cannot approve them. You approve them in a terminal, with cub variant approve --change-order.\n"; !strings.Contains(said, want) {
		t.Errorf("said\n%s\nwithout\n%s", said, want)
	}
}
