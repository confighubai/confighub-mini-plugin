package promote

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// adoptEnding runs adopt on a folder with a .env and a production file
// against the fake cub, at a terminal or not, in an agent's session or not,
// with the approval adopt asks for answered by answer: "yes", "no", or ""
// for an approval that must not be asked for. It returns what adopt printed,
// its error, and each approval it asked for.
func adoptEnding(t *testing.T, terminal bool, session, answer string, args ...string) (said string, err error, asked []string) {
	t.Helper()
	cub, _ := fakeCub(t)
	dir := filepath.Join(t.TempDir(), "api")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{".env": "PORT=8080\nLIMIT=60\n", ".env.production": "PORT=8080\nLIMIT=120\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "fake")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("CUB_MINI_STARTERS", "")
	wasTerminal, wasApprove := aTerminal, approveAdopted
	aTerminal = func() bool { return terminal }
	approveAdopted = func(_, order string, yes bool, note string) (bool, error) {
		asked = append(asked, fmt.Sprintf("%s yes=%t note=%q", order, yes, note))
		// What cub mini approve prints, shown and asked as it does.
		fmt.Println("A change to production waits for your approval: api's settings, from .env, with .env.production for production. Its name is api-base/adopt.")
		fmt.Println("  Approving it changes production:\n    LOG_LEVEL: (none) → info")
		if !yes {
			fmt.Print(approveQuestion([]string{"api-live"}))
			fmt.Println(answer)
		}
		switch answer {
		case "yes":
			fmt.Println("Approved api-base/adopt.")
			return true, nil
		case "refused":
			return false, fmt.Errorf("ConfigHub did not take your approval: only a person named as an approver for production can approve this change, and fake is not one. Nothing was changed")
		}
		fmt.Println("Nothing was approved.")
		return false, nil
	}
	defer func() { aTerminal, approveAdopted = wasTerminal, wasApprove }()
	said = capture(t, func() {
		err = AdoptWithAgent(cub, append([]string{dir, "--name", "api"}, args...), false, session, nil, nil)
	})
	return said, err, asked
}

const adoptWaitsLine = "To see them and approve them, in a terminal of your own: cub mini approve api-live"

// At a terminal, adopt ends by showing what production would start with and
// asking, through cub mini approve's own path; a yes approves it there, and
// no second command is handed over.
func TestAdoptAsksForTheFirstApprovalAtATerminal(t *testing.T) {
	said, err, asked := adoptEnding(t, true, "", "yes")
	t.Logf("$ cub mini adopt api\n%s", said)
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != `api-base/adopt yes=false note="Read and approved with cub mini adopt"` {
		t.Fatalf("asked %q", asked)
	}
	if !strings.Contains(said, "Approve it, and put it in production now? [y/N]") || !strings.Contains(said, "Approved api-base/adopt.") {
		t.Errorf("not asked, or not approved:\n%s", said)
	}
	if strings.Contains(said, adoptWaitsLine) {
		t.Errorf("handed a second command after the approval:\n%s", said)
	}
}

// A no leaves the order waiting, and adopt then says how to approve it later.
func TestAdoptLeavesTheOrderWaitingOnANo(t *testing.T) {
	said, err, asked := adoptEnding(t, true, "", "no")
	t.Logf("$ cub mini adopt api\n%s", said)
	if err != nil || len(asked) != 1 {
		t.Fatalf("%v, asked %q", err, asked)
	}
	no := strings.Index(said, "Nothing was approved.")
	line := strings.Index(said, adoptWaitsLine)
	if no < 0 || line < no {
		t.Errorf("after a no, the line that approves it later is not said:\n%s", said)
	}
}

// With no terminal and no --approve, adopt asks nothing and ends as it did.
func TestAdoptWithNoTerminalLeavesTheOrderWaiting(t *testing.T) {
	said, err, asked := adoptEnding(t, false, "", "")
	if err != nil || len(asked) != 0 {
		t.Fatalf("%v, asked %q", err, asked)
	}
	if !strings.Contains(said, adoptWaitsLine) {
		t.Errorf("the line that approves it is not said:\n%s", said)
	}
}

// In an agent's session, a terminal is no person: nothing is asked.
func TestAdoptInAnAgentsSessionAsksNothing(t *testing.T) {
	said, err, asked := adoptEnding(t, true, "Claude Code", "")
	if err != nil || len(asked) != 0 || !strings.Contains(said, adoptWaitsLine) {
		t.Fatalf("%v, asked %q:\n%s", err, asked, said)
	}
}

// --approve, from a script with no terminal, approves as cub mini approve
// --yes does, after what it approves is shown.
func TestAdoptWithApproveApproves(t *testing.T) {
	said, err, asked := adoptEnding(t, false, "", "yes", "--approve")
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != `api-base/adopt yes=true note="Approved with cub mini adopt --approve"` {
		t.Fatalf("asked %q", asked)
	}
	if !strings.Contains(said, "Approving it changes production:") || !strings.Contains(said, "Approved api-base/adopt.") || strings.Contains(said, adoptWaitsLine) {
		t.Errorf("not shown and approved:\n%s", said)
	}
}

// --approve in an agent's session approves nothing: the order waits for the
// owner, adopt says so, and fails.
func TestAdoptWithApproveIsRefusedInAnAgentsSession(t *testing.T) {
	said, err, asked := adoptEnding(t, false, "Claude Code", "yes", "--approve")
	if len(asked) != 0 {
		t.Fatalf("an approval was asked for in an agent's session: %q", asked)
	}
	if err == nil || err.Error() != "the owner approves production's first settings in their own terminal; this runs in Claude Code, so nothing was approved, and api-base/adopt waits" {
		t.Errorf("not refused: %v", err)
	}
	if !strings.Contains(said, adoptWaitsLine) {
		t.Errorf("the line that approves it is not said:\n%s", said)
	}
}

// A person the workflow does not name is refused by the hub, as with cub mini
// approve: the order waits, adopt says how to approve it, and fails.
func TestAdoptsApprovalRefusedByTheWorkflowLeavesTheOrderWaiting(t *testing.T) {
	said, err, _ := adoptEnding(t, false, "", "refused", "--approve")
	if err == nil || !strings.Contains(err.Error(), "ConfigHub did not take your approval") || !strings.Contains(said, adoptWaitsLine) {
		t.Errorf("%v:\n%s", err, said)
	}
}

// The approval adopt gives is cub mini approve's: shown, asked, and recorded
// by the hub's workflow, which refuses a key it does not name.
func TestAdoptsApprovalIsCubMiniApprove(t *testing.T) {
	cub, log := invokeHub(t, "ok")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(w, "y")
	w.Close()
	wasIn, wasTerminal := os.Stdin, aTerminal
	os.Stdin, aTerminal = r, func() bool { return true }
	defer func() { os.Stdin, aTerminal = wasIn, wasTerminal }()
	var approved bool
	out := capture(t, func() {
		approved, err = approveAdopted(cub, "api-base/live-debug", false, "Read and approved with cub mini adopt")
	})
	if !approved || !strings.Contains(out, "LOG_LEVEL: info → debug") || !strings.Contains(out, "[y/N]") {
		t.Errorf("not shown, asked and approved (%v):\n%s", err, out)
	}
	if !strings.Contains(logOf(t, log), "variant approve api-file-proposals --change-order api-base/live-debug --note Read and approved with cub mini adopt") {
		t.Errorf("not recorded by the hub:\n%s", logOf(t, log))
	}
	cub, _ = invokeHub(t, "refused")
	out = capture(t, func() {
		approved, err = approveAdopted(cub, "api-base/live-debug", true, "Approved with cub mini adopt --approve")
	})
	if approved || err == nil || !strings.Contains(err.Error(), "ConfigHub did not take your approval") {
		t.Errorf("a key the workflow does not name was not refused: %v\n%s", err, out)
	}
}
