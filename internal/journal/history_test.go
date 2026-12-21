package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two sessions change the replicas, one of them also on a cluster. A third,
// reading the file, is given what they did, once; a session with nothing
// before it is given nothing, and nothing is given when it is turned off.
func TestHistoryWhenTheAgentLooks(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	k8s := filepath.Join(proj, "k8s", "api.yaml")
	if err := os.MkdirAll(filepath.Dir(k8s), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(replicas string) {
		if err := os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: "+replicas+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	send := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		if out.Len() == 0 {
			return ""
		}
		var got struct {
			Specific struct {
				Context string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("%v: %s", err, out.String())
		}
		return got.Specific.Context
	}
	read := func(session string) string {
		return send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": k8s}})
	}
	edit := func(session, from, to string) {
		write(to)
		send(session, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
			"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: " + from, "new_string": "replicas: " + to}})
	}

	write("2")
	if got := read("first"); got != "" {
		t.Errorf("given history with none before it:\n%s", got)
	}
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Friday's flash sale will quadruple traffic: give the api 4 replicas."})
	edit("first", "2", "4")
	send("second", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "We're over budget. Trim the api to 1 replica."})
	read("second")
	edit("second", "4", "1")
	send("second", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop scale deploy/api --replicas=1"}})

	got := read("third")
	t.Logf("given:\n%s", got)
	for _, want := range []string{"k8s/api.yaml", "Deployment/api/spec.replicas: 1 in the file now", "2 → 4", "flash sale", "4 → 1", "over budget",
		"changed directly on a cluster", "kubectl -n shop scale deploy/api --replicas=1", "not requests to you now", "only asks why", "omit suggestions for undoing"} {
		if !strings.Contains(got, want) {
			t.Errorf("the history lacks %q:\n%s", want, got)
		}
	}
	if again := read("third"); again != "" {
		t.Errorf("given the history twice:\n%s", again)
	}
	if shell := send("third", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "cat k8s/api.yaml"}}); shell != "" {
		t.Errorf("given the history twice, by a shell command:\n%s", shell)
	}
	if shell := send("fourth", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "cd k8s && grep replicas api.yaml"}}); !strings.Contains(shell, "4 → 1") {
		t.Errorf("not given the history for a shell command naming the file:\n%s", shell)
	}
	if logged := send("fifth", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "git log -p -3"},
		"tool_response": map[string]any{"stdout": "diff --git a/k8s/api.yaml b/k8s/api.yaml\n-  replicas: 2\n+  replicas: 4\n"}}); !strings.Contains(logged, "4 → 1") {
		t.Errorf("not given the history for a file a command showed:\n%s", logged)
	}
	if found := send("seventh", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Grep", "tool_input": map[string]any{"pattern": "replicas"},
		"tool_response": map[string]any{"filenames": []string{k8s}}}); !strings.Contains(found, "4 → 1") {
		t.Errorf("not given the history for a file a search found:\n%s", found)
	}
	if other := send("eighth", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}); other != "" {
		t.Errorf("given history for a command that names no file:\n%s", other)
	}
	t.Setenv(HistoryEnv, "0")
	if off := read("sixth"); off != "" {
		t.Errorf("given history when turned off:\n%s", off)
	}
}

// The agent's own session is not its history: a session that changed the
// file, and nothing before it did, is given nothing.
func TestHistoryLeavesOutTheSessionItself(t *testing.T) {
	proj := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	env := filepath.Join(proj, ".env")
	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = "only", proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	if err := os.WriteFile(env, []byte("CACHE=on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": env, "old_string": "CACHE=off", "new_string": "CACHE=on"}})
	if got := send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env}}); got != "" {
		t.Errorf("given its own changes as history:\n%s", got)
	}
}

// A session that changed a resource only on a cluster: a later session reading
// a file that describes the resource is given that change, and one reading
// other configuration is given nothing. The index of files with a history is
// made again from the sessions when it is missing.
func TestHistoryOfAClusterChange(t *testing.T) {
	proj := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	k8s, env := filepath.Join(proj, "api.yaml"), filepath.Join(proj, ".env")
	if err := os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env, []byte("CACHE=on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	send := func(session string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Scale the api to 5 on the cluster for the demo."})
	send("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl scale deploy/api --replicas=5"}})
	s := session{dir: filepath.Join(Dir(), key(Project(proj)), "first"), project: Project(proj)}
	if err := os.Remove(s.indexPath()); err != nil {
		t.Fatal(err)
	}
	if got := send("second", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env}}); got != "" {
		t.Errorf("given a cluster change for a file that describes no resource:\n%s", got)
	}
	if got := send("second", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": k8s}}); !strings.Contains(got, "kubectl scale deploy/api --replicas=5") {
		t.Errorf("not given the change made on the cluster:\n%s", got)
	}
}

// A shell line that fails has still shown the agent the file. Agents often end
// a look with `cat .confighub-app 2>/dev/null`, a file that is not there, and
// the line fails after its git diff showed the file: Claude Code then runs the
// failure hook, not PostToolUse, and an agent asked who set a value answered
// from Git alone. It is given the history then too, the change made by hand
// among it, once, whether the line names the file or only its output shows it.
func TestHistoryWhenTheLineFails(t *testing.T) {
	proj := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	k8s := filepath.Join(proj, "k8s", "api.yaml")
	if err := os.MkdirAll(filepath.Dir(k8s), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(replicas string) {
		if err := os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: "+replicas+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	send := func(session string, ev map[string]any) (string, string) {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		if out.Len() == 0 {
			return "", ""
		}
		var got struct {
			Specific struct {
				Event   string `json:"hookEventName"`
				Context string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("%v: %s", err, out.String())
		}
		return got.Specific.Event, got.Specific.Context
	}
	failed := func(session, command string) (string, string) {
		return send(session, map[string]any{"hook_event_name": "PostToolUseFailure", "tool_name": "Bash", "tool_input": map[string]any{"command": command},
			"error": "Exit code 1\ndiff --git a/k8s/api.yaml b/k8s/api.yaml\n-  replicas: 2\n+  replicas: 5\n"})
	}

	write("2")
	send("first", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Give the api 3 replicas."})
	write("3")
	send("first", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 3"}})
	// A person sets 5 in an editor, between sessions.
	write("5")
	for _, session := range []string{"second", "third"} {
		send(session, map[string]any{"hook_event_name": "SessionStart"})
		send(session, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Who set the api's replicas to 5?"})
	}

	event, got := failed("second", "git diff k8s/api.yaml; git log -- k8s/api.yaml; cat .confighub-app 2>/dev/null")
	t.Logf("given:\n%s", got)
	if event != "PostToolUseFailure" {
		t.Errorf("answered as %q, not as the event it was asked for", event)
	}
	for _, want := range []string{"Deployment/api/spec.replicas: 5 in the file now", "2 → 3", "Give the api 3 replicas", "3 → 5", "changed outside an agent session: by hand"} {
		if !strings.Contains(got, want) {
			t.Errorf("the history lacks %q:\n%s", want, got)
		}
	}
	if _, again := failed("second", "git diff k8s/api.yaml; false"); again != "" {
		t.Errorf("given the history twice:\n%s", again)
	}
	// A line that names no file, whose output shows it.
	if _, shown := failed("third", "git diff; cat .confighub-app 2>/dev/null"); !strings.Contains(shown, "3 → 5") {
		t.Errorf("not given the history for a file a failed line showed:\n%s", shown)
	}
	// A failed line that neither names nor shows a file with a history.
	if _, other := send("fourth", map[string]any{"hook_event_name": "PostToolUseFailure", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "cat .confighub-app"}, "error": "Exit code 1\ncat: .confighub-app: No such file or directory"}); other != "" {
		t.Errorf("given history for a failed line that shows no file:\n%s", other)
	}
}

func TestProjectRecapIncludesRecordedSettingsWithoutNamingThem(t *testing.T) {
	send := tellingSession(t)
	ask := func(id, question string) string {
		return send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": question})
	}
	const question = "what did we change here and why?"
	const unknownAuthor = "There is no record of who made this edit."
	if got := ask("empty", question); !strings.Contains(got, unknownAuthor) || !strings.Contains(got, "found no recorded setting changes") {
		t.Fatalf("empty project should give attribution guidance without any setting history: %s", got)
	}
	path := filepath.Join(os.Getenv("CLAUDE_PROJECT_DIR"), ".env")
	before, after := "HOLD_MINUTES=12\nAPI_KEY=private-test-before\n", "HOLD_MINUTES=28\nAPI_KEY=private-test-after\n"
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	ask("writer", "Allow extra time because the freight elevator closes at six.")
	change := map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"file_path": path, "old_string": before, "new_string": after}}
	change["hook_event_name"] = "PreToolUse"
	send("writer", change)
	if err := os.WriteFile(path, []byte(after), 0600); err != nil {
		t.Fatal(err)
	}
	change["hook_event_name"] = "PostToolUse"
	send("writer", change)
	send("writer", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Updated the settings."})

	for _, prompt := range []string{question, "What's one setting we changed in this app, and why?", "Remind me what we changed in this project."} {
		got := ask("reader", prompt)
		for _, want := range []string{"HOLD_MINUTES", "12 → 28", "freight elevator", unknownAuthor} {
			if !strings.Contains(got, want) {
				t.Errorf("%q missing %q in %s", prompt, want, got)
			}
		}
		if strings.Contains(got, "private-test-") {
			t.Error("exposed a credential in the recap")
		}
	}
	for _, prompt := range []string{"What did we change in README.md?", "What would we change here and why?", "Fix the title typo.", "Add a button labeled 'what did we change here and why?'"} {
		if got := ask("other", prompt); strings.Contains(got, "HOLD_MINUTES") || strings.Contains(got, unknownAuthor) {
			t.Errorf("unrelated request %q got a recap", prompt)
		}
	}
	t.Setenv(HistoryEnv, "off")
	if got := ask("off", question); strings.Contains(got, "HOLD_MINUTES") || strings.Contains(got, unknownAuthor) {
		t.Error("gave recorded history with history off")
	}
}

func TestProjectRecapLimitsRecentValuesAndKeepsTheirReasonsSeparate(t *testing.T) {
	send := tellingSession(t)
	ask := func(id, p string) string {
		return send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": p})
	}
	// Each command records the new value. None recorded a previous value.
	for _, item := range []struct{ key, reason string }{
		{"OLD_ITEM", "Allow overnight collection."},
		{"SECOND", "Shorten the afternoon route."},
		{"THIRD", "Reserve the loading bay."},
		{"LAST", "Finish before the bridge closes."},
	} {
		ask("writer", item.reason)
		send("writer", bash("kubectl set env deploy/api "+item.key+"=28"))
	}
	got := ask("reader", "What changed here?")
	for _, want := range []string{"LAST", "THIRD", "SECOND", "bridge closes", "loading bay", "afternoon route", "1 other setting"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	for _, unwanted := range []string{"OLD_ITEM", "overnight collection", "(none) →", "→ 28"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("unexpected %q in %s", unwanted, got)
		}
	}
}
