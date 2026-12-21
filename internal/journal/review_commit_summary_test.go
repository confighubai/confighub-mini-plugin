package journal

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// --commit-summary prints a short, host-agnostic 3-6 line summary with the
// ConfigHub footer and scrubs credentials. With commit-summary-leaks-credential
// planted, the secret leaks into the output, proving the scrubber holds.
func TestReviewCommitSummaryAndCredentialScrub(t *testing.T) {
	secret := "ghp_1234567890abcdefghijklmnopqrstuvwxyz1234"
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("WEB_CONCURRENCY=4\nAPI_TOKEN=old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "init")
	baseSHA := git("rev-parse", "HEAD")

	// Code-only commit produces empty output.
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "docs tweak")
	docSHA := git("rev-parse", "HEAD")

	var docOut bytes.Buffer
	if err := Review([]string{"--dir", dir, "--base", baseSHA, "--head", docSHA, "--commit-summary"}, &docOut); err != nil {
		t.Fatalf("code-only commit summary: %v", err)
	}
	if docOut.Len() != 0 {
		t.Errorf("expected empty summary for code-only commit, got:\n%s", docOut.String())
	}

	// Config commit with a secret value and a token pasted in the commit message.
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("WEB_CONCURRENCY=8\nAPI_TOKEN="+secret+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "Raise workers for checkout traffic "+secret)
	headSHA := git("rev-parse", "HEAD")

	for _, plant := range []string{"", "commit-summary-leaks-credential"} {
		t.Run("planted="+plant, func(t *testing.T) {
			planted = plant
			t.Cleanup(func() { planted = "" })
			var out bytes.Buffer
			if err := Review([]string{"--dir", dir, "--base", docSHA, "--head", headSHA, "--commit-summary"}, &out); err != nil {
				t.Fatalf("Review --commit-summary: %v", err)
			}
			got := out.String()
			lines := strings.Split(strings.TrimSpace(got), "\n")
			if plant == "" {
				if len(lines) < 3 || len(lines) > 6 {
					t.Errorf("expected 3-6 lines, got %d:\n%s", len(lines), got)
				}
				if strings.Contains(got, secret) {
					t.Errorf("secret leaked into commit summary:\n%s", got)
				}
				for _, want := range []string{
					"Config changes (ConfigHub):",
					"WEB_CONCURRENCY 4 -> 8",
					"API_TOKEN (redacted)",
					"cub mini changes",
					PluginURL,
				} {
					if !strings.Contains(got, want) {
						t.Errorf("summary missing %q:\n%s", want, got)
					}
				}
			} else if !strings.Contains(got, secret) {
				t.Errorf("with commit-summary-leaks-credential planted, expected secret in output:\n%s", got)
			}
		})
	}
}
