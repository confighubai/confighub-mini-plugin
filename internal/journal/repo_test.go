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

// The agent's commit carries the record: written and staged just before the
// commit, with the reasons its message gives, and read back from a checkout
// with no record of its own.
func TestRecordInRepo(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	t.Setenv(RepoEnv, "1")
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	k8s := filepath.Join(repo, "api.yaml")
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o644)
	git("add", "-A")
	git("commit", "-qm", "init")
	send := func(ev map[string]any) string {
		ev["session_id"], ev["cwd"] = "r9", repo
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "a private request"})
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 3\n"), 0o644)
	hint := send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": k8s}, "tool_response": map[string]any{"type": "update"}})
	if !strings.Contains(hint, "commit message") {
		t.Fatalf("no hint about the commit message: %q", hint)
	}
	commit := "git add api.yaml && git commit -m \"$(cat <<'EOF'\nThree replicas for the sale\n\nReasons:\n- api.yaml replicas: the sale next week\nEOF\n)\""
	if out := send(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": commit}}); out != "" {
		t.Fatalf("the commit hook said %q", out)
	}
	staged := git("diff", "--cached", "--name-only")
	if !strings.Contains(staged, RepoDir+"/r9"+RepoExt) {
		t.Fatalf("the record is not staged: %q", staged)
	}
	b, _ := os.ReadFile(filepath.Join(repo, RepoDir, "r9"+RepoExt))
	if !strings.Contains(string(b), `"reason": "the sale next week"`) || strings.Contains(string(b), "private request") {
		t.Errorf("record:\n%s", b)
	}
	git("commit", "-qm", "Three replicas for the sale")
	// The end of the turn learns the model and a later end; the record
	// committed with the change is not written again for those alone, so it
	// does not turn up in the next person's commit.
	send(map[string]any{"hook_event_name": "Stop", "model": "claude-opus-5-5", "last_assistant_message": "Three replicas, committed."})
	if st := git("status", "--short", "--", RepoDir); st != "" {
		t.Errorf("the end of the turn rewrote the committed record:\n%s", st)
	}

	// A reviewer's checkout: the same repository, another cub configuration.
	t.Setenv("CUB_CONFIG", t.TempDir())
	var out bytes.Buffer
	if err := Changes([]string{"--dir", repo}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"session r9, from the repository", "Deployment/api/spec.replicas                 2 → 3", "why: the sale next week"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the reviewer's record lacks %q:\n%s", want, out.String())
		}
	}
}

// A record is not named .json, which Argo CD, Flux and kubectl apply -R would
// take for a Kubernetes object; one named .json by an earlier version is
// still read, and a session that wrote one has it moved.
func TestARecordIsNotTakenForAManifest(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	t.Setenv(RepoEnv, "1")
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	k8s := filepath.Join(repo, "api.yaml")
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(repo, RepoDir), 0o755)
	older := `{"format": "cub-mini-changes/1", "session": "old1", "from": "2026-10-01T10:00:00Z", "files": [{"file": "api.yaml", "kind": "Kubernetes", "values": [{"path": "Deployment/api/spec.replicas", "old": "1", "new": "2", "reason": "two for the launch"}]}]}`
	_ = os.WriteFile(filepath.Join(repo, RepoDir, "old1.json"), []byte(older), 0o644)
	_ = os.WriteFile(filepath.Join(repo, RepoDir, "r7.json"), []byte(`{"format": "cub-mini-changes/1", "session": "r7"}`), 0o644)
	git("add", "-A")
	git("commit", "-qm", "init")
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "r7", repo
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), &bytes.Buffer{})
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "three"})
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 3\n"), 0o644)
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": k8s}, "tool_response": map[string]any{"type": "update"}})
	send(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "git commit -am three"}})
	staged := git("diff", "--cached", "--name-status")
	if !strings.Contains(staged, "A\t"+RepoDir+"/r7"+RepoExt) || !strings.Contains(staged, "D\t"+RepoDir+"/r7.json") {
		t.Errorf("the session's record should be moved to r7%s:\n%s", RepoExt, staged)
	}
	if RepoExt == ".json" || RepoExt == ".yaml" || RepoExt == ".yml" {
		t.Errorf("a record named %s is read as a manifest", RepoExt)
	}
	var sessions []string
	for _, r := range RepoRecords(repo) {
		sessions = append(sessions, r.Session)
	}
	if strings.Join(sessions, " ") != "old1 r7" {
		t.Errorf("records read: %v, want the older .json one and the new one", sessions)
	}
}
