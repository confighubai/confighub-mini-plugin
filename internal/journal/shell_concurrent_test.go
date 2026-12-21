package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWritesNoFiles(t *testing.T) {
	for line, want := range map[string]bool{
		"kubectl -n shop scale deploy/api --replicas=4": true,
		"kubectl get deploy api -o yaml":                true,
		"git status && git diff":                        true,
		"helm upgrade shop charts/shop --set a=1":       true,
		"kubectl get deploy api -o yaml > k8s/api.yaml": false,
		"sed -i 's/2/4/' k8s/api.yaml":                  false,
		"git checkout -- k8s/api.yaml":                  false,
		"helm pull jetstack/cert-manager --untar":       false,
		"./deploy.sh": false,
		"yq -i '.spec.replicas = 4' k8s/api.yaml": false,
		"cat k8s/api.yaml | tee copy.yaml":        false,
	} {
		if got := writesNoFiles(line); got != want {
			t.Errorf("writesNoFiles(%q) = %v, want %v", line, got, want)
		}
	}
}

// Two sessions in one folder at once: a file one changes while the other runs
// kubectl is not put down to the kubectl session.
func TestAChangeMadeWhileAnotherSessionRunsKubectlIsNotItsOwn(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	path := filepath.Join(project, "k8s", "worker.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(n string) {
		doc := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: worker}\nspec:\n  replicas: " + n + "\n"
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("1")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "start"}} {
		if out, err := exec.Command("git", append([]string{"-C", project}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	send := func(id string, ev map[string]any) {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), &bytes.Buffer{})
	}
	send("a", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Scale the api for the sale."})
	cmd := map[string]any{"command": "kubectl -n shop scale deploy/api --replicas=4"}
	send("a", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": cmd})
	write("15") // the other session's edit, while kubectl runs
	send("a", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": cmd})
	var found []string
	_ = filepath.Walk(filepath.Join(os.Getenv("CUB_CONFIG"), "agent-changes"), func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Name() == "entries.jsonl" {
			b, _ := os.ReadFile(p)
			for _, line := range strings.Split(string(b), "\n") {
				if strings.Contains(line, `"what":"change"`) && strings.Contains(line, "worker.yaml") && !strings.Contains(line, `"outside"`) {
					found = append(found, line)
				}
			}
		}
		return nil
	})
	if len(found) > 0 {
		t.Errorf("the kubectl session was given the other session's edit: %v", found)
	}
}

// Codex can start another tool before finishing the first one's post hook.
// Completing a second command that changed nothing must leave the first
// command's baseline available.
func TestShellKeepsEachCallsBaseline(t *testing.T) {
	repo, cfg := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s (%v)", out, err)
	}
	env := filepath.Join(repo, ".env")
	if err := os.WriteFile(env, []byte("CACHE=off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := session{project: repo, dir: filepath.Join(Dir(), key(repo), "test")}
	s.beforeShell("first")
	s.beforeShell("second")
	if err := s.afterShell("", "python3 inspect.py", "second", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env, []byte("CACHE=on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.afterShell("", "python3 edit.py", "first", time.Now()); err != nil {
		t.Fatal(err)
	}
	entries := s.entries()
	if len(entries) != 1 || len(entries[0].Values) != 1 || entries[0].Values[0] != (Value{Path: "CACHE", Old: "off", New: "on"}) {
		t.Fatalf("wanted only the first command's edit, got %+v", entries)
	}
}
