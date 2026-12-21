package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestKustomizeAdoptSaysWhatItKeepsInPlainWords is what adopt and its dry run
// print for a Kustomize repository, line by line, word for word.
func TestKustomizeAdoptSaysWhatItKeepsInPlainWords(t *testing.T) {
	needsRenderer(t)
	dir := filepath.Join(t.TempDir(), "orders")
	for path, text := range kustomizeFixture {
		p := filepath.Join(dir, path)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": rendered(t, filepath.Join(dir, "overlays/prod"))}
	cub, _ := hubStandIn(t, "orders", copies)
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "orders", "--dry-run"}) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s", said)
	for _, want := range []string{
		"Nothing was changed. Without --dry-run, ConfigHub would keep orders's configuration, as kustomize renders it from base, with overlays/staging for staging and overlays/prod for production:\n",
		"  It would keep three copies of it: orders-base, the base's manifests that staging and production start from (",
		"); orders-staging; and orders-live, for production.\n",
		"  Staging would have the base's manifests, with its own values from overlays/staging: ",
		"  Production would hold everything overlays/prod renders, with its own values from overlays/prod: ",
		", so nothing would wait for your approval.\n",
		"  Then it would read each copy back and compare it with what its folder renders. If one differs, it removes what it made and adopts nothing.\n",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the dry run does not say %q:\n%s", want, said)
		}
	}
	said = capture(t, func() { err = Adopt(cub, []string{dir, "--name", "orders"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, said)
	}
	t.Logf("%s", said)
	for _, want := range []string{
		"ConfigHub now keeps orders's configuration, as kustomize renders it from base, with overlays/staging for staging and overlays/prod for production. Your files are unchanged.\n",
		"  It keeps three copies of it: orders-base, the base's manifests that staging and production start from (",
		"  Staging has the base's manifests now, with its own values from overlays/staging: ",
		"  Production has everything overlays/prod renders, with its own values from overlays/prod: ",
		"  To write each copy's manifests out as ConfigHub holds them: cub mini copies orders --to DIR\n",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("adopt does not say %q:\n%s", want, said)
		}
	}
}
