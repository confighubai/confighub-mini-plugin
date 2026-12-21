package hub

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A command that only reads the hub goes ahead against a hub elsewhere with
// nobody to answer, as in a CI job; one that writes does not.
func TestGuardHubLetsACheckRead(t *testing.T) {
	cub := filepath.Join(t.TempDir(), "cub")
	script := "#!/bin/sh\necho '{\"name\":\"ci\",\"coordinate\":{\"serverURL\":\"https://hub.example.com\"}}'\n"
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONTEXT", "ci")
	t.Setenv("CUB_CONTEXT_SOURCE", "")
	t.Setenv("CUB_CONFIG", t.TempDir())
	if err := guardHub(cub, []string{"copy", "ci-review", "--variant", "live", "--check-git", "repo"}); err != nil {
		t.Errorf("a check was stopped: %v", err)
	}
	if err := guardHub(cub, []string{"copy", "ci-review", "--variant", "live", "--from-git", "repo"}); err == nil {
		t.Errorf("a write to a hub elsewhere went ahead unasked")
	}
}

// A hub elsewhere that is also the current context is written to when the
// command names it with --context, as the refusal says to do, even though cub
// exports the current context as CUB_CONTEXT and sets no CUB_CONTEXT_SOURCE.
// Without --context it is still refused.
func TestGuardHubAcceptsTheCurrentContextNamedWithContextFlag(t *testing.T) {
	cub := filepath.Join(t.TempDir(), "cub")
	script := "#!/bin/sh\necho '{\"name\":\"shared\",\"coordinate\":{\"serverURL\":\"https://hub.example.com\"}}'\n"
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONTEXT", "shared")
	t.Setenv("CUB_CONTEXT_SOURCE", "")
	t.Setenv("CUB_CONFIG", t.TempDir())
	was := parentCommand
	defer func() { parentCommand = was }()
	args := []string{"upload", "app"}

	parentCommand = func() string { return "/usr/local/bin/cub mini upload app" }
	if err := guardHub(cub, args); err == nil {
		t.Errorf("a write to the current hub elsewhere went ahead without naming it")
	}
	for _, line := range []string{
		"/usr/local/bin/cub --context shared mini upload app",
		"cub --context=shared mini upload app",
	} {
		parentCommand = func() string { return line }
		if err := guardHub(cub, args); err != nil {
			t.Errorf("%q was refused: %v", line, err)
		}
	}
	parentCommand = func() string { return "cub --context other mini upload app" }
	if err := guardHub(cub, args); err == nil {
		t.Errorf("naming a different context let a write to the current one through")
	}
	// ps joins the arguments, so words inside a value after the command look
	// like flags: only cub's own flags, before the plugin's name, name a hub.
	for _, line := range []string{
		`cub mini set app replicas 2 --change-desc Document --context shared in the runbook`,
		`cub mini upload app --change-desc see --context=shared`,
	} {
		parentCommand = func() string { return line }
		if err := guardHub(cub, args); err == nil {
			t.Errorf("%q went ahead: the words are in a value, not a flag", line)
		}
	}
}

// A command whose input is /dev/null, as a script's or an agent's is, is not
// asked whether to write to a hub elsewhere: nobody is there to answer.
func TestGuardHubDoesNotAskNull(t *testing.T) {
	cub := filepath.Join(t.TempDir(), "cub")
	script := "#!/bin/sh\necho '{\"name\":\"shared\",\"coordinate\":{\"serverURL\":\"https://hub.example.com\"}}'\n"
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONTEXT", "shared")
	t.Setenv("CUB_CONTEXT_SOURCE", "")
	t.Setenv("CUB_CONFIG", t.TempDir())
	was := parentCommand
	defer func() { parentCommand = was }()
	parentCommand = func() string { return "cub mini upload app" }
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	stdin, stderr := os.Stdin, os.Stderr
	r, w, _ := os.Pipe()
	os.Stdin, os.Stderr = null, w
	err = guardHub(cub, []string{"upload", "app"})
	terminal := stdinIsTerminal()
	w.Close()
	os.Stdin, os.Stderr = stdin, stderr
	said, _ := io.ReadAll(r)
	if err == nil || strings.Contains(string(said), "Write there?") {
		t.Errorf("asked /dev/null: %q, %v", said, err)
	}
	if terminal {
		t.Errorf("/dev/null was taken for a terminal")
	}
}
