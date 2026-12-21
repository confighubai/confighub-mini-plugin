package journal

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A reviewed pull request set 4 replicas with a reason; weeks later another
// sets 2. The review says what the value was, who set it, and why.
func TestReviewSaysWhyAReplacedValueWasSet(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(who, message string) {
		git("add", "-A")
		git("-c", "user.name="+who, "-c", "user.email=x@example.com", "commit", "-qm", message)
	}
	deploy := func(replicas, memory string) string {
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: " + replicas +
			"\n  template:\n    spec:\n      containers:\n      - name: api\n        resources: {limits: {memory: " + memory + "}}\n"
	}
	git("init", "-q")
	write("deploy.yaml", deploy("2", "256Mi"))
	commit("Ivan", "The shop's api")
	write("deploy.yaml", deploy("4", "256Mi"))
	commit("Dan", "Scale the api for the sale\n\nReasons:\ndeploy.yaml Deployment/api/spec.replicas: Black Friday, ~3x normal traffic")
	write("other.yaml", "a: 1\n")
	commit("Ivan", "Something else")
	base := git("rev-parse", "HEAD")
	write("deploy.yaml", deploy("2", "512Mi"))

	var out bytes.Buffer
	if err := Review([]string{"--dir", root, "--base", base, "--markdown"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "| What it was, and why |") {
		t.Fatalf("no column for what each value was:\n%s", text)
	}
	if !strings.Contains(text, " by Dan on ") || !strings.Contains(text, ": Black Friday, ~3x normal traffic |") {
		t.Errorf("the replicas should say Dan set 4 for Black Friday:\n%s", text)
	}
	if !strings.Contains(text, "**This change undoes 1 earlier change:**") || !strings.Contains(text, "`Deployment/api/spec.replicas` goes back to 2, undoing ") {
		t.Errorf("putting the replicas back to 2 undoes Dan's commit, and says so first:\n%s", text)
	}
	if strings.Contains(text, "resources.limits.memory` goes back") {
		t.Errorf("a value set when the file was made is replaced, not undone:\n%s", text)
	}
	if !strings.Contains(text, "256Mi since commit ") || !strings.Contains(text, " by Ivan on ") || !strings.Contains(text, ": The shop's api |") {
		t.Errorf("the memory should say it was set when the file was made:\n%s", text)
	}

	out.Reset()
	if err := Review([]string{"--dir", root, "--base", base}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "it was 4 since ") {
		t.Errorf("the plain review should say it too:\n%s", out.String())
	}
}

// An agent scaled the api to 4 on the cluster, and its record is in the
// repository. A pull request that changes only the image, in a file that still
// says 2, puts the 4 back to 2 when it is deployed; the review says so first.
func TestReviewSaysWhatDeployingWouldUndoOnTheCluster(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	write := func(name, text string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	deploy := func(image string) string {
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n  template:\n    spec:\n      containers:\n      - name: api\n        image: " + image + "\n"
	}
	write("deploy.yaml", deploy("shop/api:1.0"))
	write(RepoDir+"/s1"+RepoExt, `{"format": "cub-mini-changes/1", "session": "s1", "from": "2026-10-24T10:00:00Z", "to": "2026-10-24T10:01:00Z",
  "direct": [{"tool": "kubectl", "command": "kubectl scale deployment api --replicas=4", "changes": true,
    "values": [{"path": "Deployment/api/spec.replicas", "new": "4", "reason": "Friday's flash sale"}]}]}`)
	git("init", "-q")
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "start")
	base := git("rev-parse", "HEAD")
	write("deploy.yaml", deploy("shop/api:1.1"))

	var out bytes.Buffer
	if err := Review([]string{"--dir", root, "--base", base, "--markdown"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	want := "- `deploy.yaml` has `Deployment/api/spec.replicas` at 2; an agent set it to 4 on the cluster with `kubectl scale deployment api --replicas=4`"
	if !strings.Contains(text, want) || !strings.Contains(text, "Why it was set: Friday's flash sale") {
		t.Errorf("the review should say deploying puts the sale's 4 back to 2:\n%s", text)
	}
	if i, j := strings.Index(text, "This change undoes"), strings.Index(text, "| Value |"); i < 0 || j < i {
		t.Errorf("the undo comes before the values:\n%s", text)
	}
}
