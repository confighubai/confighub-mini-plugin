package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func noticeEdit(file, before string) map[string]any {
	return map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": file},
		"tool_response": map[string]any{"type": "update", "originalFile": before}}
}

func noticeFolder(t *testing.T) (func(id string, ev map[string]any) string, string) {
	t.Helper()
	send := tellingSession(t)
	return send, os.Getenv("CLAUDE_PROJECT_DIR")
}

// An agent that puts back what an earlier session changed is the one change the
// person hears of with nothing set up, along with the reason it undoes.
func TestToldWhenAnAgentPutsBackAnEarlierChange(t *testing.T) {
	send, dir := noticeFolder(t)
	file := filepath.Join(dir, "config.yaml")
	_ = os.WriteFile(file, []byte("limit: 5000\n"), 0o644)
	send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "raise the limit for the sale on Friday"})
	if out := send("s1", noticeEdit(file, "limit: 1000\n")); out != "" {
		t.Errorf("a first change is told: %s", out)
	}
	send("s1", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})

	_ = os.WriteFile(file, []byte("limit: 1000\n"), 0o644)
	send("s2", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "tidy the config"})
	got := systemMessage(t, send("s2", noticeEdit(file, "limit: 5000\n")))
	for _, want := range []string{"limit in config.yaml from 5000 to 1000", "raise the limit for the sale on Friday", "/confighub:why limit"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q: %s", want, got)
		}
	}
	if out := send("s2", noticeEdit(file, "limit: 5000\n")); out != "" {
		t.Errorf("told twice: %s", out)
	}
}

// Ordinary work is silent: a change that puts nothing back, in a folder that
// watches nothing, and an agent changing its own value again in one session.
func TestOrdinaryChangesAreNotNoticed(t *testing.T) {
	send, dir := noticeFolder(t)
	file := filepath.Join(dir, "config.yaml")
	_ = os.WriteFile(file, []byte("limit: 5000\n"), 0o644)
	send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "raise it"})
	send("s1", noticeEdit(file, "limit: 1000\n"))
	_ = os.WriteFile(file, []byte("limit: 1000\n"), 0o644)
	if out := send("s1", noticeEdit(file, "limit: 5000\n")); out != "" {
		t.Errorf("same session told: %s", out)
	}
	_ = os.WriteFile(file, []byte("limit: 2000\n"), 0o644)
	if out := send("s2", noticeEdit(file, "limit: 1000\n")); out != "" {
		t.Errorf("a change that puts nothing back told: %s", out)
	}
	if out := send("s2", bash("rm -rf build")); out != "" {
		t.Errorf("a command told with no watch file: %s", out)
	}
}

func TestToldOfWhatTheWatchFileNames(t *testing.T) {
	send, dir := noticeFolder(t)
	_ = os.MkdirAll(filepath.Join(dir, ".confighub"), 0o755)
	watchFile := filepath.Join(dir, WatchFile)
	_ = os.WriteFile(watchFile, []byte("# what I want to hear of\ndeploy/prod/**\nCLAUDE.md\nconfig.yaml:timeout\nrun: terraform apply\n"), 0o644)

	cfg := filepath.Join(dir, "config.yaml")
	_ = os.WriteFile(cfg, []byte("timeout: 5\nretries: 2\n"), 0o644)
	got := systemMessage(t, send("s1", noticeEdit(cfg, "timeout: 30\nretries: 3\n")))
	if !strings.Contains(got, "timeout in config.yaml from 30 to 5") || strings.Contains(got, "retries") {
		t.Errorf("value: %s", got)
	}

	prod := filepath.Join(dir, "deploy/prod/app.yaml")
	_ = os.MkdirAll(filepath.Dir(prod), 0o755)
	_ = os.WriteFile(prod, []byte("a: 2\n"), 0o644)
	if got := systemMessage(t, send("s1", noticeEdit(prod, "a: 1\n"))); !strings.Contains(got, "a in deploy/prod/app.yaml from 1 to 2") {
		t.Errorf("under a folder: %s", got)
	}

	// Not configuration, so not in the record; still told.
	md := filepath.Join(dir, "CLAUDE.md")
	_ = os.WriteFile(md, []byte("rules\n"), 0o644)
	if got := systemMessage(t, send("s1", noticeEdit(md, ""))); !strings.Contains(got, "CLAUDE.md, a file you watch") {
		t.Errorf("a file that is not configuration: %s", got)
	}

	// An agent loosening the watch file is told, whatever it names.
	_ = os.WriteFile(watchFile, []byte("run: nothing\n"), 0o644)
	if got := systemMessage(t, send("s1", noticeEdit(watchFile, ""))); !strings.Contains(got, WatchFile) {
		t.Errorf("the watch file itself: %s", got)
	}
	_ = os.WriteFile(watchFile, []byte("run: terraform apply\n"), 0o644)

	pre := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "cd infra && terraform apply -auto-approve"}}
	if got := systemMessage(t, send("s1", pre)); !strings.Contains(got, "terraform apply -auto-approve") {
		t.Errorf("a command: %s", got)
	}
	if out := send("s1", pre); out != "" {
		t.Errorf("a command told twice: %s", out)
	}
}

func TestNoticesNeverShowACredential(t *testing.T) {
	send, dir := noticeFolder(t)
	_ = os.MkdirAll(filepath.Join(dir, ".confighub"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, WatchFile), []byte(".env\nrun: deploy\n"), 0o644)
	env := filepath.Join(dir, ".env")
	_ = os.WriteFile(env, []byte("API_TOKEN=newsecretvalue1234567890\n"), 0o644)
	got := systemMessage(t, send("s1", noticeEdit(env, "API_TOKEN=oldsecretvalue1234567890\n")))
	if strings.Contains(got, "secretvalue") || !strings.Contains(got, "a credential") {
		t.Errorf("credential: %s", got)
	}
	pre := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "deploy --token=ghp_abcdefghijklmnopqrstuvwxyz0123456789"}}
	if got := systemMessage(t, send("s1", pre)); strings.Contains(got, "ghp_abc") {
		t.Errorf("a token in a command: %s", got)
	}
	data, _ := os.ReadFile(filepath.Join(Dir(), key(dir), "s1", "entries.jsonl"))
	if strings.Contains(string(data), "ghp_abc") {
		t.Errorf("a token kept in the record: %s", data)
	}
}

// What the hook already had to say is kept: one object on standard output.
func TestANoticeKeepsWhatTheAgentIsGiven(t *testing.T) {
	var out strings.Builder
	withNotices([]byte(`{"hookSpecificOutput":{"additionalContext":"for the agent"}}`+"\n"), []string{"for the person"}, &out)
	if !strings.Contains(out.String(), "for the agent") || !strings.Contains(out.String(), `"systemMessage":"for the person"`) || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("not one reply with both: %s", out.String())
	}
}

func TestANoticeReachesThePersonsOwnCommand(t *testing.T) {
	send, dir := noticeFolder(t)
	got := filepath.Join(t.TempDir(), "got")
	t.Setenv("PATH", os.Getenv("PATH")+":/bin:/usr/bin")
	t.Setenv(NotifyEnv, "cat > "+got)
	_ = os.MkdirAll(filepath.Join(dir, ".confighub"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, WatchFile), []byte("run: deploy\n"), 0o644)
	send("s1", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "deploy now"}})
	for i := 0; i < 50; i++ {
		if b, _ := os.ReadFile(got); strings.Contains(string(b), "deploy now") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the command was not given the notice")
}

func TestNoticesCanBeTurnedOff(t *testing.T) {
	send, dir := noticeFolder(t)
	t.Setenv("CUB_MINI_TELL", "0")
	_ = os.MkdirAll(filepath.Join(dir, ".confighub"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, WatchFile), []byte("run: deploy\n"), 0o644)
	if out := send("s1", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "deploy now"}}); out != "" {
		t.Errorf("told with the telling off: %s", out)
	}
}
