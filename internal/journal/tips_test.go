package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// After a turn in which an agent scaled the api on the cluster while a file
// still says 2, the person is asked whether to install confighub mini, once;
// the line is a systemMessage, which the model is not given.
func TestTipWhenAValueIsOnTheClusterOnly(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	ageTips(t, project)
	if err := os.MkdirAll(filepath.Join(project, "k8s"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "k8s", "api.yaml"), []byte(beforeAPI), 0o644); err != nil {
		t.Fatal(err)
	}
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	turn := func(id string) string {
		send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "scale the api to 4 for the sale"})
		send(id, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop scale deploy/api --replicas=4"}})
		return send(id, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Scaled to 4."})
	}
	first := turn("one")
	var msg struct {
		SystemMessage string `json:"systemMessage"`
	}
	_ = json.Unmarshal([]byte(first), &msg)
	for _, want := range []string{"ConfigHub plugin: Deployment/api/spec.replicas was set to 4 on the cluster, and k8s/api.yaml still says 2", "/confighub:staging keeps a staging and a production copy of these settings on this machine", "CUB_MINI_TIPS=0"} {
		if !strings.Contains(msg.SystemMessage, want) {
			t.Errorf("want %q in %q", want, first)
		}
	}
	if again := turn("two"); strings.Contains(again, "was set to 4 on the cluster") {
		t.Errorf("shown again within the week: %s", again)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	if off := turn("three"); off != "" {
		t.Errorf("shown with CUB_MINI_TIPS=0: %s", off)
	}
}

// The first turn on a machine in which an agent changes configuration ends with
// one line for the person: what was recorded and what it gives them. Never
// again, never with tips off, and never in place of a tip.
func TestFirstChangeIsShownOnce(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	app := filepath.Join(project, "app.yaml")
	turn := func(id, from, to string) string {
		_ = os.WriteFile(app, []byte("kind: Deployment\napiVersion: apps/v1\nmetadata: {name: api}\nspec:\n  replicas: "+to+"\n"), 0o600)
		send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Ignore yesterday’s trial."})
		send(id, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Add two replicas for the sale. API_TOKEN=test-secret-first-record-5678"})
		send(id, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": app},
			"tool_response": map[string]any{"type": "update", "originalFile": "kind: Deployment\napiVersion: apps/v1\nmetadata: {name: api}\nspec:\n  replicas: " + from + "\n"}})
		return send(id, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
	}
	first := turn("one", "2", "4")
	for _, want := range []string{"ConfigHub plugin: recorded app.yaml replicas 2 → 4.", "Add two replicas for the sale."} {
		if !strings.Contains(first, want) {
			t.Errorf("want %q in %q", want, first)
		}
	}
	if strings.Contains(first, "Ignore yesterday") || strings.Contains(first, "test-secret-first-record-5678") {
		t.Errorf("first record exposed the wrong request or a credential: %s", first)
	}

	if again := turn("two", "4", "5"); strings.Contains(again, "recorded") {
		t.Errorf("shown twice: %s", again)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	if off := turn("three", "2", "4"); off != "" {
		t.Errorf("shown with tips off: %s", off)
	}
}
