package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The plugin's program hands an arrival to the package's program with the
// hook's event, and shows what that program says: the arrival line, or why
// the hub did not start.
func TestThePluginHandsArrivalToThePackage(t *testing.T) {
	pkg := t.TempDir()
	app := filepath.Join(pkg, "bin", "confighub-mini-app")
	os.MkdirAll(filepath.Dir(app), 0o755)
	seen := filepath.Join(pkg, "seen")
	write := func(answer string) {
		script := "#!/bin/sh\necho \"$*\" > " + seen + "\ncat >> " + seen + "\n" + answer + "\n"
		os.WriteFile(app, []byte(script), 0o755)
	}
	event := syncEvent{Event: "UserPromptSubmit", Session: "s1", Cwd: "/work/app"}

	write(`echo '{"said":"ConfigHub: arrived"}'`)
	said, err := arriveInPackage(pkg, event)
	if err != nil || said != "ConfigHub: arrived" {
		t.Fatalf("said %q, %v", said, err)
	}
	b, _ := os.ReadFile(seen)
	lines := strings.SplitN(string(b), "\n", 2)
	var got syncEvent
	if lines[0] != "mini arrive" || json.Unmarshal([]byte(lines[1]), &got) != nil || got != event {
		t.Errorf("the package's program was run as %q with %q", lines[0], lines[1])
	}

	write(`echo '{"error":"the hub starts in a session started after this folder was prepared"}'`)
	if _, err := arriveInPackage(pkg, event); err == nil || err.Error() != "the hub starts in a session started after this folder was prepared" {
		t.Errorf("the package's refusal came back as %v", err)
	}

	// A package from before arrival was handed over knows no such command.
	write(`echo 'cub mini: unknown command "arrive"' >&2; exit 1`)
	if _, err := arriveInPackage(pkg, event); err == nil || !strings.Contains(err.Error(), "cub mini get") {
		t.Errorf("an older package's failure said %v", err)
	}
}

// What cub mini arrive is handed runs as the package's own hook runs it, and
// only from a whole package.
func TestThePackageRunsAnArrivalItIsHanded(t *testing.T) {
	t.Setenv("CUB_MINI_ARRIVAL", "0")
	event, _ := json.Marshal(syncEvent{Event: "UserPromptSubmit", Session: "s1", Cwd: t.TempDir()})
	var out bytes.Buffer
	arriveHandedOver(t.TempDir(), bytes.NewReader(event), &out)
	var answer handedArrival
	if json.Unmarshal(out.Bytes(), &answer) != nil || !strings.Contains(answer.Error, "not one") {
		t.Errorf("from a folder that is not a package: %s", out.Bytes())
	}
	pkg := t.TempDir()
	os.MkdirAll(filepath.Join(pkg, "bin"), 0o755)
	os.WriteFile(filepath.Join(pkg, "manifest.json"), []byte("{}"), 0o644)
	os.WriteFile(filepath.Join(pkg, "bin", "cub"), make([]byte, 2<<20), 0o755)
	out.Reset()
	arriveHandedOver(pkg, bytes.NewReader(event), &out)
	if strings.TrimSpace(out.String()) != "{}" {
		t.Errorf("with arrival off, the package said %s", out.Bytes())
	}
}

// The plugin's program carries no part of starting a hub on arrival: the
// package's program does it. Linked in, the hub's installation, adoption and
// the starters would take each compressed program past the plugin's limit.
func TestThePluginsProgramLinksNoArrivalBootstrap(t *testing.T) {
	plugin := filepath.Join(t.TempDir(), "confighub")
	build := exec.Command("go", "build", "-o", plugin, "github.com/confighubai/confighub-mini-plugin/cmd/confighub-plugin")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := exec.Command("go", "tool", "nm", plugin).Output()
	if err != nil {
		t.Fatal(err)
	}
	linked := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) >= 3 {
			linked[f[len(f)-1]] = true
		}
	}
	if !linked["github.com/confighubai/confighub-mini-plugin/internal/hub.arrive"] {
		t.Fatal("the symbol table does not show the hook's arrival; the check below would pass for nothing")
	}
	for _, banned := range []string{"github.com/confighubai/confighub-mini-plugin/internal/hub.bootstrapArrival", "github.com/confighubai/confighub-mini-plugin/internal/hub.InstallHub", "github.com/confighubai/confighub-mini-plugin/internal/hub.approvalAgent", "github.com/confighubai/confighub-mini-plugin/internal/promote.AdoptWithAgent", "github.com/confighubai/confighub-mini-plugin/internal/promote.RequireApproval", "github.com/confighubai/confighub-mini-plugin/internal/promote.MarkStarting"} {
		if linked[banned] {
			t.Errorf("the plugin's program links %s", banned)
		}
	}
}
