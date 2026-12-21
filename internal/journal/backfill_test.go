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

// A folder whose earlier Claude Code sessions ran before the plugin: their
// changes to configuration are read from Claude Code's own transcripts, with
// the request behind each, once; the next agent is told of them; the person
// is told once how many there were; and a record the person forgets is not
// read back in.
func TestEarlierSessionsAreReadFromClaudeCodesHistory(t *testing.T) {
	project := t.TempDir()
	claude := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv(EarlierSessionsEnv, "1")
	env := filepath.Join(project, ".env")
	if err := os.WriteFile(env, []byte("RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=info\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-48 * time.Hour).UTC()
	line := func(v map[string]any) string {
		v["timestamp"] = at.Format(time.RFC3339Nano)
		at = at.Add(time.Second)
		b, _ := json.Marshal(v)
		return string(b) + "\n"
	}
	transcript := line(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "We launch on Product Hunt on Tuesday: raise the rate limit in .env so signups are not throttled."}}) +
		line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "tool_use", "id": "t1", "name": "Edit",
			"input": map[string]any{"file_path": env, "old_string": "RATE_LIMIT_PER_MIN=60", "new_string": "RATE_LIMIT_PER_MIN=600"}}}}}) +
		line(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "t1", "content": "ok"}}},
			"toolUseResult": map[string]any{"filePath": env, "originalFile": "RATE_LIMIT_PER_MIN=60\nLOG_LEVEL=info\n", "type": "update"}}) +
		line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "text", "text": "Raised it to 600 for the launch."}}}})
	dir := claudeTranscripts(project)
	_ = os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "0a1b2c3d-before.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	start := send("now", map[string]any{"hook_event_name": "SessionStart"})
	if !strings.Contains(start, "what your agents changed here") || !strings.Contains(start, "Product Hunt") {
		t.Errorf("the person was not shown the history at the start: %s", start)
	}
	send("now", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Someone is hammering the API; tighten the rate limit."})
	given := send("now", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": env},
		"tool_response": map[string]any{"type": "text", "file": map[string]any{"filePath": env, "content": "RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=info\n"}}})
	for _, want := range []string{"RATE_LIMIT_PER_MIN", "60 → 600", "Product Hunt"} {
		if !strings.Contains(given, want) {
			t.Errorf("the agent was not told %q of the earlier session:\n%s", want, given)
		}
	}
	// Shown at the start, so not counted at the end as well.
	end := send("now", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "I left it alone."})
	if strings.Contains(end, "found 1 change") {
		t.Errorf("the history was shown at the start and counted at the end too: %s", end)
	}
	var rec bytes.Buffer
	if err := Changes([]string{"--dir", project}, &rec); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Product Hunt", "RATE_LIMIT_PER_MIN", "Raised it to 600 for the launch."} {
		if !strings.Contains(rec.String(), want) {
			t.Errorf("the record lacks %q:\n%s", want, rec.String())
		}
	}
	if again := send("now", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."}); strings.Contains(again, "found 1 change") {
		t.Errorf("told twice: %s", again)
	}
	// Forgotten stays forgotten.
	_ = Changes([]string{"--dir", project, "--forget"}, &rec)
	rec.Reset()
	_ = Changes([]string{"--dir", project}, &rec)
	if strings.Contains(rec.String(), "Product Hunt") {
		t.Errorf("a forgotten record was read back in:\n%s", rec.String())
	}
}

// The install moment shows the history: at the first session in a folder
// whose earlier sessions changed configuration, the person sees every value
// those sessions changed, with the request behind each, as a message at the
// start of the session. It is shown once a folder, only where the history
// found a change, never with a credential's value, never to the agent, and
// never with tips turned off.
func TestHistoryIsShownAtTheFirstSession(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv(EarlierSessionsEnv, "1")
	// folder makes a project whose one earlier session is the transcript the
	// given edits make, and a way to send the hook an event in it.
	type past struct{ ask, old, new, before string }
	folder := func(t *testing.T, edits []past) (string, func(id string, ev map[string]any) string) {
		project := t.TempDir()
		claude := t.TempDir()
		t.Setenv("CUB_CONFIG", t.TempDir())
		t.Setenv("CLAUDE_CONFIG_DIR", claude)
		t.Setenv("CLAUDE_PROJECT_DIR", project)
		env := filepath.Join(project, ".env")
		if err := os.WriteFile(env, []byte("RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=debug\nAPI_KEY=sk-live-9f8e7d6c\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-72 * time.Hour).UTC()
		line := func(v map[string]any) string {
			v["timestamp"] = at.Format(time.RFC3339Nano)
			at = at.Add(time.Minute)
			b, _ := json.Marshal(v)
			return string(b) + "\n"
		}
		transcript := ""
		for i, e := range edits {
			id := "t" + string(rune('1'+i))
			transcript += line(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": e.ask}}) +
				line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "tool_use", "id": id, "name": "Edit",
					"input": map[string]any{"file_path": env, "old_string": e.old, "new_string": e.new}}}}}) +
				line(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": id, "content": "ok"}}},
					"toolUseResult": map[string]any{"filePath": env, "originalFile": e.before, "type": "update"}}) +
				line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "text", "text": "Done."}}}})
		}
		dir := claudeTranscripts(project)
		_ = os.MkdirAll(dir, 0o700)
		if err := os.WriteFile(filepath.Join(dir, "0a1b2c3d-before.jsonl"), []byte(transcript), 0o600); err != nil {
			t.Fatal(err)
		}
		return project, func(id string, ev map[string]any) string {
			ev["session_id"], ev["cwd"] = id, project
			b, _ := json.Marshal(ev)
			var out bytes.Buffer
			Hook(bytes.NewReader(b), &out)
			return out.String()
		}
	}
	three := []past{
		{"We launch on Product Hunt on Tuesday: raise the rate limit in .env so signups are not throttled.", "RATE_LIMIT_PER_MIN=60", "RATE_LIMIT_PER_MIN=600", "RATE_LIMIT_PER_MIN=60\nLOG_LEVEL=info\nAPI_KEY=sk-live-1a2b3c4d\n"},
		{"Support cannot see why uploads fail. Turn on debug logging in .env until Friday.", "LOG_LEVEL=info", "LOG_LEVEL=debug", "RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=info\nAPI_KEY=sk-live-1a2b3c4d\n"},
		{"The old key was in a screenshot; rotate API_KEY in .env to the new one from the vault.", "API_KEY=sk-live-1a2b3c4d", "API_KEY=sk-live-9f8e7d6c", "RATE_LIMIT_PER_MIN=600\nLOG_LEVEL=debug\nAPI_KEY=sk-live-1a2b3c4d\n"},
	}

	t.Run("the first session shows every value with its request, once, to the person only", func(t *testing.T) {
		_, send := folder(t, three)
		start := send("one", map[string]any{"hook_event_name": "SessionStart"})
		var reply map[string]any
		if err := json.Unmarshal([]byte(start), &reply); err != nil {
			t.Fatalf("not one JSON object: %v\n%s", err, start)
		}
		msg, _ := reply["systemMessage"].(string)
		for _, want := range []string{
			"ConfigHub plugin: what your agents changed here in the last 30 days, each with your request.",
			".env", "RATE_LIMIT_PER_MIN  60 → 600", "Product Hunt", "LOG_LEVEL  info → debug", "Support cannot see why uploads fail.",
			"API_KEY  changed; it looks like a credential", "/confighub:changes --summary",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("the message lacks %q:\n%s", want, msg)
			}
		}
		for _, never := range []string{"sk-live-9f8e7d6c", "sk-live-1a2b3c4d", "found 3 changes"} {
			if strings.Contains(start, never) {
				t.Errorf("the message holds %q:\n%s", never, start)
			}
		}
		for k := range reply {
			if k != "systemMessage" {
				t.Errorf("the start of the session gave the agent %q: %s", k, start)
			}
		}
		if n := strings.Count(msg, "\n"); n > historyLines+4 {
			t.Errorf("%d lines is more than a screen:\n%s", n, msg)
		}
		send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Add a comment to the README."})
		if end := send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Added it."}); strings.Contains(end, "found 3 changes") {
			t.Errorf("shown at the start and counted at the end too: %s", end)
		}
		if again := send("two", map[string]any{"hook_event_name": "SessionStart"}); strings.TrimSpace(again) != "" {
			t.Errorf("the second session showed it again: %s", again)
		}
	})

	t.Run("a folder whose earlier sessions changed nothing gets nothing", func(t *testing.T) {
		_, send := folder(t, nil)
		if start := send("one", map[string]any{"hook_event_name": "SessionStart"}); strings.TrimSpace(start) != "" {
			t.Errorf("shown with no change found: %s", start)
		}
	})

	t.Run("CUB_MINI_TIPS=0 gives nothing", func(t *testing.T) {
		_, send := folder(t, three)
		t.Setenv("CUB_MINI_TIPS", "0")
		if start := send("one", map[string]any{"hook_event_name": "SessionStart"}); strings.TrimSpace(start) != "" {
			t.Errorf("shown with tips off: %s", start)
		}
		send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Add a comment to the README."})
		if end := send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Added it."}); strings.TrimSpace(end) != "" {
			t.Errorf("counted at the end with tips off: %s", end)
		}
	})

	t.Run("more values than a screen holds end in one count and the command", func(t *testing.T) {
		var many []past
		before := "RATE_LIMIT_PER_MIN=60\nLOG_LEVEL=info\nAPI_KEY=sk-live-1a2b3c4d\n"
		for i := 0; i < 12; i++ {
			name := "FEATURE_" + string(rune('A'+i))
			many = append(many, past{"Turn on " + name + " for the beta group.", "LOG_LEVEL=info", "LOG_LEVEL=info\n" + name + "=on", before})
			before = strings.Replace(before, "LOG_LEVEL=info", "LOG_LEVEL=info\n"+name+"=on", 1)
		}
		_, send := folder(t, many)
		start := send("one", map[string]any{"hook_event_name": "SessionStart"})
		if !strings.Contains(start, "more values: /confighub:changes --summary") {
			t.Errorf("no count of what was left out:\n%s", start)
		}
		var reply map[string]string
		_ = json.Unmarshal([]byte(start), &reply)
		if n := strings.Count(reply["systemMessage"], "\n"); n > historyLines+4 {
			t.Errorf("%d lines is more than a screen:\n%s", n, reply["systemMessage"])
		}
	})
}

// A value an earlier session set in a service, with a command, is read from
// the transcript too, and the next agent is told of it.
func TestEarlierSessionsCommandsAreReadFromClaudeCodesHistory(t *testing.T) {
	project := t.TempDir()
	claude := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv(EarlierSessionsEnv, "1")
	at := time.Now().Add(-48 * time.Hour).UTC()
	line := func(v map[string]any) string {
		v["timestamp"] = at.Format(time.RFC3339Nano)
		at = at.Add(time.Second)
		b, _ := json.Marshal(v)
		return string(b) + "\n"
	}
	transcript := line(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "We launch on Product Hunt on Tuesday: raise RATE_LIMIT_PER_MIN in Vercel's production environment to 600."}}) +
		line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "tool_use", "id": "t1", "name": "Bash",
			"input": map[string]any{"command": "echo 600 | vercel env add RATE_LIMIT_PER_MIN production"}}}}}) +
		line(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "t1", "content": "Added Environment Variable RATE_LIMIT_PER_MIN to Project shop [production]"}}},
			"toolUseResult": map[string]any{"stdout": "Added Environment Variable RATE_LIMIT_PER_MIN to Project shop [production]", "stderr": ""}}) +
		line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "text", "text": "Set it to 600 in production."}}}})
	dir := claudeTranscripts(project)
	_ = os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "0a1b2c3d-before.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	send := func(id string, ev map[string]any) string {
		ev["session_id"], ev["cwd"] = id, project
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	start := send("now", map[string]any{"hook_event_name": "SessionStart"})
	if !strings.Contains(start, "RATE_LIMIT_PER_MIN") {
		t.Errorf("the start of the session does not show the value set in Vercel: %s", start)
	}
	send("now", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Someone is hammering the API; tighten the rate limit in production."})
	given := send("now", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "vercel env ls production"}, "tool_response": map[string]any{"stdout": ""}})
	for _, want := range []string{"RATE_LIMIT_PER_MIN", "600", "Product Hunt"} {
		if !strings.Contains(given, want) {
			t.Errorf("the agent was not told %q of the earlier session's command:\n%s", want, given)
		}
	}
}
