package notices

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// One notices file goes with the plugin's programs for every platform, so it
// names each module any of them is built from, whichever machine wrote it:
// the root certificates only the Linux programs carry, and the system calls
// only the macOS programs make.
func TestNoticesNameTheModulesOfEveryPlatform(t *testing.T) {
	path := filepath.Join(t.TempDir(), "THIRD_PARTY_LICENSES.txt")
	if _, err := Write(path, "github.com/confighubai/confighub-mini-plugin/cmd/confighub-plugin", "The program", "darwin/arm64", "linux/amd64"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, module := range []string{"golang.org/x/crypto/x509roots/fallback@", "golang.org/x/sys@"} {
		if !strings.Contains(string(b), "\n"+module) {
			t.Errorf("the notices leave out %s", module)
		}
	}
}
