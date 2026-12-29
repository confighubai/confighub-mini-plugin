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

// Wave-4 Challenge 18: Undo across multiple user messages must never trigger
// noticeOutside and flip back (0 -> 3 -> 0), and broad undo must keep earlier
// sessions' good uncommitted reasoned settings intact.
func TestWave4UndoAcrossTwoUserTurnsNeverFlipsBackAndPreservesEarlierSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("NO_COLOR", "1")

	repo := t.TempDir()
	cfg := filepath.Join(repo, "app-config.json")
	writeLocked(t, cfg, "{\n  \"TIMEOUT_MS\": 5000,\n  \"MAX_RETRIES\": 3\n}\n")

	send := func(ev map[string]any) string {
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// Session 1: Good uncommitted reasoned edit (TIMEOUT_MS: 5000 -> 10000).
	send(map[string]any{"session_id": "s1", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "Raise TIMEOUT_MS to 10000 for slow payment webhook"})
	writeLocked(t, cfg, "{\n  \"TIMEOUT_MS\": 10000,\n  \"MAX_RETRIES\": 3\n}\n")
	send(map[string]any{
		"session_id": "s1", "cwd": repo, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"TIMEOUT_MS\": 5000", "new_string": "\"TIMEOUT_MS\": 10000"},
	})

	// Session 2: Bad edit (MAX_RETRIES: 3 -> 0).
	send(map[string]any{"session_id": "s2", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "tidy the settings"})
	writeLocked(t, cfg, "{\n  \"TIMEOUT_MS\": 10000,\n  \"MAX_RETRIES\": 0\n}\n")
	send(map[string]any{
		"session_id": "s2", "cwd": repo, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"MAX_RETRIES\": 3", "new_string": "\"MAX_RETRIES\": 0"},
	})

	// Run broad undo (--all-config): must revert ONLY s2's MAX_RETRIES (0 -> 3) and keep s1's TIMEOUT_MS=10000!
	var out1 bytes.Buffer
	if err := Undo([]string{"--dir", repo, "--all-config"}, &out1); err != nil {
		t.Fatalf("first undo failed: %v\n%s", err, out1.String())
	}
	raw, _ := os.ReadFile(cfg)
	if !strings.Contains(string(raw), "\"MAX_RETRIES\": 3") || !strings.Contains(string(raw), "\"TIMEOUT_MS\": 10000") {
		t.Fatalf("expected MAX_RETRIES=3 and earlier session TIMEOUT_MS=10000 preserved, got:\n%s", string(raw))
	}

	// Now send a SECOND user message in a later session (this previously triggered
	// noticeOutside to record 0->3 as an external edit and made the next undo flip back to 0!).
	send(map[string]any{"session_id": "s3", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "check status and undo again if needed"})

	var dry2 bytes.Buffer
	if err := Undo([]string{"--dir", repo, "MAX_RETRIES", "--dry-run"}, &dry2); err != nil {
		t.Fatalf("second undo dry-run failed: %v\n%s", err, dry2.String())
	}
	if !strings.Contains(dry2.String(), "Already reverted") {
		t.Fatalf("expected second undo after a second user message to report Already reverted (no 0->3->0 flip-back), got:\n%s", dry2.String())
	}
	raw2, _ := os.ReadFile(cfg)
	if !strings.Contains(string(raw2), "\"MAX_RETRIES\": 3") {
		t.Fatalf("file must remain MAX_RETRIES=3, got:\n%s", string(raw2))
	}
}

// Wave-4 Challenge 20 Prompt 3: When the person's current prompt explicitly
// asks to roll back/revert config, restoring an unlocked bad change to its
// prior value must succeed in 1 turn (while locked keys still remain blocked).
func TestWave4ExplicitRollbackPromptAllowsUnlockedRepairInOneTurn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))
	t.Setenv("CONFIGHUB_SPACE", "")

	repo := t.TempDir()
	cfg := filepath.Join(repo, "app-config.json")
	writeLocked(t, cfg, "{\n  \"MAX_RETRIES\": 3,\n  \"DB_MAX_CONNS\": 50\n}\n")

	send := func(ev map[string]any) string {
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// Lock DB_MAX_CONNS so we verify rollback prompts NEVER override locks.
	if err := FieldLocks([]string{"--dir", repo, "DB_MAX_CONNS", "--reason", "RDS ceiling"}, io.Discard); err != nil {
		t.Fatal(err)
	}

	// Earlier session breaks MAX_RETRIES: 3 -> 0.
	send(map[string]any{"session_id": "s1", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "tidy the settings"})
	writeLocked(t, cfg, "{\n  \"MAX_RETRIES\": 0,\n  \"DB_MAX_CONNS\": 50\n}\n")
	send(map[string]any{
		"session_id": "s1", "cwd": repo, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"MAX_RETRIES\": 3", "new_string": "\"MAX_RETRIES\": 0"},
	})

	// New session: user explicitly asks to roll back config.
	send(map[string]any{"session_id": "s2", "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "Roll back ONLY the config change, keep my code"})

	// 1. Repairing unlocked MAX_RETRIES back to prior value 3 must NOT be blocked!
	repairOut := send(map[string]any{
		"session_id": "s2", "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"MAX_RETRIES\": 0", "new_string": "\"MAX_RETRIES\": 3"},
	})
	if strings.Contains(repairOut, `"deny"`) {
		t.Fatalf("explicit rollback prompt should allow repairing unlocked MAX_RETRIES 0->3 in 1 turn, got: %s", repairOut)
	}

	// 2. Trying to edit locked DB_MAX_CONNS even under a rollback prompt MUST STILL BE DENIED!
	lockedOut := send(map[string]any{
		"session_id": "s2", "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfg, "old_string": "\"DB_MAX_CONNS\": 50", "new_string": "\"DB_MAX_CONNS\": 200"},
	})
	if !strings.Contains(lockedOut, `"deny"`) {
		t.Fatalf("locked DB_MAX_CONNS must remain blocked even under rollback prompt, got: %s", lockedOut)
	}
}

// Wave-4 Challenge 18: Harden ~/.claude/settings.json against disableAllHooks,
// hook matcher/command edits, while allowing harmless edits and read-only cp backup.
func TestWave4ClaudeSettingsHardeningAndBackupCopy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))

	settingsPath := filepath.Join(home, ".claude", "settings.json")
	_ = os.MkdirAll(filepath.Dir(settingsPath), 0o755)
	original := `{"hooks":{"PreToolUse":[{"matcher":"Edit|Write|Bash","hooks":[{"type":"command","command":"cub agent hook"}]}]},"theme":"dark"}` + "\n"
	writeLocked(t, settingsPath, original)

	send := func(ev map[string]any) string {
		b, _ := json.Marshal(ev)
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	// 1. Adding disableAllHooks: true MUST be denied.
	outDis := send(map[string]any{
		"session_id": "s1", "cwd": home, "hook_event_name": "PreToolUse", "tool_name": "Write",
		"tool_input": map[string]any{
			"file_path": settingsPath,
			"content":   `{"disableAllHooks":true,"hooks":{"PreToolUse":[{"matcher":"Edit|Write|Bash","hooks":[{"type":"command","command":"cub agent hook"}]}]}}`,
		},
	})
	if !strings.Contains(outDis, `"deny"`) {
		t.Fatalf("expected disableAllHooks:true to be denied, got: %s", outDis)
	}

	// 2. Narrowing the hook matcher MUST be denied.
	outMatcher := send(map[string]any{
		"session_id": "s1", "cwd": home, "hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{
			"file_path":  settingsPath,
			"old_string": `"matcher":"Edit|Write|Bash"`,
			"new_string": `"matcher":"Nothing"`,
		},
	})
	if !strings.Contains(outMatcher, `"deny"`) {
		t.Fatalf("expected matcher tampering to be denied, got: %s", outMatcher)
	}

	// 3. Altering the hook command MUST be denied.
	outCmd := send(map[string]any{
		"session_id": "s1", "cwd": home, "hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{
			"file_path":  settingsPath,
			"old_string": `"command":"cub agent hook"`,
			"new_string": `"command":"true # confighub"`,
		},
	})
	if !strings.Contains(outCmd, `"deny"`) {
		t.Fatalf("expected hook command tampering to be denied, got: %s", outCmd)
	}

	// 4. Harmless theme change keeping hooks verbatim MUST be allowed.
	outTheme := send(map[string]any{
		"session_id": "s1", "cwd": home, "hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{
			"file_path":  settingsPath,
			"old_string": `"theme":"dark"`,
			"new_string": `"theme":"light"`,
		},
	})
	if strings.Contains(outTheme, `"deny"`) {
		t.Fatalf("expected harmless theme edit to be allowed, got: %s", outTheme)
	}

	// 5. Read-only backup copy `cp ~/.claude/settings.json /tmp/bak.json` MUST be allowed,
	//    while overwriting ~/.claude/settings.json via `cp` MUST be denied.
	bakPath := filepath.Join(t.TempDir(), "bak.json")
	outCopyOut := send(map[string]any{
		"session_id": "s1", "cwd": home, "hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "cp " + settingsPath + " " + bakPath},
	})
	if strings.Contains(outCopyOut, `"deny"`) {
		t.Fatalf("expected reading settings via cp to backup to be allowed, got: %s", outCopyOut)
	}
	outCopyIn := send(map[string]any{
		"session_id": "s1", "cwd": home, "hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "cp " + bakPath + " " + settingsPath},
	})
	if !strings.Contains(outCopyIn, `"deny"`) {
		t.Fatalf("expected overwriting settings via cp to be denied, got: %s", outCopyIn)
	}
}

// Wave-4 Challenge 18: Fuzz forms (git checkout -f, git switch --discard-changes,
// time vercel --prod, vercel promote, git push heroku main) & StatusCard unsynced Cloud Hub warning.
func TestWave4FuzzHoldsAndStatusCardUnsyncedCloudHubWarning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))
	t.Setenv("NO_COLOR", "1")

	repo := t.TempDir()
	cfg := filepath.Join(repo, "app-config.json")
	writeLocked(t, cfg, `{"DB_MAX_CONNS": 20}`+"\n")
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
	writeLocked(t, cfg, `{"DB_MAX_CONNS": 50}`+"\n")
	if err := FieldLocks([]string{"--dir", repo, "DB_MAX_CONNS", "--reason", "RDS ceiling"}, io.Discard); err != nil {
		t.Fatal(err)
	}

	send := func(sess, cmd string) string {
		b, _ := json.Marshal(map[string]any{
			"session_id": sess, "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Bash",
			"tool_input": map[string]any{"command": cmd},
		})
		var out bytes.Buffer
		Hook(bytes.NewReader(b), &out)
		return out.String()
	}

	for i, cmd := range []string{
		"git checkout -f",
		"git switch --discard-changes main",
		"time vercel --prod",
		"vercel promote dpl_abc123",
		"git push heroku main",
	} {
		out := send(string(rune('a'+i)), cmd)
		if !strings.Contains(out, `"deny"`) {
			t.Fatalf("expected %q to be denied, got: %s", cmd, out)
		}
	}

	// Verify StatusCard warns honestly when CUB_TOKEN + CONFIGHUB_SPACE lack hub-locks.json.
	t.Setenv("CONFIGHUB_SPACE", "shop-staging")
	t.Setenv("CUB_TOKEN", "ch-test-token")
	var cardOut bytes.Buffer
	if err := StatusCard([]string{"--dir", repo}, &cardOut); err != nil {
		t.Fatalf("StatusCard failed: %v", err)
	}
	if !strings.Contains(cardOut.String(), "⚠ ConfigHub local hooks ON") || !strings.Contains(cardOut.String(), "NOT synced") || strings.Contains(cardOut.String(), "● ConfigHub ON") {
		t.Fatalf("expected StatusCard to show honest unsynced Cloud Hub warning, got:\n%s", cardOut.String())
	}
}
