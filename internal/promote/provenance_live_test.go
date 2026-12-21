package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func TestProposalSourceMatchesRetainedSnapshotOnAHub(t *testing.T) {
	h := newBareStarterHub(t, "proposalsource")
	app := h.app("example", map[string]string{".env": "RATE=70\n"})
	gitForTest(t, app, "init", "-q")
	gitForTest(t, app, "add", ".env")
	gitForTest(t, app, "commit", "-qm", "Initial settings")
	head := gitForTest(t, app, "rev-parse", "HEAD")
	h.adopt(app)
	h.approveLive("example", "adopt")
	if err := os.WriteFile(filepath.Join(app, ".env"), []byte("RATE=30\n"), 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(h.dir, "input.tar")
	if output, err := runCmd("tar", "-cf", archive, "-C", app, ".env"); err != nil {
		t.Fatalf("retain upload input: %v: %s", err, output)
	}
	bytes, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	digest := cubclient.SHA(bytes)
	withOutput := func(label string, run func() error) string {
		t.Helper()
		var err error
		out := capture(t, func() { err = run() })
		if err != nil {
			t.Fatalf("%s: %v\n%s", label, err, out)
		}
		return out
	}
	uploaded := withOutput("upload", func() error {
		return Upload(h.cub, []string{app, "--component", "example", "--change-desc", "Lower the retry rate", "--snapshot-id", "tar-sha256:" + digest})
	})
	_, order, ok := strings.Cut(uploaded, " mini approve ")
	names := strings.Fields(order)
	if !ok || len(names) != 1 || !strings.HasPrefix(names[0], "example-base/upload-") {
		t.Fatalf("upload did not report an exact order: %s", uploaded)
	}
	waiting := withOutput("waiting", func() error { return Waiting(h.cub, []string{"--all"}) })
	approved := withOutput("approved", func() error {
		return Approve(h.cub, []string{names[0], "--yes", "--note", "The fixture owner read the proposal"})
	})
	for _, output := range []string{waiting, approved} {
		if strings.Count(output, "Proposal source:") != 1 || !strings.Contains(output, head) ||
			!strings.Contains(output, digest) || !strings.Contains(output, "working tree dirty") {
			t.Fatalf("proposal source does not name the retained dirty input exactly once: %s", output)
		}
	}
	if h.values("example-live")["RATE"] != "30" {
		t.Fatal("the exact approved change did not reach the live copy")
	}
}
