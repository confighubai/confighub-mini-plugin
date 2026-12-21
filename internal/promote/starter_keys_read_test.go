package promote

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// A starter that fits an app because a file sets one of its keys has to fit
// on a file adopt reads: otherwise adopt finds no settings, or replaces the
// person's value with the starter's default, since it never saw it.
func TestEachStarterKeyItLooksForIsInAFileAdoptReads(t *testing.T) {
	manifests, err := starter.LoadDir(filepath.Join("..", "..", "starters"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range manifests {
		defaults := map[string]bool{}
		for _, d := range m.Defaults {
			defaults[d.Key] = true
		}
		for _, k := range m.LooksFor.Keys {
			if !defaults[k.Key] {
				continue
			}
			dir := t.TempDir()
			p := filepath.Join(dir, filepath.FromSlash(k.File))
			os.MkdirAll(filepath.Dir(p), 0o700)
			if err := os.WriteFile(p, []byte(k.Key+"=7\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if matches := starter.Detect([]*starter.Manifest{m}, starter.Inputs{Dir: dir}); len(matches) == 0 || !matches[0].Matched {
				t.Errorf("%s does not fit a folder whose %s sets %s", m.Starter, k.File, k.Key)
				continue
			}
			read := false
			for _, s := range readAppFiles(dir).base {
				read = read || s.Key == k.Key && s.Value == "7"
			}
			if !read {
				t.Errorf("%s fits when %s sets %s, but adopt does not read %s", m.Starter, k.File, k.Key, k.File)
			}
		}
	}
}
