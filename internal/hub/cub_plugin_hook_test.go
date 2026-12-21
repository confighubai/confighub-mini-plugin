package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandleCubPluginHookNoEnv(t *testing.T) {
	t.Setenv(cubPluginEnvHook, "")
	t.Setenv(cubPluginEnvDir, "")
	handled, err := HandleCubPluginHook()
	if handled || err != nil {
		t.Fatalf("HandleCubPluginHook() = (%v, %v); want (false, nil)", handled, err)
	}
}

func TestHandleCubPluginHookMissingDir(t *testing.T) {
	t.Setenv(cubPluginEnvHook, "install")
	t.Setenv(cubPluginEnvDir, "")
	handled, err := HandleCubPluginHook()
	if !handled || err == nil {
		t.Fatalf("HandleCubPluginHook() = (%v, %v); want (true, error)", handled, err)
	}
}

func TestHandleCubPluginHookWritesSixNounManifest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(cubPluginEnvHook, "install")
	t.Setenv(cubPluginEnvDir, dir)

	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = []string{filepath.Join(dir, "mini")}

	handled, err := HandleCubPluginHook()
	if !handled || err != nil {
		t.Fatalf("HandleCubPluginHook() = (%v, %v); want (true, nil)", handled, err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, cubPluginManifestFileName))
	if err != nil {
		t.Fatalf("read cub-plugin.yaml: %v", err)
	}
	text := string(raw)

	for _, noun := range []string{"mini", "env", "bundle", "agent", "repo", "local"} {
		want := "  - name: " + noun + "\n"
		if !strings.Contains(text, want) {
			t.Errorf("manifest missing command %q:\n%s", noun, text)
		}
		if !strings.Contains(text, "    args: ["+noun+"]\n") {
			t.Errorf("manifest missing args for %q:\n%s", noun, text)
		}
	}
	if !strings.Contains(text, "    entrypoint: mini\n") {
		t.Errorf("manifest missing entrypoint mini:\n%s", text)
	}
	// Must never collide with confighub/cub-secret or built-in cub nouns.
	for _, forbidden := range []string{"name: secret", "name: inbox", "name: variant", "name: changeorder"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("manifest must not claim %q:\n%s", forbidden, text)
		}
	}
}
