package hub

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The plugin's program names the hub to the package's program as cub names
// it to a plugin: the configuration's current context, when no CUB_CONTEXT
// is set, and never in place of one that is. Without it, each cub mini
// command a person gave the plugin's program, after confighub mini adopt had
// started the hub, refused for want of a context.
func TestThePluginsProgramNamesTheCurrentHub(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the plugin's program")
	}
	plugin := filepath.Join(t.TempDir(), "confighub-plugin")
	if out, err := exec.Command("go", "build", "-o", plugin, "github.com/confighubai/confighub-mini-plugin/cmd/confighub-plugin").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cfg := t.TempDir()
	bin := filepath.Join(cfg, "plugins", "mini", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	cub := "#!/bin/sh\n[ \"$*\" = \"context get -o json\" ] && echo '{\"name\":\"mini\"}'\n"
	app := "#!/bin/sh\necho \"hub: $CUB_CONTEXT\"\n"
	for name, text := range map[string]string{"cub": cub, "confighub-mini-app": app} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(context string) string {
		cmd := exec.Command(plugin, "mini", "waiting")
		cmd.Env = append(os.Environ(), "CUB_CONFIG="+cfg, "CUB_CONTEXT="+context)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got := run(""); got != "❯ cub mini waiting\nhub: mini" {
		t.Fatalf("with no context named, the package's program was told %q, want the current context, mini", got)
	}
	if got := run("chosen"); got != "❯ cub mini waiting\nhub: chosen" {
		t.Fatalf("a context someone named was told as %q", got)
	}
}
