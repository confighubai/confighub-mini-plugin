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

// Between two commits: an agent changed the replicas, with a reason, and a
// person changed the log level and a password by hand. The review names each
// value, the agent's reason, the commit message for the person's, and never a password;
// in Markdown, for a pull request, the request itself is left out.
func TestReview(t *testing.T) {
	cfg, repo := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	t.Setenv(AskEnv, "1")
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	k8s, env := filepath.Join(repo, "api.yaml"), filepath.Join(repo, ".env")
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o644)
	_ = os.WriteFile(env, []byte("LOG_LEVEL=warn\nDB_PASSWORD=first-secret\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644)
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "start")
	base := git("rev-parse", "HEAD")

	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "agent1", repo
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "The sale needs four replicas; the private customer list is in the ticket"})
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 4\n"), 0o644)
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 4"}})
	send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done.\n\nReasons:\n- api.yaml Deployment/api/spec.replicas: four for the sale"})
	_ = os.WriteFile(env, []byte("LOG_LEVEL=debug\nDB_PASSWORD=second-secret\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main // changed\n"), 0o644)
	git("commit", "-qam", "sale")

	var text, md bytes.Buffer
	defer func() { t.Logf("text:\n%s\nmarkdown:\n%s", text.String(), md.String()) }()
	if err := Review([]string{"--dir", repo, "--base", base, "--head", "HEAD"}, &text); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"api.yaml (Kubernetes)", "Deployment/api/spec.replicas", "2 → 4", "why: four for the sale", "LOG_LEVEL", "warn → debug", "why: commit ", ": sale", "DB_PASSWORD", "it looks like a credential"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("the review lacks %q:\n%s", want, text.String())
		}
	}
	if err := Review([]string{"--dir", repo, "--base", base, "--head", "HEAD", "--markdown"}, &md); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| `Deployment/api/spec.replicas` | 2 → 4 | four for the sale |", "| `LOG_LEVEL` | warn → debug | commit ", PluginURL} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("the Markdown lacks %q:\n%s", want, md.String())
		}
	}
	for _, never := range []string{"secret", "main.go"} {
		if strings.Contains(text.String()+md.String(), never) {
			t.Errorf("the review shows %q:\n%s\n%s", never, text.String(), md.String())
		}
	}
	if strings.Contains(md.String(), "private customer list") {
		t.Errorf("the request is in the Markdown for a pull request:\n%s", md.String())
	}
}

// On a CI runner there is no record but the repository's: an agent kept its
// record in the commit, and the review, run with an empty cub configuration,
// gives the agent's reason from it.
func TestReviewFromTheRepository(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	t.Setenv(AskEnv, "1")
	t.Setenv(RepoEnv, "1")
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	k8s := filepath.Join(repo, "api.yaml")
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o644)
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "start")
	base := git("rev-parse", "HEAD")
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "agent1", repo
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "four replicas for the sale"})
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 4\n"), 0o644)
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": k8s, "old_string": "replicas: 2", "new_string": "replicas: 4"}})
	send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done.\n\nReasons:\n- api.yaml Deployment/api/spec.replicas: four for the sale"})
	git("add", "-A")
	git("commit", "-qm", "sale")
	if !strings.Contains(git("show", "--name-only", "HEAD"), RepoDir+"/") {
		t.Fatal("the record is not in the commit")
	}

	for _, r := range RepoRecords(Project(repo)) {
		for _, f := range r.Files {
			if f.File != "api.yaml" {
				t.Errorf("the record in the repository names the file %q, not as Git does", f.File)
			}
		}
	}
	t.Setenv("CUB_CONFIG", t.TempDir()) // the runner: no record of its own
	var md bytes.Buffer
	if err := Review([]string{"--dir", repo, "--base", base, "--head", "HEAD", "--markdown"}, &md); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "| `Deployment/api/spec.replicas` | 2 → 4 | four for the sale |") || strings.Contains(md.String(), ".cub-mini") {
		t.Errorf("the review does not give the reason from the repository's record:\n%s", md.String())
	}
}
