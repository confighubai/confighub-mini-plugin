package promote

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// After an upload, the command that approves what waits names the person's
// short cub: plain cub with no launcher, never the package's path, and the
// launcher, which runs in a new terminal as printed, once there is one.
func TestTheUploadsApproveCommandRunsInANewTerminal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	config := filepath.Join(home, "cfg")
	t.Setenv("CUB_CONFIG", config)
	if got, want := approveForPerson("notes-base", "upload-1"), "  cub mini approve notes-base/upload-1\n"; got != want {
		t.Errorf("with no package the command is %q, not %q", got, want)
	}
	bin := filepath.Join(config, "mini", "confighub-mini-0.10.7-mini.30-darwin-arm64", "bin")
	_ = os.MkdirAll(bin, 0o755)
	_ = os.WriteFile(filepath.Join(bin, "cub"), []byte("#!/bin/sh\n"), 0o755)
	if got, want := approveForPerson("notes-base", "upload-1"), "  cub mini approve notes-base/upload-1\n"; got != want {
		t.Errorf("with a package and no launcher the command is %q, not %q", got, want)
	}
	if err := journal.WriteLauncher(config, filepath.Join(bin, "cub")); err != nil {
		t.Fatal(err)
	}
	if got, want := approveForPerson("notes-base", "upload-1"), "  ~/cfg/mini/cub mini approve notes-base/upload-1\n"; got != want {
		t.Errorf("with the launcher the command is %q, not %q", got, want)
	}
}

// An upload that proposes production's own file settings names the command
// that shows and approves that proposal, as the person runs it in a new
// terminal.
func TestTheFileProposalLineNamesTheApproveCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	config := filepath.Join(home, "cfg")
	t.Setenv("CUB_CONFIG", config)
	bin := filepath.Join(config, "mini", "confighub-mini-0.10.7-mini.30-darwin-arm64", "bin")
	_ = os.MkdirAll(bin, 0o755)
	_ = os.WriteFile(filepath.Join(bin, "cub"), []byte("#!/bin/sh\n"), 0o755)
	if err := journal.WriteLauncher(config, filepath.Join(bin, "cub")); err != nil {
		t.Fatal(err)
	}
	want := "ConfigHub: proposed new values for production's own GREETING. Production keeps its current values until you approve them. To see the change and approve it, in a terminal:\n" +
		"  ~/cfg/mini/cub mini approve greeter-file-proposals/file-1\n"
	if got := fileProposalSaid([]string{"GREETING"}, "greeter-file-proposals/file-1"); got != want {
		t.Errorf("the upload says\n%s\nnot\n%s", got, want)
	}
}
