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
	"time"
)

func TestCloneSelectedAfterFirstRequestIsRetainedAndShared(t *testing.T) {
	project, cfg, template := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(template, "init", "-q")
	os.WriteFile(filepath.Join(template, ".env"), []byte("PORT=3000\n"), 0600)
	git(template, "add", ".")
	git(template, "commit", "-qm", "template")
	start := git(template, "rev-parse", "HEAD")
	send := func(name, command string) {
		input, _ := json.Marshal(map[string]any{"command": command})
		event, _ := json.Marshal(event{Session: "build", Cwd: project, Event: name, Tool: "Bash", Input: input, Prompt: "private build request"})
		Hook(bytes.NewReader(event), io.Discard)
	}
	send("UserPromptSubmit", "")
	git(project, "clone", template, ".")
	// The inspected remote is metadata, not a URL copied from the prompt.
	git(project, "remote", "set-url", "origin", "https://user:private-pass@example.com/starter.git?token=private-token")
	send("PostToolUse", "git clone https://user:private-pass@example.com/starter.git .")
	sources := selectedSources(project)
	if len(sources) != 1 || sources[0].Commit != start || sources[0].Repository != "example.com/starter" {
		t.Fatalf("sources: %+v", sources)
	}
	if origin := localOrigin(project); origin == nil || origin.Commit != "" {
		t.Fatalf("first observed point was replaced: %+v", origin)
	}
	os.WriteFile(filepath.Join(project, ".env"), []byte("PORT=3001\n"), 0600)
	git(project, "add", ".")
	git(project, "commit", "-qm", "own app")
	send("UserPromptSubmit", "")
	if got := selectedSources(project); len(got) != 1 || got[0].Commit != start {
		t.Fatalf("later work changed the source observation: %+v", got)
	}
	s := session{dir: filepath.Join(Dir(), key(project), "build"), project: project}
	rel, err := s.writeRepoRecord()
	if err != nil || rel == "" {
		t.Fatalf("shared record: %s %v", rel, err)
	}
	b, err := os.ReadFile(filepath.Join(project, rel))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private-pass", "private-token", "private build request", template, cfg} {
		if bytes.Contains(b, []byte(secret)) {
			t.Fatalf("shared source contains private material: %s", secret)
		}
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	var out bytes.Buffer
	if err := Changes([]string{"--dir", project, "--repo"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Selected source:") || !strings.Contains(out.String(), start) {
		t.Fatalf("recipient cannot see provenance: %s", out.String())
	}
	t.Setenv("CUB_CONFIG", cfg)
	if !Verify(project, io.Discard) {
		t.Fatal("selected source did not verify")
	}
	files, _ := filepath.Glob(filepath.Join(Dir(), key(project), "source-*.record"))
	data, _ := os.ReadFile(files[0])
	data = bytes.ReplaceAll(data, []byte("example.com/starter"), []byte("other.example/starter"))
	os.WriteFile(files[0], data, 0600)
	if Verify(project, io.Discard) {
		t.Fatal("tampered source verified")
	}
}

func TestSelectedSourceRefusesAmbiguousAndFailedCommands(t *testing.T) {
	for _, command := range []string{"git clone $SOURCE app", "git clone https://example.com/app app && cd app", "cd folder; git clone https://example.com/app .", "git clone https://example.com/app $(pwd)", "gh repo create app --template acme/base"} {
		if kind, _, _ := selectedCheckout(command, t.TempDir()); kind != "" {
			t.Errorf("inferred source for %q", command)
		}
	}
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	// A valid pre-existing checkout must not turn a failed clone into evidence.
	if b, err := exec.Command("git", "-C", project, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	for _, args := range [][]string{{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-qm", "existing"}, {"remote", "add", "origin", "https://example.com/existing"}} {
		if b, err := exec.Command("git", append([]string{"-C", project}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
	}
	input, _ := json.Marshal(map[string]string{"command": "git clone https://example.com/starter.git ."})
	b, _ := json.Marshal(event{Session: "failed", Cwd: project, Event: "PostToolUseFailure", Tool: "Bash", Input: input})
	Hook(bytes.NewReader(b), io.Discard)
	b, _ = json.Marshal(event{Session: "failed", Cwd: project, Event: "PostToolUse", Tool: "Bash", Input: input, Response: json.RawMessage(`{"exit_code":1}`)})
	Hook(bytes.NewReader(b), io.Discard)
	if len(selectedSources(project)) != 0 {
		t.Fatal("failed command was recorded as a checkout")
	}
}

func TestTemplateCoordinatesAreRecordedWithoutGuessingItsRevision(t *testing.T) {
	kind, target, template := selectedCheckout("gh repo create acme/new-app --template acme/starter --clone", "/work")
	if kind != "gh repo create --template" || target != "/work/new-app" || template != "github.com/acme/starter" {
		t.Fatalf("%q %q %q", kind, target, template)
	}
}

func TestNestedSelectedSourceSurvivesOpeningCheckoutAndSharing(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	child := filepath.Join(project, "app")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-qm", "template"}, {"remote", "add", "origin", "https://example.com/new-app"}} {
		if b, err := exec.Command("git", append([]string{"-C", child}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
	}
	s := session{project: project}
	for range 2 {
		if err := s.recordSelectedSource("gh repo create app --template acme/starter --clone", project, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	outer, inner := selectedSources(project), selectedSources(child)
	if len(outer) != 1 || len(inner) != 1 || outer[0].Checkout != "app" || inner[0].Checkout != "." || inner[0].Template != "github.com/acme/starter" {
		t.Fatalf("outer %+v inner %+v", outer, inner)
	}
	// Local metadata stays local until repository recording is explicitly used.
	var out bytes.Buffer
	if err := Changes([]string{"--dir", child, "--repo"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Selected source:") {
		t.Fatalf("local source leaked into --repo: %s", out.String())
	}
	s = session{project: child, dir: filepath.Join(Dir(), key(child), "share")}
	if rel, err := s.writeRepoRecord(); err != nil || rel == "" {
		t.Fatalf("%s %v", rel, err)
	}
	records := RepoRecords(child)
	if len(records) != 1 || records[0].From.IsZero() || len(records[0].Sources) != 1 {
		t.Fatalf("shared: %+v", records)
	}
	// A child symlink out of the project is not a selected checkout in it.
	outside := t.TempDir()
	if err := os.Symlink(child, filepath.Join(outside, "app")); err != nil {
		t.Fatal(err)
	}
	if err := (session{project: outside}).recordSelectedSource("git clone https://example.com/app app", outside, time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(selectedSources(outside)) != 0 {
		t.Fatal("outside checkout was recorded")
	}
	// Missing immutable metadata is detected while its signature remains.
	files, _ := filepath.Glob(filepath.Join(Dir(), key(child), "source-*.record"))
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	if Verify(child, io.Discard) {
		t.Fatal("deleted source verified")
	}
}
