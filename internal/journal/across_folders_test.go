package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A cluster is shared by every folder that reaches it: a value one folder's
// session set on it, and another folder's session set again later, is shown
// with both, the later one labeled with where it ran; and the next agent in
// the first folder is told of the later change.
func TestClusterChangesAcrossFolders(t *testing.T) {
	cfg, shop, ops := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("KUBECONFIG", "/nonexistent")
	send := func(project, id string, ev map[string]any) string {
		t.Setenv("CLAUDE_PROJECT_DIR", project)
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send(shop, "sale", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Scale the api to 3 for the sale."})
	send(shop, "sale", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl --context kind-shop -n shop scale deploy/api --replicas=3"}})
	send(ops, "budget", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "We're over budget: scale the shop's api down to 1."})
	send(ops, "budget", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl --context kind-shop -n shop scale deploy/api --replicas=1"}})

	t.Setenv("CLAUDE_PROJECT_DIR", shop)
	var out bytes.Buffer
	_ = Changes([]string{"--dir", shop, "--why", "replicas"}, &out)
	got := out.String()
	for _, want := range []string{"set to 3", "set to 1", "in another folder", "over budget"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Index(got, "set to 3") > strings.Index(got, "set to 1") {
		t.Errorf("not oldest first:\n%s", got)
	}

	given := send(shop, "next", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl --context kind-shop -n shop get deploy api -o yaml"}})
	if !strings.Contains(given, "--replicas=1") || !strings.Contains(given, "over budget") {
		t.Errorf("the next agent is not told of the other folder's change: %s", given)
	}

	// A folder whose own sessions never changed a cluster, such as a second
	// worktree, is told as well, when it looks at the resource and when it
	// reads a file that describes it.
	fresh := t.TempDir()
	given = send(fresh, "look", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop get deployment api -o yaml"}})
	if !strings.Contains(given, "--replicas=1") || !strings.Contains(given, "over budget") || strings.Contains(given, "in this folder") {
		t.Errorf("a fresh folder is not told of the cluster change, as made elsewhere: %s", given)
	}
	manifests := t.TempDir()
	if err := os.MkdirAll(filepath.Join(manifests, "k8s"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manifests, "k8s", "api.yaml"), []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\n  namespace: shop\nspec:\n  replicas: 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	given = send(manifests, "read", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": filepath.Join(manifests, "k8s", "api.yaml")}})
	if !strings.Contains(given, "over budget") {
		t.Errorf("a fresh folder reading the manifest is not told of the cluster change: %s", given)
	}

	// A folder with no cluster change is not read for them.
	other := t.TempDir()
	send(other, "edit", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Fix a typo in the README."})
	for _, r := range clusterRecords(shop) {
		if strings.Contains(r.id, key(other)) {
			t.Errorf("a folder with no cluster change was read: %s", r.id)
		}
	}
}
