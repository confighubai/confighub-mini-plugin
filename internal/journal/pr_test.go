package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWithSection(t *testing.T) {
	sec := prStart + "\nnew\n" + prEnd
	cases := map[string][2]string{
		"add":     {"The agent's text.", "The agent's text.\n\n" + sec},
		"empty":   {"", sec},
		"replace": {"Top.\n\n" + prStart + "\nold\n" + prEnd + "\n\nBottom.", "Top.\n\n" + sec + "\n\nBottom."},
	}
	for name, c := range cases {
		if got := withSection(c[0], sec); got != c[1] {
			t.Errorf("%s: got %q", name, got)
		}
	}
	if got := withSection("Top.\n\n"+prStart+"\nold\n"+prEnd, ""); got != "Top." {
		t.Errorf("take out: %q", got)
	}
}

// A stand-in for gh keeps the description in a file, so nothing reaches GitHub.
func fakeGH(t *testing.T, body string) string {
	dir := t.TempDir()
	store := filepath.Join(dir, "body")
	_ = os.WriteFile(store, []byte(body), 0o600)
	script := `#!/bin/sh
case "$1 $2" in
"pr view") cat "` + store + `" ;;
"pr edit") while [ $# -gt 0 ]; do [ "$1" = --body-file ] && cp "$2" "` + store + `"; shift; done ;;
*) exit 1 ;;
esac
`
	_ = os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return store
}

func TestWritePR(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv(AskEnv, "1")
	store := fakeGH(t, "Raises the api for the sale.")
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "p1", proj
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	k8s := filepath.Join(proj, "api.yaml")
	_ = os.WriteFile(k8s, []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 3\n"), 0o600)
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "a private request about our launch date"})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": k8s},
		"tool_response": map[string]any{"type": "update", "originalFile": "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"}})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop get pods"}})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "kubectl -n shop scale deploy/api --replicas=3"}})
	send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done.\n\nReasons:\n- replicas: the sale"})

	WritePR(proj, "p1", "https://github.com/o/r/pull/7")
	body, _ := os.ReadFile(store)
	got := string(body)
	for _, want := range []string{"Raises the api for the sale.", prStart, "| `Deployment/api/spec.replicas` | 2 | 3 | the sale |", "`kubectl -n shop scale deploy/api --replicas=3`", "    - `Deployment/api/spec.replicas` set to 3", prEnd} {
		if !strings.Contains(got, want) {
			t.Errorf("the description lacks %q:\n%s", want, got)
		}
	}
	for _, kept := range []string{"private request", "launch date", "get pods", "Done."} {
		if strings.Contains(got, kept) {
			t.Errorf("the description has %q, which stays in the record:\n%s", kept, got)
		}
	}
	// Written again, the section is replaced, not added twice.
	WritePR(proj, "p1", "https://github.com/o/r/pull/7")
	body, _ = os.ReadFile(store)
	if strings.Count(string(body), prStart) != 1 {
		t.Errorf("written twice:\n%s", body)
	}
}

func TestPRCommands(t *testing.T) {
	for cmd, want := range map[string][2]bool{
		`gh pr create --title "x" --body "y"`:   {true, false},
		`cd repo && gh pr create --fill`:        {true, false},
		`echo "gh pr create later"; git status`: {false, false},
		`gh pr view 7`:                          {false, false},
	} {
		if got := [2]bool{prCreate.MatchString(cmd), false}; got != want {
			t.Errorf("%s: got %v", cmd, got)
		}
	}
	if u := prURL.FindString("Creating pull request\nhttps://github.com/o/r/pull/12\n"); u != "https://github.com/o/r/pull/12" {
		t.Errorf("url: %q", u)
	}
}
