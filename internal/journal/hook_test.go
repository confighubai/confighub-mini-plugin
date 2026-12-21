package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A session: a request, an edit, two whole-file writes to a settings file with
// a key in it, a command against a cluster, and the agent's last words. The
// record must name each change, and no file it keeps may hold the key.
func TestHookSession(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "abc123", proj
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	k8s, env := filepath.Join(proj, "api.yaml"), filepath.Join(proj, ".env")
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "three replicas, the large model, and a new key"})
	write(k8s, "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 3\n")
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 3"}})
	write(env, "MODEL=small\nAPI_KEY=first-secret\n")
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env}, "tool_response": map[string]any{"type": "create"}})
	write(env, "MODEL=large\nAPI_KEY=second-secret\n")
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": env}, "tool_response": map[string]any{"type": "update"}})
	send(map[string]any{"hook_event_name": "PostToolUseFailure", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop rollout restart deploy/api"}})
	send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Scaled the api to three for the launch. The key is now second-secret."})

	var out bytes.Buffer
	if err := Changes([]string{"--dir", proj}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"Asked: three replicas", "Deployment/api/spec.replicas", "2 → 3", "MODEL", "(none) → large",
		"API_KEY", "looks like a credential", "kubectl -n shop rollout restart deploy/api (namespace shop), failed", "The agent said: Scaled the api"} {
		if !strings.Contains(got, want) {
			t.Errorf("the record lacks %q:\n%s", want, got)
		}
	}
	_ = filepath.Walk(cfg, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("secret")) {
				t.Errorf("%s holds the key", p)
			}
		}
		return nil
	})
	if _, err := os.Stat(filepath.Join(Dir(), "errors.log")); err == nil {
		b, _ := os.ReadFile(filepath.Join(Dir(), "errors.log"))
		t.Errorf("errors: %s", b)
	}
}

// An edit whose new text is in the file more than once is not undone by
// guessing which; the file is read from Git instead.
func TestUndoOnlyWhereCertain(t *testing.T) {
	proj := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	k8s := filepath.Join(proj, "api.yaml")
	run := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", proj, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	run("init", "-q")
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  minReadySeconds: 3\n  replicas: 2\n"), 0o600)
	run("add", "-A")
	run("commit", "-qm", "init")
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  minReadySeconds: 3\n  replicas: 3\n"), 0o600)
	b, _ := json.Marshal(map[string]any{"session_id": "u1", "cwd": proj, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": k8s, "old_string": "2", "new_string": "3"}})
	Hook(bytes.NewReader(b), io.Discard)
	var out bytes.Buffer
	_ = Changes([]string{"--dir", proj}, &out)
	if !strings.Contains(out.String(), "Deployment/api/spec.replicas                 2 → 3") || strings.Contains(out.String(), "minReadySeconds") {
		t.Errorf("record:\n%s", out.String())
	}
}

func TestFreshAppNoisePackageJSONBoilerplateAndStallsJSONIgnored(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "")

	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = "fresh-app", proj
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Build a small Node app for farmers market stalls"})

	pkg := filepath.Join(proj, "package.json")
	if err := os.WriteFile(pkg, []byte(`{"name":"greeter","version":"1.0.0","description":"demo","type":"module","main":"server.js","scripts":{"start":"node server.js"},"dependencies":{"express":"^4.18.2"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Write",
		"tool_input":      map[string]any{"file_path": pkg},
		"tool_response":   map[string]any{"type": "create"},
	})

	stalls := filepath.Join(proj, "stalls.json")
	if err := os.WriteFile(stalls, []byte(`[{"name":"Green Acre Produce","category":"produce"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Write",
		"tool_input":      map[string]any{"file_path": stalls},
		"tool_response":   map[string]any{"type": "create"},
	})

	stopOut := send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Built the app."})
	if strings.Contains(stopOut, "package.json") || strings.Contains(stopOut, "stalls.json") || strings.Contains(stopOut, "Green Acre Produce") {
		t.Errorf("Stop hook emitted noise for package.json or stalls.json: %s", stopOut)
	}

	var changesOut bytes.Buffer
	if err := Changes([]string{"--dir", proj}, &changesOut); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(changesOut.String(), "package.json") || strings.Contains(changesOut.String(), "stalls.json") || strings.Contains(changesOut.String(), "Green Acre Produce") {
		t.Errorf("Changes recorded boilerplate/app data noise:\n%s", changesOut.String())
	}
}
