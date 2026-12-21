package promote

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stderrOf runs f and returns what it wrote to standard error.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	f()
	os.Stderr = old
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

// Agents copy --yes from cub mini approve. Promote does not ask before it
// runs, so --yes changes nothing there; it is taken, not refused.
func TestPromoteTakesYes(t *testing.T) {
	var err error
	stderrOf(t, func() { err = Mini("/no/such/cub", []string{"api-live", "--yes"}) })
	if err == nil || strings.Contains(err.Error(), "no flag") {
		t.Fatalf("cub mini promote api-live --yes: %v", err)
	}
}

// The help lists each flag with what it does: -o as cub writes it, --yes with
// why it changes nothing, and no flag with an empty description.
func TestPromoteHelpSaysWhatEachFlagDoes(t *testing.T) {
	help := stderrOf(t, func() { _ = Mini("/no/such/cub", []string{"--help"}) })
	for _, want := range []string{
		"  -o VALUE ",
		"  --yes                  changes nothing: promote does not ask before it promotes. --dry-run shows what it would do first\n",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("the help has no %q:\n%s", want, help)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(help), "\n")[1:] {
		if strings.Contains(line, "--o ") || strings.TrimSpace(line[min(len(line), 25):]) == "" {
			t.Errorf("the help line %q has no description or the wrong dash", line)
		}
	}
}

func TestReasonAliasParityAndConflicts(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "test")

	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"set --reason", func() error { return Set("/no/such/cub", []string{"fly52", "A=B", "--reason", "why"}) }},
		{"upload --reason", func() error { return Upload("/no/such/cub", []string{t.TempDir(), "--reason", "why"}) }},
		{"adopt --reason", func() error { return Adopt("/no/such/cub", []string{t.TempDir(), "--reason", "why"}) }},
		{"rollback --change-desc", func() error { return Rollback("/no/such/cub", []string{"fly52", "--change-desc", "why"}) }},
		{"refuse --change-desc", func() error { return Refuse("/no/such/cub", []string{"fly52", "--change-desc", "why"}) }},
	} {
		err := tc.run()
		if err == nil || strings.Contains(err.Error(), "no flag") {
			t.Errorf("%s: unexpected flag error %v", tc.name, err)
		}
	}

	// Conflicting values for --change-desc and --reason are rejected cleanly.
	err := Set("/no/such/cub", []string{"fly52", "A=B", "--change-desc", "first", "--reason", "second"})
	if err == nil || !strings.Contains(err.Error(), "pass only one") {
		t.Errorf("conflicting reason flags: got %v", err)
	}
	// Identical values are accepted cleanly without flag errors.
	err = Set("/no/such/cub", []string{"fly52", "A=B", "--change-desc", "same", "--reason", "same"})
	if err == nil || strings.Contains(err.Error(), "pass only one") || strings.Contains(err.Error(), "no flag") {
		t.Errorf("matching reason flags: got %v", err)
	}
}

func TestAdoptedComponentAndAppNamedForUploadFiles(t *testing.T) {
	appDir := filepath.Join(t.TempDir(), "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(appDir, ".env")
	if err := os.WriteFile(envFile, []byte("APP_SUPPORT_HOURS=Weekdays\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, ".confighub-app"), []byte("fly52\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := adoptedComponent(appDir); got != "fly52" {
		t.Errorf("adoptedComponent(dir) = %q, want fly52", got)
	}
	if got := adoptedComponent(envFile); got != "fly52" {
		t.Errorf("adoptedComponent(file) = %q, want fly52", got)
	}
	if got := AppNamed("upload", []string{appDir, "--reason", "Daily"}); got != "fly52" {
		t.Errorf("AppNamed(upload dir) = %q, want fly52", got)
	}
	if got := AppNamed("upload", []string{envFile, "--reason", "Daily"}); got != "fly52" {
		t.Errorf("AppNamed(upload .env) = %q, want fly52", got)
	}
	if got := AppNamed("set", []string{"fly52", "APP_SUPPORT_HOURS=Daily", "--reason", "Daily"}); got != "fly52" {
		t.Errorf("AppNamed(set --reason) = %q, want fly52", got)
	}
}
