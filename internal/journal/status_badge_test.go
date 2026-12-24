package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnOffStatusBadgesAndSessionStartHint(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	proj := filepath.Join(tmp, "app")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("AGY_PLUGINS_DIR", filepath.Join(home, ".gemini", "config", "plugins"))
	t.Setenv("CUB_MINI_CHANGES_DIR", filepath.Join(home, "changes"))
	t.Setenv("CUB_MINI_HALT_FILE", filepath.Join(home, ".confighub", "halt"))
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv("CUB_MINI_QUIET", "")
	t.Setenv("CUB_MINI_BADGE", "")
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("CONFIGHUB_SESSION_ID", "")
	t.Setenv("NO_COLOR", "1")

	// 1. Fresh unwired machine -> StatusCard & AgentStatus show "○ ConfigHub OFF"
	var cardBuf bytes.Buffer
	if err := StatusCard([]string{"--dir", proj}, &cardBuf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cardBuf.String(), "○ ConfigHub OFF") {
		t.Fatalf("expected OFF badge in StatusCard, got:\n%s", cardBuf.String())
	}

	var statusBuf bytes.Buffer
	if err := AgentStatus([]string{"--dir", proj}, &statusBuf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusBuf.String(), "○ ConfigHub OFF") {
		t.Fatalf("expected OFF badge in AgentStatus, got:\n%s", statusBuf.String())
	}

	// 2. Session-scoped hooks active -> shows "● ConfigHub ON" (and ANSI green with FORCE_COLOR=1)
	t.Setenv("CONFIGHUB_SESSION_ID", "sess-test-123")
	_ = os.Unsetenv("NO_COLOR")
	t.Setenv("FORCE_COLOR", "1")
	cardBuf.Reset()
	if err := StatusCard([]string{"--dir", proj}, &cardBuf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cardBuf.String(), "\x1b[32m● ConfigHub ON\x1b[0m") || !strings.Contains(cardBuf.String(), "Space: app (local durable") {
		t.Fatalf("expected ANSI green ON badge with Space scope pill, got:\n%q", cardBuf.String())
	}

	// 3. SessionStart with named Space & lock emits compact "● ConfigHub ON" systemMessage
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("NO_COLOR", "1")
	// Mark first-chat already shown so we specifically test sessionActiveBadge
	if err := markFirstChatShown(filepath.Join(Dir(), firstChatMarkerFile)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIGHUB_SPACE", "shop-staging")
	if err := FieldLocks([]string{"--dir", proj, "DB_MAX_CONNS", "--reason", "RDS ceiling"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"session_id":      "s-badge",
		"cwd":             proj,
		"hook_event_name": "SessionStart",
	})
	var hookOut bytes.Buffer
	Hook(bytes.NewReader(b), &hookOut)
	if !strings.Contains(hookOut.String(), "● ConfigHub ON") || !strings.Contains(hookOut.String(), "shop-staging") || !strings.Contains(hookOut.String(), "1 lock(s) armed") {
		t.Fatalf("expected ON SessionStart badge with space & locks, got: %q", hookOut.String())
	}

	// 4. CUB_MINI_QUIET=1 silences SessionStart badge
	t.Setenv("CUB_MINI_QUIET", "1")
	hookOut.Reset()
	Hook(bytes.NewReader(b), &hookOut)
	if strings.TrimSpace(hookOut.String()) != "" {
		t.Fatalf("expected silence when CUB_MINI_QUIET=1, got: %q", hookOut.String())
	}

	// 5. Halt file -> "⛔ ConfigHub HALTED" in both StatusCard and SessionStart
	t.Setenv("CUB_MINI_QUIET", "")
	haltPath := filepath.Join(home, ".confighub", "halt")
	if err := os.MkdirAll(filepath.Dir(haltPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(haltPath, []byte("stop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cardBuf.Reset()
	if err := StatusCard([]string{"--dir", proj}, &cardBuf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cardBuf.String(), "⛔ ConfigHub HALTED") {
		t.Fatalf("expected HALTED badge in StatusCard, got:\n%s", cardBuf.String())
	}
	hookOut.Reset()
	Hook(bytes.NewReader(b), &hookOut)
	if !strings.Contains(hookOut.String(), "⛔ ConfigHub HALTED") {
		t.Fatalf("expected HALTED badge on SessionStart, got: %q", hookOut.String())
	}
}
