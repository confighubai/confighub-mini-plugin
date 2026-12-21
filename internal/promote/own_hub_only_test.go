package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Another run's hub on the same machine is not this configuration's hub: with
// no context named, a command says which hub it needs and does not pick up the
// stranger's, however plain its runtime file is.
func TestACommandIgnoresAForeignHub(t *testing.T) {
	foreign := t.TempDir()
	root := filepath.Join(foreign, "servers", "other")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "runtime.json"), []byte(`{"format":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "")
	_, err := hubClient("cub")
	if err == nil || !strings.Contains(err.Error(), "must say which hub") {
		t.Errorf("a command with no hub of its own did not say so: %v", err)
	}
}
