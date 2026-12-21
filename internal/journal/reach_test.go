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

// A value set by a command reaches whoever needs it next: the reasons
// question asks for it, the next agent is told of it when it looks at the
// resource with kubectl or reads a manifest with cat, why shows its reason,
// and a copy into a hub carries it with the manifest that describes it.
func TestCommandValuesReachOthers(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv(AskEnv, "1")
	_ = os.MkdirAll(filepath.Join(proj, "k8s"), 0o755)
	_ = os.WriteFile(filepath.Join(proj, "k8s", "checkout.yaml"), []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: checkout}\nspec:\n  replicas: 2\n"), 0o644)
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send("night", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Checkout is falling over: scale it to 4 until morning traffic settles."})
	send("night", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop scale deploy/checkout --replicas=4"}})
	asked := send("night", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Scaled checkout to 4."})
	if !strings.Contains(asked, "on the cluster Deployment/checkout/spec.replicas") {
		t.Fatalf("no reason asked for the value set on the cluster: %s", asked)
	}
	send("night", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "on the cluster Deployment/checkout/spec.replicas: only until morning traffic settles"})

	var out bytes.Buffer
	_ = Changes([]string{"--dir", proj, "--why", "replicas"}, &out)
	if !strings.Contains(out.String(), "why: only until morning traffic settles") {
		t.Errorf("why lacks the reason:\n%s", out.String())
	}

	// The morning's agent looks at the Deployment with kubectl: it is told.
	given := send("morning", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop get deploy checkout -o yaml"}})
	for _, want := range []string{"changed Deployment/checkout directly on a cluster", "--replicas=4", "set to 4", "until morning traffic settles"} {
		if !strings.Contains(given, want) {
			t.Errorf("the next agent is not told %q: %s", want, given)
		}
	}
	// Another reads the manifest with cat: it is told too.
	given = send("noon", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "cat k8s/checkout.yaml"}})
	if !strings.Contains(given, "--replicas=4") {
		t.Errorf("reading the manifest with cat gives nothing: %q", given)
	}

	// The copy into a hub carries the value, with the manifest.
	files := RecordHistory(proj)
	if len(files) != 1 || files[0].File != filepath.Join("k8s", "checkout.yaml") || len(files[0].Steps) != 1 || files[0].Steps[0].Command == "" {
		t.Fatalf("the record to copy: %+v", files)
	}
	if desc := ChangeDesc(files[0].Steps[0], files[0].Steps[0].Values[0]); !strings.Contains(desc, "until morning traffic settles") || !strings.Contains(desc, "set on the cluster") {
		t.Errorf("its description: %s", desc)
	}
	if len(files[0].Values) != 0 {
		t.Errorf("a value set on the cluster changes what the file had: %+v", files[0].Values)
	}
	if got := ClusterOnly(proj); len(got) != 0 {
		t.Errorf("described, yet listed as not copied: %v", got)
	}
}

// The record committed to the repository carries the reason for a value a
// command set.
func TestRepoRecordCarriesCommandReasons(t *testing.T) {
	es := []Entry{
		{What: "prompt", Text: "a private request"},
		{What: "command", Command: &Command{Tool: "kubectl", Command: "kubectl set resources deploy/api --limits=memory=512Mi", Changes: true,
			Values: []Value{{Path: "Deployment/api/spec.template.spec.containers[*].resources.limits.memory", New: "512Mi"}}}},
		{What: "reason", File: onTheCluster, Values: []Value{{Path: "Deployment/api/spec.template.spec.containers[*].resources.limits.memory", Reason: "OOMKilled at about 400Mi"}}},
	}
	r := sessionView(es)
	if len(r.Direct) != 1 || r.Direct[0].Values[0].Reason != "OOMKilled at about 400Mi" {
		t.Errorf("got %+v", r.Direct)
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "private request") {
		t.Errorf("the request is in the repository's record: %s", b)
	}
}

func TestClusterOnly(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PostToolUse", "session_id": "s", "cwd": proj, "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl scale deploy/cart --replicas=3"}})
	Hook(bytes.NewReader(b), io.Discard)
	got := ClusterOnly(proj)
	if len(got) != 1 || !strings.Contains(got[0], "Deployment/cart/spec.replicas") {
		t.Errorf("got %v", got)
	}
}
