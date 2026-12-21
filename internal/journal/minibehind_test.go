package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLaterVersionComparesNumbersAsNumbers(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.10.7-mini.10", "0.10.7-mini.9", true},
		{"0.10.7-mini.9", "0.10.7-mini.10", false},
		{"0.10.7-mini.10", "0.10.7-mini.10", false},
		{"0.11.0-mini.1", "0.10.7-mini.10", true},
	} {
		if got := LaterVersion(c.a, c.b); got != c.want {
			t.Errorf("LaterVersion(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

// installMini makes a cub configuration whose cub mini runs from the given
// confighub mini version, as cub mini get leaves it, and a plugin that comes
// with another.
func installMini(t *testing.T, installed, plugin string) (cfg, root string) {
	t.Helper()
	cfg, root = t.TempDir(), t.TempDir()
	if installed != "" {
		_ = os.MkdirAll(filepath.Join(cfg, "plugins", "mini"), 0o755)
		if err := os.WriteFile(filepath.Join(cfg, "plugins", "mini", "cub-plugin.yaml"), []byte("name: mini\nversion: "+installed+"\ncommands:\n  - name: mini\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.MkdirAll(filepath.Join(root, "bin"), 0o755)
	if plugin != "" {
		if err := os.WriteFile(filepath.Join(root, "bin", MiniVersionFile), []byte(plugin+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PLUGIN_ROOT", root)
	return cfg, root
}

// A session started with an older confighub mini installed than the plugin
// comes with says so, in one line for the person, with the command that
// moves the hub; once a day at most.
func TestASessionSaysWhenConfighubMiniIsOlderThanThePlugins(t *testing.T) {
	_, root := installMini(t, "0.10.7-mini.10", "0.10.7-mini.11")
	t.Setenv("HOME", filepath.Dir(root))
	command := "~/" + filepath.ToSlash(filepath.Join(filepath.Base(root), "bin", "confighub")) + " mini get"
	now := time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)
	line := miniBehind(now)
	for _, want := range []string{"confighub mini 0.10.7-mini.10 is installed; this plugin comes with 0.10.7-mini.11.",
		"To move to it, keeping everything: " + command, "CUB_MINI_TIPS=0"} {
		if !strings.Contains(line, want) {
			t.Errorf("no %q in %q", want, line)
		}
	}
	if again := miniBehind(now.Add(3 * time.Hour)); again != "" {
		t.Errorf("said twice in a day: %q", again)
	}
	if next := miniBehind(now.Add(25 * time.Hour)); next == "" {
		t.Error("not said the next day")
	}
}

func TestNoLineWhenConfighubMiniIsCurrentAbsentOrSilenced(t *testing.T) {
	now := time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)
	installMini(t, "0.10.7-mini.11", "0.10.7-mini.11")
	if line := miniBehind(now); line != "" {
		t.Errorf("the same version: %q", line)
	}
	installMini(t, "0.10.7-mini.12", "0.10.7-mini.11")
	if line := miniBehind(now); line != "" {
		t.Errorf("a later one installed: %q", line)
	}
	installMini(t, "", "0.10.7-mini.11")
	if line := miniBehind(now); line != "" {
		t.Errorf("none installed: %q", line)
	}
	installMini(t, "0.10.7-mini.10", "")
	if line := miniBehind(now); line != "" {
		t.Errorf("a plugin that carries no version, such as the package's own: %q", line)
	}
	installMini(t, "0.10.7-mini.10", "0.10.7-mini.11")
	t.Setenv("CUB_MINI_TIPS", "0")
	if line := miniBehind(now); line != "" {
		t.Errorf("with CUB_MINI_TIPS=0: %q", line)
	}
}

// The line comes from the SessionStart hook as the one systemMessage, after
// what the hook already says then, and is counted with the other lines.
func TestTheSessionStartHookCarriesTheLine(t *testing.T) {
	installMini(t, "0.10.7-mini.10", "0.10.7-mini.11")
	project := t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	b, _ := json.Marshal(map[string]any{"session_id": "s1", "hook_event_name": "SessionStart", "cwd": project})
	var out bytes.Buffer
	Hook(bytes.NewReader(b), &out)
	var msg struct {
		SystemMessage string `json:"systemMessage"`
	}
	if err := json.Unmarshal(out.Bytes(), &msg); err != nil || !strings.Contains(msg.SystemMessage, "this plugin comes with 0.10.7-mini.11") {
		t.Fatalf("got %q (%v)", out.String(), err)
	}
	var tips bytes.Buffer
	TipCounts(&tips)
	if !strings.Contains(tips.String(), "confighub mini older than the plugin's") {
		t.Errorf("not counted:\n%s", tips.String())
	}
	var both bytes.Buffer
	_ = json.NewEncoder(&both).Encode(map[string]string{"systemMessage": "what your agents changed here"})
	addSystemMessage(&both, "the second line")
	if err := json.Unmarshal(both.Bytes(), &msg); err != nil || msg.SystemMessage != "what your agents changed here\n\nthe second line" {
		t.Errorf("merged %q", both.String())
	}
}
