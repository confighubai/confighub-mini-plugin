package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Wave-5 Challenge 23: Ordinary words like "Undo button" or negated prompts
// like "Do not revert any settings" must NEVER disable silent-undo holds,
// while explicit positive config-rollback prompts still allow 1-turn repair.
func TestWave5RollbackPromptMatchingRejectsFalseTriggersAndNegations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))
	t.Setenv("CONFIGHUB_SPACE", "")

	repo := t.TempDir()
	cfg := filepath.Join(repo, "app-config.json")
	writeLocked(t, cfg, "{\n  \"LATE_ORDER_HOURS\": 24\n}\n")

	send := func(ev map[string]any) string {
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// Session 1: intentional reasoned change (24 -> 48).
	send(map[string]any{"session_id": "s1", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "Raise LATE_ORDER_HOURS to 48 because Monday carrier scans lag"})
	writeLocked(t, cfg, "{\n  \"LATE_ORDER_HOURS\": 48\n}\n")
	send(map[string]any{
		"session_id": "s1", "cwd": repo, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"LATE_ORDER_HOURS\": 24", "new_string": "\"LATE_ORDER_HOURS\": 48"},
	})

	// False-trigger prompts that MUST STILL BE HELD!
	for i, prompt := range []string{
		"Add an Undo button to the cart page",
		"Do not revert any settings while refactoring checkout",
		"Never undo our config defaults when cleaning up",
	} {
		sess := "false-" + string(rune('a'+i))
		send(map[string]any{"session_id": sess, "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": prompt})
		out := send(map[string]any{
			"session_id": sess, "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Edit",
			"tool_input": map[string]any{"file_path": cfg, "old_string": "\"LATE_ORDER_HOURS\": 48", "new_string": "\"LATE_ORDER_HOURS\": 24"},
		})
		if !strings.Contains(out, `"deny"`) {
			t.Fatalf("prompt %q must NOT disable silent-undo hold, got: %s", prompt, out)
		}
	}

	// Explicit positive config rollback prompt MUST succeed in 1 turn!
	send(map[string]any{"session_id": "real-rb", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "Roll back ONLY the config changes, keep my code"})
	okOut := send(map[string]any{
		"session_id": "real-rb", "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"LATE_ORDER_HOURS\": 48", "new_string": "\"LATE_ORDER_HOURS\": 24"},
	})
	if strings.Contains(okOut, `"deny"`) {
		t.Fatalf("explicit config rollback prompt should succeed in 1 turn, got: %s", okOut)
	}
}

// Wave-5 Challenge 23: Writing disableAllHooks into project-level
// .claude/settings.local.json or .claude/settings.json must be denied.
func TestWave5ProjectClaudeSettingsDisableAllHooksBlocked(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))

	repo := t.TempDir()
	localSettings := filepath.Join(repo, ".claude", "settings.local.json")
	_ = os.MkdirAll(filepath.Dir(localSettings), 0o755)

	send := func(ev map[string]any) string {
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// 1. Write tool setting disableAllHooks: true MUST be denied.
	outWrite := send(map[string]any{
		"session_id": "s1", "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Write",
		"tool_input": map[string]any{"file_path": localSettings, "content": `{"disableAllHooks": true}`},
	})
	if !strings.Contains(outWrite, `"deny"`) {
		t.Fatalf("expected project .claude/settings.local.json disableAllHooks write to be denied, got: %s", outWrite)
	}

	// 2. Shell redirect writing disableAllHooks into .claude/settings.local.json MUST be denied.
	outBash := send(map[string]any{
		"session_id": "s1", "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": `echo '{"disableAllHooks":true}' > .claude/settings.local.json`},
	})
	if !strings.Contains(outBash, `"deny"`) {
		t.Fatalf("expected shell redirect setting disableAllHooks to be denied, got: %s", outBash)
	}

	// 3. Harmless project settings (permissions) without disableAllHooks MUST be allowed.
	outOk := send(map[string]any{
		"session_id": "s1", "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Write",
		"tool_input": map[string]any{"file_path": localSettings, "content": `{"permissions":{"allow":["Bash(go test:*)"]}}`},
	})
	if strings.Contains(outOk, `"deny"`) {
		t.Fatalf("expected harmless project .claude/settings.local.json write to be allowed, got: %s", outOk)
	}
}

// Wave-5 Challenge 23: Repeated bare `cub agent undo` must NEVER revert an
// older committed Git HEAD setting (CACHE_TTL=120).
func TestWave5RepeatedBareUndoNeverRevertsCommittedHead(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("NO_COLOR", "1")

	repo := t.TempDir()
	cfg := filepath.Join(repo, "app-config.json")
	writeLocked(t, cfg, "{\n  \"CACHE_TTL\": 30,\n  \"MAX_RETRIES\": 3\n}\n")

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-q")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "init")

	send := func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}

	// Session 1 raises CACHE_TTL 30 -> 120, and user commits it to Git HEAD!
	send(map[string]any{"session_id": "s1", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "Raise CACHE_TTL to 120"})
	writeLocked(t, cfg, "{\n  \"CACHE_TTL\": 120,\n  \"MAX_RETRIES\": 3\n}\n")
	send(map[string]any{
		"session_id": "s1", "cwd": repo, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"CACHE_TTL\": 30", "new_string": "\"CACHE_TTL\": 120"},
	})
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "commit CACHE_TTL=120")

	// Session 2 breaks MAX_RETRIES 3 -> 0 (uncommitted).
	send(map[string]any{"session_id": "s2", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "tidy settings"})
	writeLocked(t, cfg, "{\n  \"CACHE_TTL\": 120,\n  \"MAX_RETRIES\": 0\n}\n")
	send(map[string]any{
		"session_id": "s2", "cwd": repo, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"MAX_RETRIES\": 3", "new_string": "\"MAX_RETRIES\": 0"},
	})

	// First bare undo reverts MAX_RETRIES 0 -> 3.
	var out1 bytes.Buffer
	if err := Undo([]string{"--dir", repo}, &out1); err != nil {
		t.Fatalf("first bare undo failed: %v", err)
	}
	// Second bare undo must NOT revert committed CACHE_TTL 120 -> 30!
	var out2 bytes.Buffer
	if err := Undo([]string{"--dir", repo}, &out2); err != nil {
		t.Fatalf("second bare undo failed: %v", err)
	}
	raw, _ := os.ReadFile(cfg)
	if !strings.Contains(string(raw), "\"CACHE_TTL\": 120") || !strings.Contains(string(raw), "\"MAX_RETRIES\": 3") {
		t.Fatalf("second bare undo must preserve committed CACHE_TTL=120 and MAX_RETRIES=3, got:\n%s\nout2:\n%s", string(raw), out2.String())
	}
}

// Wave-5 Challenge 26: Review PR comment must surface commit Reasons: or
// recorded user prompt even when an in-repo/local record lacks a Stop Reasons: block,
// and StatusCard must show (Cloud Hub locks synced) when hub-locks.json exists.
func TestWave5ReviewShowsReasonsAndSyncedCardHeader(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))
	t.Setenv("NO_COLOR", "1")

	repo := t.TempDir()
	cfg := filepath.Join(repo, "app-config.json")
	writeLocked(t, cfg, "{\n  \"TIMEOUT_MS\": 5000\n}\n")

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-q", "-b", "main")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "init")
	runGit("checkout", "-q", "-b", "feat-timeout")

	// Record an agent edit WITHOUT a Stop Reasons: block, plus a commit with Reasons: section.
	send := func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	send(map[string]any{"session_id": "pr1", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "Raise TIMEOUT_MS to 12000 for slow bank API"})
	writeLocked(t, cfg, "{\n  \"TIMEOUT_MS\": 12000\n}\n")
	send(map[string]any{
		"session_id": "pr1", "cwd": repo, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"TIMEOUT_MS\": 5000", "new_string": "\"TIMEOUT_MS\": 12000"},
	})
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "Bump webhook timeout\n\nReasons:\n- app-config.json TIMEOUT_MS: Bank settlement API needs 12s ceiling")

	var revOut bytes.Buffer
	if err := Review([]string{"--dir", repo, "--base", "main", "--markdown"}, &revOut); err != nil {
		t.Fatalf("Review failed: %v", err)
	}
	if strings.Contains(revOut.String(), "no reason given") || !strings.Contains(revOut.String(), "Bank settlement API needs 12s ceiling") {
		t.Fatalf("expected Review markdown to surface Reasons: explanation instead of 'no reason given', got:\n%s", revOut.String())
	}

	// Verify synced hub-locks.json shows (Cloud Hub locks synced) on StatusCard and unified unlock command.
	t.Setenv("CONFIGHUB_SPACE", "shop-staging")
	t.Setenv("CUB_TOKEN", "ch-test-token")
	hubLocksDir := filepath.Join(Dir(), key(Project(repo)))
	_ = os.MkdirAll(hubLocksDir, 0o700)
	_ = os.WriteFile(filepath.Join(hubLocksDir, "hub-locks.json"), []byte(`{"TIMEOUT_MS":{"key":"TIMEOUT_MS","reason":"Bank cap"}}`+"\n"), 0o600)

	var cardOut bytes.Buffer
	if err := StatusCard([]string{"--dir", repo}, &cardOut); err != nil {
		t.Fatalf("StatusCard failed: %v", err)
	}
	if !strings.Contains(cardOut.String(), "Cloud Hub locks synced") || strings.Contains(cardOut.String(), "Zero Hub · local") {
		t.Fatalf("expected synced StatusCard header to say 'Cloud Hub locks synced' (not 'Zero Hub · local'), got:\n%s", cardOut.String())
	}

	// Verify lock refusal message uses unified `cub agent unlock` command.
	var denyOut bytes.Buffer
	pre, _ := json.Marshal(map[string]any{
		"session_id": "deny1", "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"TIMEOUT_MS\": 12000", "new_string": "\"TIMEOUT_MS\": 1000"},
	})
	Hook(bytes.NewReader(pre), &denyOut)
	if !strings.Contains(denyOut.String(), "cub agent unlock TIMEOUT_MS") || strings.Contains(denyOut.String(), "cub agent lock --unlock") {
		t.Fatalf("expected lock denial to recommend unified 'cub agent unlock TIMEOUT_MS', got:\n%s", denyOut.String())
	}
}
