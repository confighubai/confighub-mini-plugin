package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// codex-setup adds the plugin's hooks beside the person's own, once however often
// it runs, and --remove takes out only the plugin's, and the copy of the program.
func TestCodexSetup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	theirs := `{"hooks":{"PreToolUse":[{"matcher":"^Bash$","hooks":[{"type":"command","command":"python3 policy.py"}]}]},"note":"mine"}`
	if err := os.WriteFile(filepath.Join(home, "hooks.json"), []byte(theirs), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func() map[string]any {
		var doc map[string]any
		b, _ := os.ReadFile(filepath.Join(home, "hooks.json"))
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	var out bytes.Buffer
	for i := 0; i < 2; i++ {
		if err := CodexSetup(nil, &out); err != nil {
			t.Fatal(err)
		}
	}
	doc := read()
	hooks := doc["hooks"].(map[string]any)
	if doc["note"] != "mine" || !strings.Contains(mustJSON(hooks["PreToolUse"]), "policy.py") {
		t.Errorf("the person's own hooks or settings were not kept: %s", mustJSON(doc))
	}
	program := filepath.Join(home, "confighub", "bin", "confighub")
	if _, err := os.Stat(program); err != nil {
		t.Errorf("no copy of the program: %v", err)
	}
	for _, ev := range codexEvents {
		n := strings.Count(mustJSON(hooks[ev.event]), program)
		if n != 1 {
			t.Errorf("%s has the plugin's hook %d times", ev.event, n)
		}
	}
	if err := CodexSetup([]string{"--remove"}, &out); err != nil {
		t.Fatal(err)
	}
	doc = read()
	if strings.Contains(mustJSON(doc), filepath.Join("confighub", "bin")) || !strings.Contains(mustJSON(doc), "policy.py") || doc["note"] != "mine" {
		t.Errorf("--remove did not take out only the plugin's hooks: %s", mustJSON(doc))
	}
	if _, err := os.Stat(filepath.Join(home, "confighub")); !os.IsNotExist(err) {
		t.Error("the copy of the program is still there")
	}
}

// The hooks codex-setup writes are those of the plugin's Codex hooks file.
func TestCodexSetupMatchesThePlugin(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "confighub", "hooks", "codex-hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Hooks map[string][]struct{ Matcher string }
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	var want, got []string
	for ev, groups := range file.Hooks {
		for _, g := range groups {
			want = append(want, ev+" "+g.Matcher)
		}
	}
	for _, ev := range codexEvents {
		got = append(got, ev.event+" "+ev.matcher)
	}
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(want, "\n") != strings.Join(got, "\n") {
		t.Errorf("codex-setup writes\n%s\nthe plugin's file has\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// With no hooks of the person's own, --remove leaves no hooks.json behind.
func TestCodexSetupLeavesNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	var out bytes.Buffer
	if err := CodexSetup(nil, &out); err != nil {
		t.Fatal(err)
	}
	if err := CodexSetup([]string{"--remove"}, &out); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}
}

// Over hooks written before the plugin was named confighub, codex-setup replaces
// them rather than adding a second set, and removes the old copy of the program.
func TestCodexSetupReplacesTheOldName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	old := filepath.Join(home, "confighub-mini", "bin", "confighub-mini")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	setCodexHooks(doc, old, true)
	if err := writeJSON(filepath.Join(home, "hooks.json"), doc); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := CodexSetup(nil, &out); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, "hooks.json"))
	if strings.Contains(string(b), "confighub-mini") {
		t.Errorf("the old hooks are still there: %s", b)
	}
	var after map[string]any
	if err := json.Unmarshal(b, &after); err != nil {
		t.Fatal(err)
	}
	hooks := after["hooks"].(map[string]any)
	program := filepath.Join(home, "confighub", "bin", "confighub")
	for _, ev := range codexEvents {
		if n := strings.Count(mustJSON(hooks[ev.event]), program); n != 1 {
			t.Errorf("%s has the plugin's hook %d times", ev.event, n)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "confighub-mini")); !os.IsNotExist(err) {
		t.Error("the old copy of the program is still there")
	}
}
