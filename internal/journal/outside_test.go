package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// An agent changes the replicas; then, between sessions, a person changes them
// by hand, and later Git puts the file back. Each is recorded as changed
// outside an agent session, before the next request and not as part of it;
// a person committing the agent's change is not a change at all.
func TestChangesOutsideAgentSessions(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Dana", "-c", "user.email=d@x"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	k8s := filepath.Join(repo, "api.yaml")
	write := func(replicas string) {
		_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: "+replicas+"\n"), 0o644)
	}
	write("2")
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "Two replicas")
	send := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, repo
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	why := func() string {
		var out bytes.Buffer
		_ = Changes([]string{"--dir", repo, "--why", "replicas"}, &out)
		return out.String()
	}

	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "three replicas"})
	write("3")
	send("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 3"}})
	git("commit", "-qam", "Three replicas")
	send("second", map[string]any{"hook_event_name": "SessionStart"})
	if got := why(); strings.Contains(got, "outside") {
		t.Errorf("a person committing the agent's change is recorded as a change:\n%s", got)
	}

	write("5")
	send("second", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "what are the replicas?"})
	got := why()
	for _, want := range []string{"2 → 3", "asked: three replicas", "3 → 5", "outside an agent session: by hand, or by another program"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	var rec bytes.Buffer
	_ = Changes([]string{"--dir", repo, "--session", "second"}, &rec)
	// The request changed nothing, so the record of the session has only the
	// change made outside it, under a heading of its own.
	if r := rec.String(); !strings.Contains(r, "Changed outside an agent session (by hand, or by another program):") || strings.Contains(r, "Asked:") {
		t.Errorf("the change outside the session is not on its own:\n%s", r)
	}

	// Kept in the hub, it is kept as changed outside, not for a request.
	if files, _ := ToKeep(Project(repo), "second"); len(files) != 1 || len(files[0].Values) != 1 || !strings.HasPrefix(files[0].Values[0].Reason, "Changed outside an agent session: by hand") {
		t.Errorf("not kept as a change made outside a session: %+v", files)
	}

	git("checkout", "--", "api.yaml")
	send("third", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "anything"})
	if got := why(); !strings.Contains(got, "5 → 3") || !strings.Contains(got, "Git's latest commit to it has it") || !strings.Contains(got, "by Dana, Three replicas") {
		t.Errorf("the file put back by Git is not recorded as such:\n%s", got)
	}
	if got := send("fourth", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": k8s}}); !strings.Contains(got, "changed outside an agent session: by hand") {
		t.Errorf("the agent is not given the change made outside a session:\n%s", got)
	}
	send("fourth", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "nothing changed since"})
	if n := strings.Count(why(), "outside an agent session"); n != 2 {
		t.Errorf("%d changes outside a session, not 2:\n%s", n, why())
	}
}
