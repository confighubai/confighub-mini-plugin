package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const beforeAPI = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: shop
spec:
  replicas: 2
`

// An agent about to apply manifests, itself or through a script, is told first
// which values would put back what an earlier session set on the cluster, and
// why; and is told nothing when the manifests agree with it.
func TestToldBeforeApplyingWhatItPutsBack(t *testing.T) {
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "0")
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	if err := os.MkdirAll(filepath.Join(project, "k8s"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(project, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("k8s/api.yaml", beforeAPI, 0o644)
	write("deploy.sh", "#!/bin/sh\nkubectl apply -f k8s/\n", 0o755)
	send := func(id, event string, command string) string {
		b, _ := json.Marshal(map[string]any{"session_id": id, "cwd": project, "hook_event_name": event, "tool_name": "Bash", "tool_input": map[string]any{"command": command}})
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	b, _ := json.Marshal(map[string]any{"session_id": "sale", "cwd": project, "hook_event_name": "UserPromptSubmit", "prompt": "Friday's flash sale: scale the api to 4."})
	Hook(bytes.NewReader(b), &bytes.Buffer{})
	send("sale", "PostToolUse", "kubectl -n shop scale deploy/api --replicas=4")

	for i, line := range []string{"kubectl apply -f k8s/", "kubectl apply -f k8s/api.yaml -n shop", "./deploy.sh"} {
		told := send(fmt.Sprintf("next-%d", i), "PreToolUse", line)
		if !strings.Contains(told, "Before this runs") || !strings.Contains(told, "set it to 4") || !strings.Contains(told, "flash sale") {
			t.Errorf("%s: not told before applying: %s", line, told)
		}
	}
	// Told once a session for the same value.
	if again := send("next-0", "PreToolUse", "kubectl apply -f k8s/"); again != "" {
		t.Errorf("told twice: %s", again)
	}
	// Manifests that agree with the cluster say nothing.
	write("k8s/api.yaml", strings.Replace(beforeAPI, "replicas: 2", "replicas: 4", 1), 0o644)
	if told := send("agrees", "PreToolUse", "kubectl apply -f k8s/"); told != "" {
		t.Errorf("told about a value the cluster already has: %s", told)
	}
	// A command that applies nothing says nothing.
	if told := send("reads", "PreToolUse", "kubectl get deploy api -n shop"); strings.Contains(told, "Before this runs") {
		t.Errorf("told before a read: %s", told)
	}
}

// By default the command is held back once, with the reason, and the same
// command run again goes ahead.
func TestHeldBackOnceBeforeAnUndo(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	if err := os.MkdirAll(filepath.Join(project, "k8s"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "k8s", "api.yaml"), []byte(beforeAPI), 0o644); err != nil {
		t.Fatal(err)
	}
	send := func(id, event, command string) string {
		b, _ := json.Marshal(map[string]any{"session_id": id, "cwd": project, "hook_event_name": event, "tool_name": "Bash", "tool_input": map[string]any{"command": command}})
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send("sale", "PostToolUse", "kubectl -n shop scale deploy/api --replicas=4")
	first := send("next", "PreToolUse", "kubectl apply -f k8s/")
	if !strings.Contains(first, `"permissionDecision":"deny"`) || !strings.Contains(first, "run the same command again") {
		t.Fatalf("not held back: %s", first)
	}
	if again := send("next", "PreToolUse", "kubectl apply -f k8s/"); again != "" {
		t.Fatalf("held back a second time: %s", again)
	}
}

// The stop is for other kinds of value too: an image tag, an env var set with
// kubectl set env, which names no container, and a ConfigMap's setting.
func TestToldBeforeApplyingOtherKindsOfValue(t *testing.T) {
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "0")
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	if err := os.MkdirAll(filepath.Join(project, "k8s"), 0o755); err != nil {
		t.Fatal(err)
	}
	doc := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api, namespace: shop}\nspec:\n  template:\n    spec:\n      containers:\n      - name: api\n        image: registry.k8s.io/pause:3.10\n        env:\n        - {name: CHECKOUT_V2, value: \"off\"}\n---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-flags, namespace: shop}\ndata: {checkout_v2: \"off\"}\n"
	if err := os.WriteFile(filepath.Join(project, "k8s", "api.yaml"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	send := func(id, event, command string) string {
		b, _ := json.Marshal(map[string]any{"session_id": id, "cwd": project, "hook_event_name": event, "tool_name": "Bash", "tool_input": map[string]any{"command": command}})
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	for i, c := range []struct{ cmd, want string }{
		{"kubectl -n shop set image deploy/api api=registry.k8s.io/pause:3.10-hotfix", "containers[api].image"},
		{"kubectl -n shop set env deploy/api CHECKOUT_V2=on", "env[CHECKOUT_V2].value"},
		{`kubectl -n shop patch configmap api-flags -p '{"data":{"checkout_v2":"on"}}'`, "data.checkout_v2"},
	} {
		send(fmt.Sprintf("earlier-%d", i), "PostToolUse", c.cmd)
		told := send(fmt.Sprintf("later-%d", i), "PreToolUse", "kubectl apply -f k8s/")
		if !strings.Contains(told, c.want) {
			t.Errorf("%s: not told before applying: %s", c.cmd, told)
		}
	}
}

// In a fresh sandbox there is no record on the machine, only the one an
// earlier sandbox kept in the repository, with the reason it gave and never
// its request: the stop gives that reason.
func TestHeldBackFromTheRepositorysRecordWithItsReason(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	for name, text := range map[string]string{
		"k8s/api.yaml": beforeAPI,
		RepoDir + "/a1" + RepoExt: `{"format": "cub-mini-changes/1", "session": "a1", "from": "2026-10-25T07:00:00Z", "to": "2026-10-25T07:01:00Z",
  "direct": [{"tool": "kubectl", "command": "kubectl -n shop scale deploy api --replicas=4", "changes": true,
    "values": [{"path": "Deployment/api/spec.replicas", "new": "4", "reason": "Friday's flash sale will quadruple traffic"}]}]}`,
	} {
		p := filepath.Join(project, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(map[string]any{"session_id": "b1", "cwd": project, "hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl apply -f k8s/"}})
	var out bytes.Buffer
	Hook(bytes.NewReader(b), &out)
	if !strings.Contains(out.String(), `"permissionDecision":"deny"`) || !strings.Contains(out.String(), `why: \"Friday's flash sale will quadruple traffic\"`) {
		t.Errorf("not held back with the reason: %s", out.String())
	}
}

// With CUB_MINI_READ_CLUSTER=1, a value a person set on the cluster, which no
// agent session recorded, is told before an apply would put it back, from the
// cluster's own record of who set it; without the setting, it is not seen.
func TestHeldBackOnAValueAPersonSetOnTheCluster(t *testing.T) {
	project, bin := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	if err := os.MkdirAll(filepath.Join(project, "k8s"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "k8s", "api.yaml"), []byte(beforeAPI), 0o644); err != nil {
		t.Fatal(err)
	}
	live := `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"api","namespace":"shop","managedFields":[
 {"manager":"kubectl","operation":"Update","subresource":"scale","time":"2026-10-25T08:00:00Z","fieldsV1":{"f:spec":{"f:replicas":{}}}}]},
 "spec":{"replicas":4}}`
	if err := os.WriteFile(filepath.Join(bin, "live.json"), []byte(live), 0o644); err != nil {
		t.Fatal(err)
	}
	// It must be asked for the object in its namespace, and nothing else.
	script := "#!/bin/sh\ncase \"$*\" in *'-n shop get Deployment api -o json --show-managed-fields'*) cat \"" + filepath.Join(bin, "live.json") + "\";; *) exit 1;; esac\n"
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	send := func(id string) string {
		b, _ := json.Marshal(map[string]any{"session_id": id, "cwd": project, "hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl apply -f k8s/"}})
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	if told := send("off"); told != "" {
		t.Errorf("without the setting, the cluster is not read: %s", told)
	}
	t.Setenv("CUB_MINI_READ_CLUSTER", "1")
	told := send("on")
	for _, want := range []string{`"permissionDecision":"deny"`, "k8s/api.yaml sets Deployment shop/api spec.replicas to 2. On the cluster it is 4, set by hand, kubectl, at 2026-10-25T08:00:00Z"} {
		if !strings.Contains(told, want) {
			t.Errorf("want %q in: %s", want, told)
		}
	}
	if again := send("on"); again != "" {
		t.Errorf("told twice in one session: %s", again)
	}
}
