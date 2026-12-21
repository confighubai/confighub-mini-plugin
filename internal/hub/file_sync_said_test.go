package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// What the agent is told of a folder a hub also keeps says what a saved edit
// does. Opus sessions given orders and a tracking file to expect stopped
// before ordinary staging edits; this gives neither.
func TestWhatTheAgentIsToldIsShortAndGivesNoOrder(t *testing.T) {
	told := fileSyncTold("api-123abc")
	if len(told) > 400 {
		t.Fatalf("%d letters is not short", len(told))
	}
	// No order, none of the plugin's bookkeeping, and nothing about what a
	// save will do: that is said when it has happened.
	for _, order := range []string{"Never", "never", "do not", "Do not", "must", "Continue", "bypass", "assigned", ".confighub-app", "tracking", "upload", "native", "will ", "would ", "When ", "at once", "immediately"} {
		if strings.Contains(told, order) {
			t.Errorf("it reads as an order or names the plugin's bookkeeping: %q in %q", order, told)
		}
	}
	// The off command is the one the person's line gives, so that an agent
	// asked about it names the same one.
	if !strings.Contains(arrivalLine, "cub mini changes --arrival off") {
		t.Fatal("the person's line names another off command")
	}
	for _, fact := range []string{"hub on this machine", "the request behind it", "it deploys nothing and changes no file", "cub mini waiting", "cub mini changes --arrival off"} {
		if !strings.Contains(told, fact) {
			t.Errorf("it does not say %q: %q", fact, told)
		}
	}
}

// One line says which copy took the edit and what waits, with the values, to
// the person and to the agent alike.
func TestOneLineSaysWhichCopyAndWhatWaits(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	staging := syncSaid(promote.FileOutcome{Stored: []promote.FileChange{{Copy: "staging", Key: "LIMIT", From: "90", To: "110"}}})
	if staging.person != "ConfigHub: staging's copy in the hub now has LIMIT=110 (was 90), with the request as its reason. The production copy is unchanged." || staging.agent != staging.person {
		t.Fatalf("staging: %+v", staging)
	}
	production := syncSaid(promote.FileOutcome{Proposed: []promote.FileChange{{Copy: "live", Key: "LIMIT", From: "120", To: "240"}}, Orders: []string{"api-file-proposals/file-1"}})
	if production.person != "ConfigHub: LIMIT=240 for production waits in the hub for your approval; the hub's production copy keeps LIMIT=120 until then. To see or approve it, in a terminal: cub mini waiting" {
		t.Fatalf("production, to the person: %q", production.person)
	}
	if production.agent != shownLead+production.person {
		t.Fatalf("the agent was not given the person's line as she was shown it: %q", production.agent)
	}
	both := syncSaid(promote.FileOutcome{
		Stored:   []promote.FileChange{{Copy: "staging", Key: "LIMIT", From: "", To: "70"}},
		Proposed: []promote.FileChange{{Copy: "live", Key: "LIMIT", From: "60", To: "70"}},
	})
	if strings.Count(both.person, "\n") != 0 || !strings.Contains(both.person, "staging's copy in the hub now has LIMIT=70") || !strings.Contains(both.person, "LIMIT=70 for production waits in the hub for your approval") || strings.Contains(both.person, "The production copy is unchanged.") {
		t.Fatalf("an edit to the shared file: %q", both.person)
	}
	if nothing := syncSaid(promote.FileOutcome{}); nothing != (syncLine{}) {
		t.Fatalf("an edit that changed no value was announced: %+v", nothing)
	}
	for _, line := range []syncLine{staging, production, both} {
		for _, old := range []string{"native", "owner", "proposer", "upload"} {
			if strings.Contains(line.person, old) {
				t.Errorf("the line uses the plugin's own words: %q", line.person)
			}
		}
	}
}

// A remembered decline stops the sending of edits, as it stops arrival.
func TestARememberedDeclineStopsSendingEdits(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "someone")
	t.Setenv("CUB_MINI_FILE_SYNC", "1")
	t.Setenv("CUB_MINI_ARRIVAL", "0")
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", "")
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	project := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(project); err == nil {
		project = resolved
	}
	if out, err := exec.Command("git", "-C", project, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git: %v %s", err, out)
	}
	if err := journal.WriteAdoptedNote(project, journal.AdoptedNote{Name: "api"}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(project, ".env.staging")
	edit := func(session, value string) string {
		t.Helper()
		send := func(event map[string]any) string {
			event["session_id"], event["cwd"] = session, project
			raw, _ := json.Marshal(event)
			var out bytes.Buffer
			agentHook(t.TempDir(), bytes.NewReader(raw), &out, false)
			return out.String()
		}
		send(map[string]any{"hook_event_name": "SessionStart"})
		send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Set the staging limit for a load test"})
		content := "PORT=3000\nLIMIT=" + value + "\n"
		input := map[string]any{"file_path": file, "content": content}
		send(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Write", "tool_input": input})
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": input, "tool_response": map[string]any{"success": true}})
	}
	// With no decline the hook tries to send the edit; here no session is set
	// up to send it, which it says. That line is the sign of a try.
	if said := edit("before", "90"); !strings.Contains(said, "the hub did not take the edit") {
		t.Fatalf("the hook did not try to send the edit, so this test would pass with nothing to stop: %s", said)
	}
	var quiet bytes.Buffer
	if err := journal.Changes([]string{"--dir", project, "--hub-suggestions", "off"}, &quiet); err != nil {
		t.Fatal(err)
	}
	if said := edit("after", "110"); strings.Contains(said, "ConfigHub: the file is saved") || strings.Contains(said, "hub did not take") {
		t.Fatalf("an edit was sent after the person said no to a hub here: %s", said)
	}
	// A folder no hub was arriving for is told nothing of a hub at all.
	if fileSyncContext(t.TempDir(), syncEvent{Event: "UserPromptSubmit", Session: "after", Cwd: project}) != "" {
		t.Fatal("the agent was still told of the hub after the decline")
	}
	// Where a hub had arrived, the next session is told that the sending is
	// off, once, so that the person's "is it still off?" can be answered.
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", t.TempDir())
	if err := journal.WriteAdoptedNote(project, journal.AdoptedNote{Name: "api"}); err != nil {
		t.Fatal(err)
	}
	next := syncEvent{Event: "UserPromptSubmit", Session: "next", Cwd: project}
	if said := fileSyncContext(t.TempDir(), next); said != fileSyncOffTold || !strings.Contains(said, "is off") || !strings.Contains(said, "stays in its file") || !strings.Contains(said, "not the hub") {
		t.Fatalf("the next session could not tell that the sending is off: %q", said)
	}
	if again := fileSyncContext(t.TempDir(), next); again != "" {
		t.Fatalf("told twice in a session: %q", again)
	}
}

// The command in that line is the person's short cub even when the line is
// said in an agent's session: the launcher in their configuration, which
// runs in a new terminal as printed, never the package's cub by its path.
func TestTheWaitingCommandInTheSyncLineRunsInANewTerminal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	owner := filepath.Join(home, "cfg")
	agent := owner + "-agent-api-agent"
	bin := filepath.Join(owner, "mini", "confighub-mini-0.10.7-mini.30-darwin-arm64", "bin")
	for _, d := range []string{bin, filepath.Join(agent, "plugins", "mini")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(bin, "cub"), []byte("#!/bin/sh\n"), 0o755)
	if err := journal.WriteLauncher(owner, filepath.Join(bin, "cub")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", agent)
	production := syncSaid(promote.FileOutcome{Proposed: []promote.FileChange{{Copy: "live", Key: "LIMIT", From: "120", To: "240"}}, Orders: []string{"api-file-proposals/file-1"}})
	if want := "ConfigHub: LIMIT=240 for production waits in the hub for your approval; the hub's production copy keeps LIMIT=120 until then. To see or approve it, in a terminal: ~/cfg/mini/cub mini waiting"; production.person != want {
		t.Errorf("the line is\n%s\nnot\n%s", production.person, want)
	}
}
