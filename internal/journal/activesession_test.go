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

func TestActiveSessionAcrossAllThreeHarnesses(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CONFIGHUB_AGENT", "")
	t.Setenv("CONFIGHUB_SESSION_ID", "")
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	origHost := sessionHostname
	sessionHostname = func() (string, error) { return "Davids-MacBook-Pro.local", nil }
	t.Cleanup(func() { sessionHostname = origHost })

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Claude Code via Hook (SessionStart)
	claudeIn, _ := json.Marshal(map[string]any{
		"hook_event_name": "SessionStart",
		"session_id":      "a7f31234-9999-4444-8888-111122223333",
		"cwd":             repo,
	})
	var out bytes.Buffer
	Hook(bytes.NewReader(claudeIn), &out)

	got, ok := ReadActiveSession(repo, time.Minute, time.Now())
	if !ok {
		t.Fatalf("expected Claude active session marker at %s", ActiveSessionPath(repo))
	}
	if got.Harness != "claude" || got.Agent != "claude-davids-macbook-pro-a7f31234" || got.Explicit {
		t.Fatalf("unexpected Claude active session: %+v", got)
	}
	st, err := os.Stat(ActiveSessionPath(repo))
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("marker permissions = %o, want 0600", perm)
	}

	// 2. Codex CLI via CodexHook (PreToolUse)
	codexIn, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"session_id":      "9b1c8888-aaaa-bbbb-cccc-ddddeeeeffff",
		"cwd":             repo,
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": "cub unit list"},
	})
	out.Reset()
	CodexHook(bytes.NewReader(codexIn), &out)

	got, ok = ReadActiveSession(repo, time.Minute, time.Now())
	if !ok {
		t.Fatalf("expected Codex active session marker")
	}
	if got.Harness != "codex" || got.Agent != "codex-davids-macbook-pro-9b1c8888" {
		t.Fatalf("unexpected Codex active session: %+v", got)
	}

	// 3. Google Antigravity via AntigravityHook (PreToolUse)
	agyIn, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "f42e7777-1111-2222-3333-444455556666",
		"cwd":            repo,
		"toolCall": map[string]any{
			"id":   "tc-1",
			"name": "run_command",
			"args": map[string]any{"CommandLine": "cub unit list"},
		},
	})
	out.Reset()
	AntigravityHook(bytes.NewReader(agyIn), &out)

	got, ok = ReadActiveSession(repo, time.Minute, time.Now())
	if !ok {
		t.Fatalf("expected Antigravity active session marker")
	}
	if got.Harness != "agy" || got.Agent != "agy-davids-macbook-pro-f42e7777" {
		t.Fatalf("unexpected Antigravity active session: %+v", got)
	}
}

func TestActiveSessionExplicitOverrideAndTTL(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CONFIGHUB_AGENT", "ci-release-bot")
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	repo := t.TempDir()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	rec, err := RecordActiveSession(repo, "codex", "abcd1234", now)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Agent != "ci-release-bot" || !rec.Explicit {
		t.Fatalf("explicit CONFIGHUB_AGENT must win; got %+v", rec)
	}
	if _, ok := ReadActiveSession(repo, 15*time.Second, now.Add(10*time.Second)); !ok {
		t.Fatalf("expected marker to be fresh at +10s")
	}
	if _, ok := ReadActiveSession(repo, 15*time.Second, now.Add(20*time.Second)); ok {
		t.Fatalf("expected marker to expire at +20s")
	}
}

func TestAgentStatusTransparency(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CONFIGHUB_AGENT", "")
	t.Setenv("CONFIGHUB_SESSION_ID", "")
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	origHost := sessionHostname
	sessionHostname = func() (string, error) { return "alexismac.local", nil }
	t.Cleanup(func() { sessionHostname = origHost })

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordActiveSession(repo, "codex", "deadbeef-1234", time.Now()); err != nil {
		t.Fatal(err)
	}

	var plain bytes.Buffer
	if err := AgentStatus([]string{"--dir", repo}, &plain); err != nil {
		t.Fatal(err)
	}
	text := plain.String()
	for _, want := range []string{
		"agent:    codex-alexismac-deadbeef",
		"active session (codex,",
		"session:  deadbeef-1234",
		"[Zero Hub mode]",
		"profile:  none",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("AgentStatus plain output missing %q:\n%s", want, text)
		}
	}

	var jbuf bytes.Buffer
	if err := AgentStatus([]string{"--dir", repo, "--json"}, &jbuf); err != nil {
		t.Fatal(err)
	}
	var report agentStatusReport
	if err := json.Unmarshal(jbuf.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON from AgentStatus: %v\n%s", err, jbuf.String())
	}
	if report.Agent != "codex-alexismac-deadbeef" || !report.MarkerFresh || report.SessionID != "deadbeef-1234" {
		t.Fatalf("unexpected JSON report: %+v", report)
	}
}
