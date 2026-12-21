package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestCodexHooksRegisterMCP(t *testing.T) {
	data, _ := json.Marshal(CodexHooks("/owner/bin/confighub"))
	var doc struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Command string }
		}
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"PreToolUse", "PostToolUse"} {
		groups := doc.Hooks[event]
		if len(groups) != 1 {
			t.Fatalf("%s: %d groups", event, len(groups))
		}
		r, err := regexp.Compile(groups[0].Matcher)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range []string{"Bash", "apply_patch", "mcp__notes__add_note", "mcp__notes__list_notes"} {
			if !r.MatchString(tool) {
				t.Errorf("%s does not subscribe to %s", event, tool)
			}
		}
		if !strings.Contains(groups[0].Hooks[0].Command, "mini hook --codex") {
			t.Errorf("%s does not select the Codex reply adapter", event)
		}
	}
}

func TestCodexAskStopsMCPWithoutChangingClaude(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("CUB_MINI_CHECKS", "ask")
	t.Setenv("CUB_MINI_TIPS", "0")
	send := func(client func(*bytes.Reader, *bytes.Buffer), tool, session string) string {
		b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "session_id": session, "cwd": project, "tool_name": tool, "tool_input": map[string]string{"note": "fixture note"}})
		var out bytes.Buffer
		client(bytes.NewReader(b), &out)
		return out.String()
	}
	claude := func(in *bytes.Reader, out *bytes.Buffer) { Hook(in, out) }
	codex := func(in *bytes.Reader, out *bytes.Buffer) { CodexHook(in, out) }
	decision := func(text string) (string, string) {
		var reply struct {
			Specific struct {
				Decision string `json:"permissionDecision"`
				Reason   string `json:"permissionDecisionReason"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(text), &reply); err != nil {
			t.Fatalf("invalid hook answer: %s", text)
		}
		return reply.Specific.Decision, reply.Specific.Reason
	}
	if d, _ := decision(send(claude, "mcp__notes__add_note", "claude")); d != "ask" {
		t.Fatalf("Claude lost its prompt: %s", d)
	}
	d, reason := decision(send(codex, "mcp__notes__add_note", "codex"))
	if d != "deny" || !strings.Contains(reason, "Codex cannot show") || !strings.Contains(reason, "add_note") {
		t.Fatalf("Codex did not stop with an explanation: %s %s", d, reason)
	}
	if got := send(codex, "mcp__notes__list_notes", "read"); got != "" {
		t.Fatalf("a read was stopped: %s", got)
	}
}

func TestCodexUpgradeReplacesLegacyHookMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	program := filepath.Join(home, "confighub", "bin", "confighub")
	legacy := `"` + program + `" mini hook || true`
	doc := map[string]any{"hooks": map[string]any{"PreToolUse": []any{
		map[string]any{"matcher": "^Bash$", "hooks": []any{map[string]any{"type": "command", "command": "python3 my-policy.py"}}},
		map[string]any{"matcher": "^(Bash|apply_patch)$", "hooks": []any{map[string]any{"type": "command", "command": legacy}}},
	}}}
	for i := 0; i < 2; i++ {
		setCodexHooks(doc, program, true)
	}
	data, _ := json.Marshal(doc)
	if strings.Count(string(data), "my-policy.py") != 1 || strings.Contains(string(data), "mini hook || true") || strings.Count(string(data), "mini hook --codex") != len(codexEvents) {
		t.Fatalf("upgrade duplicated or removed hooks: %s", data)
	}
	setCodexHooks(doc, program, false)
	data, _ = json.Marshal(doc)
	if !strings.Contains(string(data), "my-policy.py") || strings.Contains(string(data), "mini hook") {
		t.Fatalf("remove lost the person's policy or left our hooks: %s", data)
	}
}

func TestCodexDenialDoesNotAllowTheNextUndo(t *testing.T) {
	project, file, send, decision := askUndoSession(t)
	if err := os.WriteFile(file, []byte(apiYAML("4")), 0o600); err != nil {
		t.Fatal(err)
	}
	send("earlier", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Four replicas for Friday's flash sale"})
	send("earlier", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": file, "old_string": "replicas: 2", "new_string": "replicas: 4"}})
	for i := 0; i < 2; i++ {
		b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "session_id": "codex-undo", "cwd": project, "tool_name": "Bash", "tool_input": map[string]string{"command": "sed -i 's/replicas: 4/replicas: 2/' k8s/api.yaml"}})
		var out bytes.Buffer
		CodexHook(bytes.NewReader(b), &out)
		d, reason := decision(out.String())
		if d != "deny" {
			t.Fatalf("attempt %d: an earlier denial became permission: %q %s", i+1, d, reason)
		}
	}
}

func TestMCPErrorResultIsNotAnAppliedChange(t *testing.T) {
	project := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("CUB_MINI_CHECKS", "log")
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PostToolUse", "session_id": "failed-call", "cwd": project, "tool_name": "mcp__notes__fail_note", "tool_input": map[string]string{"note": "fixture"}, "tool_response": map[string]any{"isError": true, "content": []map[string]string{{"type": "text", "text": "private-tool-output-fixture"}}}})
	var out bytes.Buffer
	CodexHook(bytes.NewReader(b), &out)
	if got := MCPChanges(project); len(got) != 0 {
		t.Fatalf("an error response was counted as an applied change: %+v", got)
	}
	entries := records(project, false)
	failed := false
	for _, s := range entries {
		for _, e := range s.entries {
			if e.Command != nil && e.Command.Tool == "mcp" {
				failed = e.Command.Failed
			}
		}
	}
	if !failed {
		t.Fatal("the reported MCP error was not marked failed")
	}
	for _, s := range entries {
		b, _ := json.Marshal(s.entries)
		if strings.Contains(string(b), "private-tool-output-fixture") {
			t.Fatal("tool output entered the record")
		}
	}
}
