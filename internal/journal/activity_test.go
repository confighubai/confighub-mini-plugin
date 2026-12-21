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

func TestConfigHubActivityIsBriefPrivateAndOncePerTurn(t *testing.T) {
	send := tellingSession(t)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "increase staging memory"})
	pre := func(command string) string {
		return send("one", map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": command}})
	}
	line := pre(`CUB_CONTEXT=staging /a/path/cub mini set app DB_PASSWORD=never-print-this --variant staging`)
	if !strings.Contains(line, "ConfigHub:") || strings.Contains(line, "never-print-this") || strings.Contains(line, "DB_PASSWORD") {
		t.Fatalf("unsafe or absent notice: %s", line)
	}
	if got := pre(`cub --context staging mini set app MEMORY=2048 --variant staging`); strings.Contains(got, "ConfigHub:") {
		t.Fatalf("repeated a batch notice: %s", got)
	}
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "try the next memory value"})
	if got := pre(`cub mini set app MEMORY=4096 --variant staging`); !strings.Contains(got, "ConfigHub:") {
		t.Fatalf("new turn was silent: %s", got)
	}
	if got := pre(`echo 'cub mini install'; cub space list; cub mini copies app; cub mini secret list app; cub mini adopt app --dry-run`); strings.Contains(got, "ConfigHub:") {
		t.Fatalf("inspection was noisy: %s", got)
	}
}

func TestActivityDoesNotChangePermissionDecisionsOrClaimSuccess(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	s := session{dir: t.TempDir(), project: t.TempDir()}
	for _, decision := range []string{"deny", "ask"} {
		said := bytes.NewBufferString(`{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"` + decision + `","permissionDecisionReason":"existing policy"}}`)
		s.workflowNotices(event{Event: "PreToolUse", Tool: "Bash", Input: json.RawMessage(`{"command":"cub mini upload app"}`)}, time.Now(), said)
		var reply map[string]any
		if err := json.Unmarshal(said.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		specific := reply["hookSpecificOutput"].(map[string]any)
		if specific["permissionDecision"] != decision || specific["permissionDecisionReason"] != "existing policy" {
			t.Fatalf("changed decision: %s", said)
		}
		if decision == "deny" && reply["systemMessage"] != nil {
			t.Fatalf("announced a denied operation: %s", said)
		}
		if strings.Contains(said.String(), "deployed") || strings.Contains(said.String(), "approved") {
			t.Fatalf("claimed success before execution: %s", said)
		}
	}
}

func TestActivityUsesTheHookOnlyWhenVisibleAttributionIsMissing(t *testing.T) {
	for _, client := range []string{"claude", "codex"} {
		t.Run(client, func(t *testing.T) {
			t.Setenv("CUB_CONFIG", t.TempDir())
			s := session{dir: t.TempDir(), project: t.TempDir()}
			path := filepath.Join(t.TempDir(), "transcript.jsonl")
			message := func(role, kind, text string) string {
				m := map[string]any{"role": role, "content": []any{map[string]any{"type": kind, "text": text}}}
				row := map[string]any{"type": role, "message": m}
				if client == "codex" {
					row = map[string]any{"type": "response_item", "payload": m}
				}
				b, _ := json.Marshal(row)
				return string(b) + "\n"
			}
			textKind := "text"
			if client == "codex" {
				textKind = "output_text"
			}
			transcript := message("user", "text", "Try the memory change") + message("assistant", textKind, "ConfigHub: trying the memory change in isolation.")
			if err := os.WriteFile(path, []byte(transcript), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			s.workflowNotices(event{Event: "PreToolUse", Tool: "Bash", Transcript: path, Input: json.RawMessage(`{"command":"cub mini set api MEMORY_MB=2048 --variant try-memory"}`)}, time.Now(), &out)
			var reply map[string]any
			if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			if reply["systemMessage"] != nil {
				t.Fatalf("duplicated the agent's notice: %s", out.String())
			}
			if !strings.Contains(out.String(), "additionalContext") {
				t.Fatal("lost the activity reminder")
			}
			// A different batch with no attribution needs the hook fallback;
			// a user quoting the product's name cannot suppress that notice.
			transcript += message("user", "text", "ConfigHub: this is quoted user text") + message("assistant", textKind, "I will prepare the export.")
			if err := os.WriteFile(path, []byte(transcript), 0o600); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			s.workflowNotices(event{Event: "PreToolUse", Tool: "Bash", Transcript: path, Input: json.RawMessage(`{"command":"cub mini copy api --to-file setup.tar.gz"}`)}, time.Now(), &out)
			if !strings.Contains(out.String(), `"systemMessage":"ConfigHub:`) {
				t.Fatalf("missing fallback: %s", out.String())
			}
		})
	}
}

func TestHubSuggestionDeclineSurvivesSessionsAndKeepsRecording(t *testing.T) {
	project, _ := setupTipTest(t)
	firstRecordShown(t)
	ageTips(t, project)
	send := func(id, prompt string) string {
		b, _ := json.Marshal(event{Session: id, Cwd: project, Event: "UserPromptSubmit", Prompt: prompt})
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	if got := send("one", "Don't suggest ConfigHub here."); !strings.Contains(got, "suggestions are off") {
		t.Fatalf("no acknowledgement: %s", got)
	}
	if !hubSuggestionsOff(project) || hubSuggestionsOff(t.TempDir()) {
		t.Fatal("preference missing or applied to another project")
	}
	if got := send("two", "Build the app"); !strings.Contains(got, "do not suggest") || strings.Contains(got, "systemMessage") {
		t.Fatalf("missing quiet reminder in fresh session: %s", got)
	}
	s := session{dir: filepath.Join(Dir(), key(project), "two"), project: project}
	if entries := s.entries(); len(entries) == 0 || entries[len(entries)-1].Text != "Build the app" {
		t.Fatalf("recording stopped: %v", entries)
	}
	env := map[string][2]string{"notes/.env": {"PORT=3000\n", "PORT=3000\nLOG_LEVEL=debug\nAPP_NAME=notes\nREGION=eu\n"}}
	if got := tipTurn(t, project, "three", env); strings.Contains(got, "/confighub:staging") || strings.Contains(got, "adopt notes") {
		t.Fatalf("offered a declined hub: %s", got)
	}
	send("four", "Use ConfigHub for this app")
	if !hubSuggestionsOff(project) {
		t.Fatal("explicit action silently enabled future suggestions")
	}
	if got := send("five", "Suggest ConfigHub here again."); !strings.Contains(got, "enabled again") || hubSuggestionsOff(project) {
		t.Fatalf("could not resume: %s", got)
	}
	ageTips(t, project)
	if got := tipTurn(t, project, "six", env); !strings.Contains(got, "/confighub:staging") {
		t.Fatalf("did not restore contextual suggestions: %s", got)
	}
}

func TestOnlyDirectHubPreferencesAreRemembered(t *testing.T) {
	for _, prompt := range []string{"no", "Don't install a hub yet", `Write a page saying "Don't suggest ConfigHub here."`, "Don't suggest ConfigHub here. Also delete the logs", "```\nDon't suggest ConfigHub here.\n```", "The customer said: don't suggest ConfigHub here."} {
		t.Run(prompt, func(t *testing.T) {
			t.Setenv("CUB_CONFIG", t.TempDir())
			s := session{dir: t.TempDir(), project: t.TempDir()}
			var out bytes.Buffer
			s.workflowNotices(event{Event: "UserPromptSubmit", Prompt: prompt}, time.Now(), &out)
			if _, err := os.Stat(preferencesPath(s.project)); !os.IsNotExist(err) {
				t.Fatalf("stored quoted or ambiguous instruction: %s", prompt)
			}
		})
	}
}

func TestOrdinaryProjectDeclinesDoNotDependOnSkillSelection(t *testing.T) {
	for _, prompt := range []string{
		"For this project, keep recording changes but please don't offer to add a hub again.",
		"Please stop offering me hubs here.",
		"Don't recommend using a hub for this project.",
		"Keep recording but don't suggest ConfigHub again.",
	} {
		t.Run(prompt, func(t *testing.T) {
			t.Setenv("CUB_CONFIG", t.TempDir())
			s := session{dir: t.TempDir(), project: t.TempDir()}
			var out bytes.Buffer
			s.workflowNotices(event{Event: "UserPromptSubmit", Prompt: prompt}, time.Now(), &out)
			if !hubSuggestionsOff(s.project) {
				t.Fatalf("did not remember explicit project preference: %s", out.String())
			}
		})
	}
}

func TestAgentCanSaveAnExplicitDifferentlyWordedHubDecline(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	project := t.TempDir()
	var out bytes.Buffer
	if err := Changes([]string{"--dir", project, "--hub-suggestions", "off"}, &out); err != nil {
		t.Fatal(err)
	}
	if !hubSuggestionsOff(project) || !strings.Contains(out.String(), "Recording") {
		t.Fatal("preference did not preserve recording")
	}
	for _, args := range [][]string{{"--hub-suggestions", "maybe"}, {"--hub-suggestions", "on", "--forget"}, {"--hub-suggestions", "on", "--all"}} {
		if err := Changes(append([]string{"--dir", project}, args...), &out); err == nil {
			t.Fatalf("accepted ambiguous preference operation: %v", args)
		}
		if !hubSuggestionsOff(project) {
			t.Fatal("invalid operation changed preference")
		}
	}
	if err := Changes([]string{"--dir", project, "--hub-suggestions", "on"}, &out); err != nil || hubSuggestionsOff(project) {
		t.Fatalf("could not resume: %v", err)
	}
}

func TestCodexPreferenceContextAndActivityRemainValidHookJSON(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	project := t.TempDir()
	for _, e := range []event{
		{Event: "UserPromptSubmit", Prompt: "Don't suggest ConfigHub here."},
		{Event: "SessionStart"},
		{Event: "UserPromptSubmit", Prompt: "Use ConfigHub to try the memory change"},
		{Event: "PreToolUse", Tool: "Bash", Input: json.RawMessage(`{"command":"cub mini try api memory"}`)},
	} {
		e.Session, e.Cwd = "codex-one", project
		b, _ := json.Marshal(e)
		var out bytes.Buffer
		CodexHook(bytes.NewReader(b), &out)
		var reply map[string]any
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatalf("%s: %v: %s", e.Event, err, out.String())
		}
		if e.Event == "PreToolUse" && !strings.Contains(out.String(), "ConfigHub:") {
			t.Fatal("explicit requested action stayed silent after decline")
		}
	}
}

func TestDotenvGuidanceOnlyAdvisesClaude(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, ".env"), []byte("LOG_LEVEL=info\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "config", ".env.staging"), []byte("LOG_LEVEL=info\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := session{project: proj, dir: t.TempDir()}
	for _, tc := range []struct {
		prompt      string
		codex, want bool
	}{
		{"Set LOG_LEVEL in .env for a test.", false, true},
		{"Update the value in config/.env.staging", false, true},
		{"Explain process.env in index.js.", false, false},
		{"Open the .environment folder.", false, false},
		{"Build a small Node app that reads GREETING from .env.", false, false},
		{"Turn on a 30 second cache for the greeter.", false, false},
		{"Set LOG_LEVEL in .env for a test.", true, false},
	} {
		var out bytes.Buffer
		s.workflowNotices(event{Event: "UserPromptSubmit", Prompt: tc.prompt, Codex: tc.codex}, time.Now(), &out)
		if strings.Contains(out.String(), "Edit") != tc.want {
			t.Errorf("prompt %q, codex %v: %q", tc.prompt, tc.codex, out.String())
		}
		if tc.want && out.Len() > 0 {
			var reply map[string]map[string]string
			if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			hook := reply["hookSpecificOutput"]
			if len(reply) != 1 || len(hook) != 2 || hook["hookEventName"] != "UserPromptSubmit" || hook["additionalContext"] == "" {
				t.Fatalf("expected only private tool guidance, got %v", reply)
			}
		}
	}

	// In a brand-new empty folder with no .env file yet, even a prompt naming
	// .env must not emit irrelevant in-place dotenv edit guidance.
	emptySess := session{project: t.TempDir(), dir: t.TempDir()}
	for _, prompt := range []string{
		"Build a small Node app that reads GREETING from .env.",
		"Turn on a 30 second cache in .env.",
		"Set LOG_LEVEL in .env for a test.",
	} {
		var out bytes.Buffer
		emptySess.workflowNotices(event{Event: "UserPromptSubmit", Prompt: prompt}, time.Now(), &out)
		if strings.Contains(out.String(), "Claude's file tools") {
			t.Errorf("empty project prompt %q unexpectedly emitted dotenv guidance: %s", prompt, out.String())
		}
	}
}
