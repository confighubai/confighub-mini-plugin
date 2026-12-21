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

// Capture the starting commit before the agent changes anything, retain it
// after later commits and sessions, and share it without sharing the request.
func TestStartingPointSurvivesLaterWork(t *testing.T) {
	project := t.TempDir()
	cfg := t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", project, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	file := filepath.Join(project, ".env")
	if err := os.WriteFile(file, []byte("LIMIT=20\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".env")
	git("commit", "-qm", "template")
	start := git("rev-parse", "HEAD")
	git("remote", "add", "origin", "https://user:private-password@example.com/team/app.git?token=private-token#private-fragment")
	send := func(id, name, prompt string) {
		b, _ := json.Marshal(event{Session: id, Cwd: project, Event: name, Prompt: prompt})
		Hook(bytes.NewReader(b), io.Discard)
	}
	send("first", "UserPromptSubmit", "a private request")
	if err := os.WriteFile(file, []byte("LIMIT=40\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".env")
	git("commit", "-qm", "own change")
	send("second", "UserPromptSubmit", "keep working")
	var out bytes.Buffer
	if err := Changes([]string{"--dir", project, "--all"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Starting point:", "example.com/team/app", start, "first observed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q: %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), git("rev-parse", "HEAD")) {
		t.Errorf("starting point was replaced: %s", out.String())
	}
	if !Verify(project, io.Discard) {
		t.Fatal("starting point is not signed and verifiable")
	}
	// The opt-in repository record carries provenance, never the private prompt.
	s := session{dir: filepath.Join(Dir(), key(project), "second"), project: project}
	if err := s.add(Entry{What: "change", File: ".env", Kind: "env", Values: []Value{{Path: "LIMIT", Old: "20", New: "40"}}}); err != nil {
		t.Fatal(err)
	}
	rel, err := s.writeRepoRecord()
	if err != nil {
		t.Fatal(err)
	}
	shared, err := os.ReadFile(filepath.Join(project, rel))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(shared, []byte(start)) || bytes.Contains(shared, []byte("private request")) {
		t.Fatalf("shared record: %s", shared)
	}
	// A second machine learns the earlier starting point from that record.
	t.Setenv("CUB_CONFIG", t.TempDir())
	send("recipient", "UserPromptSubmit", "work from the shared app")
	if o := localOrigin(project); o == nil || o.Commit != start {
		t.Fatalf("recipient's origin: %+v", o)
	}
	t.Setenv("CUB_CONFIG", cfg)
	// A changed metadata file must fail verification too.
	path := filepath.Join(Dir(), key(project), "origin.record")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private-password", "private-token", "private-fragment"} {
		if bytes.Contains(b, []byte(secret)) {
			t.Errorf("origin kept %s", secret)
		}
	}
	if err := os.WriteFile(path, bytes.ReplaceAll(b, []byte("team/app"), []byte("other/app")), 0o600); err != nil {
		t.Fatal(err)
	}
	if Verify(project, io.Discard) {
		t.Fatal("tampered starting point passed verification")
	}
}

func TestOriginRepositoryRemovesTransportCredentials(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:acme/app.git":                            "github.com/acme/app",
		"ssh://git:password@host:2222/acme/app.git?token=secret": "host:2222/acme/app",
		"https://user:password@host/acme/app.git#secret":         "host/acme/app",
		"/home/person/private/app":                               "",
		"file:///home/person/private/app":                        "",
		"ext::malicious":                                         "",
	} {
		if got := originRepository(remote); got != want {
			t.Errorf("%q: %q, want %q", remote, got, want)
		}
	}
}

func TestNewAppStartingPointCanBeForgotten(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	b, _ := json.Marshal(event{Session: "new", Cwd: project, Event: "UserPromptSubmit", Prompt: "build a booking app"})
	Hook(bytes.NewReader(b), io.Discard)
	var out bytes.Buffer
	if err := Changes([]string{"--dir", project}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no Git revision was available") {
		t.Fatalf("%s", out.String())
	}
	if err := Changes([]string{"--dir", project, "--forget"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(Dir(), key(project), "origin.record")); !os.IsNotExist(err) {
		t.Fatalf("origin survived forget: %v", err)
	}
}

// A minimal Linux machine may have no Git executable. Missing metadata must
// remain unknown, rather than claiming a repository has no earlier history.
func TestStartingPointWithGitUnavailable(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("PATH", t.TempDir())
	b, _ := json.Marshal(event{Session: "no-git", Cwd: project, Event: "UserPromptSubmit", Prompt: "work on this app"})
	Hook(bytes.NewReader(b), io.Discard)
	var out bytes.Buffer
	if err := Changes([]string{"--dir", project}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no Git revision was available") {
		t.Fatalf("%s", out.String())
	}
	if !Verify(project, io.Discard) {
		t.Fatal("metadata on a machine without Git did not verify")
	}
}
