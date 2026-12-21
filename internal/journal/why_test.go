package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWhy(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv(AskEnv, "1")
	k8s := filepath.Join(proj, "api.yaml")
	write := func(n int) {
		_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: "+string(rune('0'+n))+"\n"), 0o644)
	}
	send := func(session string, ev map[string]any) {
		ev["session_id"], ev["cwd"] = session, proj
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	write(2)
	send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "three replicas for the sale"})
	write(3)
	send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": k8s},
		"tool_response": map[string]any{"type": "update", "originalFile": "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"}})
	send("s1", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done.\n\nReasons:\n- api.yaml replicas: the sale next week"})
	send("s2", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "back to two after the sale"})
	write(2)
	send("s2", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 3", "new_string": "replicas: 2"}})
	send("s2", map[string]any{"hook_event_name": "Stop", "stop_hook_active": true, "last_assistant_message": "ok"})

	var out bytes.Buffer
	if err := Changes([]string{"--dir", proj, "--why", "replicas"}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"Deployment/api/spec.replicas, in api.yaml: 2 in the file now", "2 → 3", "why: the sale next week", "3 → 2", "asked: back to two after the sale"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Index(got, "2 → 3") > strings.Index(got, "3 → 2") {
		t.Errorf("not oldest first:\n%s", got)
	}
	out.Reset()
	_ = Changes([]string{"--dir", proj, "--why", "memory"}, &out)
	if !strings.Contains(out.String(), "No recorded change to memory") {
		t.Errorf("unknown value: %s", out.String())
	}
}

// A direct change to the cluster is shown with the file's changes, since the
// file may no longer say what the cluster runs.
func TestWhyShowsDirectChanges(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	k8s := filepath.Join(proj, "api.yaml")
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 3\n"), 0o644)
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "d1", proj
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "three, then four on the cluster"})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": k8s},
		"tool_response": map[string]any{"type": "update", "originalFile": "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"}})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop scale deploy/api --replicas=4"}})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop scale deploy/web --replicas=9"}})
	var out bytes.Buffer
	_ = Changes([]string{"--dir", proj, "--why", "replicas"}, &out)
	got := out.String()
	if !strings.Contains(got, "3 in the file now") || !strings.Contains(got, "changed directly on a cluster") || !strings.Contains(got, "deploy/api --replicas=4") {
		t.Errorf("got:\n%s", got)
	}
	// Another resource's change is not shown as the file's; it is a value of
	// its own, set by a command.
	api, web, _ := strings.Cut(got, "\n\n")
	if strings.Contains(api, "deploy/web") || !strings.Contains(api, "--replicas=4 (namespace shop), set to 4") {
		t.Errorf("the file's value:\n%s", api)
	}
	if !strings.HasPrefix(web, "Deployment/web/spec.replicas, set by a command on namespace shop, not in a file") || !strings.Contains(web, "set to 9") {
		t.Errorf("the value set only by a command:\n%s", web)
	}
}
