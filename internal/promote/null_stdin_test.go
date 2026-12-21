package promote

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// stdinFromNull gives the test /dev/null as standard input, as a script or an
// agent's shell does: a character device, and no terminal.
func stdinFromNull(t *testing.T) {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	was := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = was; f.Close() })
}

func captureErr(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	was := os.Stderr
	os.Stderr = w
	f()
	w.Close()
	os.Stderr = was
	b, _ := io.ReadAll(r)
	return string(b)
}

// approve with its input from /dev/null finds no terminal and asks nothing:
// it says to run it again with --yes, and does not wait for an answer.
func TestApproveDoesNotAskNull(t *testing.T) {
	stdinFromNull(t)
	var err error
	said := capture(t, func() { _, err = ask(approveQuestion([]string{"api-live"})) })
	if err == nil || !strings.Contains(err.Error(), "there is no terminal here to ask you") || strings.Contains(said, "[y/N]") {
		t.Errorf("asked /dev/null: %q, %v", said, err)
	}
}

// copy's yes-or-no question is not put to /dev/null.
func TestCopyDoesNotAskNull(t *testing.T) {
	stdinFromNull(t)
	var yes bool
	said := capture(t, func() { yes = confirm("Write it?") })
	if yes || strings.Contains(said, "Write it?") {
		t.Errorf("asked /dev/null: %q, %v", said, yes)
	}
}

// A secret's value read from /dev/null is not asked for with a prompt.
func TestSecretDoesNotPromptNull(t *testing.T) {
	stdinFromNull(t)
	var err error
	said := captureErr(t, func() {
		err = setSecret(cubclient.Client{Cub: "/nonexistent", Context: "hub"}, t.TempDir(), "api", "live", "API_PASSWORD", "why", true)
	})
	if strings.Contains(said, "The value of") || err == nil {
		t.Errorf("prompted /dev/null: %q, %v", said, err)
	}
}

// Taking a later version from /dev/null says the command that takes it,
// rather than asking.
func TestTakeLaterDoesNotAskNull(t *testing.T) {
	stdinFromNull(t)
	var yes bool
	said := capture(t, func() { yes = takeAnswer("cub mini promote api-live") })
	if yes || strings.Contains(said, "[y/N]") || !strings.Contains(said, "To take this:\n  cub mini promote api-live") {
		t.Errorf("asked /dev/null: %q, %v", said, yes)
	}
}

// back-to-git names CHANGES.md once among what it wrote.
func TestBackToGitNamesWhatItWroteOnce(t *testing.T) {
	for written, want := range map[string]string{
		"kustomization.yaml,CHANGES.md": "Wrote kustomization.yaml and CHANGES.md into overlays/prod",
		"web.yaml,namespace.yaml":       "Wrote web.yaml, namespace.yaml and CHANGES.md into overlays/prod",
		"CHANGES.md":                    "Wrote CHANGES.md into overlays/prod",
	} {
		if got := wroteSaid(strings.Split(written, ","), "overlays/prod"); got != want {
			t.Errorf("%s: %q, not %q", written, got, want)
		}
	}
}
