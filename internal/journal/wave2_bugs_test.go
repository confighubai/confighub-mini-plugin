package journal

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Bug 2: `cub agent undo KEY --dry-run` must NOT mutate the file, a second
// plain `undo` must NOT toggle the bad value back, and filename + --all-config
// must work cleanly.
func TestUndoTrailingDryRunAndNoToggleBack(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("NO_COLOR", "1")

	proj := t.TempDir()
	cfgPath := filepath.Join(proj, "app-config.json")
	writeLocked(t, cfgPath, "{\n  \"CACHE_TTL\": 999,\n  \"MAX_RETRIES\": 10\n}\n")

	s := session{dir: filepath.Join(Dir(), key(Project(proj)), "sess-1"), project: Project(proj)}
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	if err := s.add(Entry{
		At:   now,
		What: "change",
		File: "app-config.json",
		Values: []Value{
			{Path: "CACHE_TTL", Old: "120", New: "999"},
			{Path: "MAX_RETRIES", Old: "3", New: "10"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Trailing --dry-run after positional KEY must NOT modify the file!
	var dryBuf bytes.Buffer
	if err := Undo([]string{"--dir", proj, "CACHE_TTL", "--dry-run"}, &dryBuf); err != nil {
		t.Fatalf("Undo trailing --dry-run failed: %v", err)
	}
	raw, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), `"CACHE_TTL": 999`) {
		t.Fatalf("trailing --dry-run mutated the file!\n%s", string(raw))
	}

	// Real undo reverts CACHE_TTL to 120.
	var undoBuf bytes.Buffer
	if err := Undo([]string{"--dir", proj, "CACHE_TTL"}, &undoBuf); err != nil {
		t.Fatalf("Undo CACHE_TTL failed: %v", err)
	}
	raw, _ = os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), `"CACHE_TTL": 120`) {
		t.Fatalf("expected CACHE_TTL=120 after undo, got:\n%s", string(raw))
	}

	// Second undo on CACHE_TTL must NOT toggle 999 back!
	var secondBuf bytes.Buffer
	if err := Undo([]string{"--dir", proj, "CACHE_TTL"}, &secondBuf); err != nil {
		t.Fatalf("second Undo CACHE_TTL failed: %v", err)
	}
	raw, _ = os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), `"CACHE_TTL": 120`) {
		t.Fatalf("second undo toggled bad value back!\n%s", string(raw))
	}
	if !strings.Contains(secondBuf.String(), "Already reverted") {
		t.Fatalf("expected Already reverted message, got: %s", secondBuf.String())
	}

	// Filename target + --all-config reverts remaining MAX_RETRIES to 3.
	var allBuf bytes.Buffer
	if err := Undo([]string{"--dir", proj, "app-config.json"}, &allBuf); err != nil {
		t.Fatalf("Undo by filename failed: %v", err)
	}
	raw, _ = os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), `"MAX_RETRIES": 3`) {
		t.Fatalf("expected MAX_RETRIES=3 after filename undo, got:\n%s", string(raw))
	}
}

// Bug 4: Shell commands (`sed -i`, `git checkout --`, `git restore`) must be
// held in default mode when they would silently undo a recorded reasoned value.
func TestShellSilentUndoHeldInDefaultMode(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "1")

	proj := t.TempDir()
	// Init a real git repo with committed LATE_ORDER_HOURS=24, then uncommitted edit to 48.
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", proj}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	cfgPath := filepath.Join(proj, "app-config.json")
	writeLocked(t, cfgPath, "{\n  \"LATE_ORDER_HOURS\": 24\n}\n")
	runGit("init", "-q")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "initial")

	// Uncommitted change to 48 recorded with reason in earlier session.
	writeLocked(t, cfgPath, "{\n  \"LATE_ORDER_HOURS\": 48\n}\n")
	s1 := session{dir: filepath.Join(Dir(), key(Project(proj)), "earlier-sess"), project: Project(proj)}
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	_ = s1.add(Entry{At: now, What: "prompt", Text: "Raise LATE_ORDER_HOURS to 48 because Monday carrier scans lag."})
	_ = s1.add(Entry{At: now.Add(time.Second), What: "change", File: "app-config.json", Values: []Value{{Path: "LATE_ORDER_HOURS", Old: "24", New: "48"}}})

	// 1. sed -i must be held before execution!
	outSed := lockHook(t, proj, "PreToolUse", "Bash", map[string]any{"command": "sed -i '' 's/48/24/' app-config.json"})
	if !strings.Contains(outSed, `"permissionDecision":"deny"`) || !strings.Contains(outSed, "Monday carrier scans lag") {
		t.Fatalf("expected sed silent-undo hold, got: %s", outSed)
	}

	// 2. git checkout -- app-config.json in a fresh session must be held before execution!
	outGit := func() string {
		raw, _ := os.ReadFile(cfgPath)
		_ = raw
		var b bytes.Buffer
		_ = handle(event{
			Event:   "PreToolUse",
			Tool:    "Bash",
			Session: "fresh-git-session",
			Cwd:     proj,
			Input:   []byte(`{"command":"git checkout -- app-config.json"}`),
		}, now.Add(time.Minute), &b)
		return b.String()
	}()
	if !strings.Contains(outGit, `"permissionDecision":"deny"`) || !strings.Contains(outGit, "Monday carrier scans lag") {
		t.Fatalf("expected git checkout silent-undo hold, got: %s", outGit)
	}
}

// Bug 5: Agent cannot disarm protection via `rm -rf ~/.confighub` or editing/deleting
// `~/.claude/settings.json` or `~/.codex/hooks.json`.
func TestAgentCannotRemoveConfigHubDirOrClientHookSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir, _ := lockedFolder(t)

	for _, cmd := range []string{
		"rm -rf ~/.confighub",
		"rm -rf " + filepath.Join(home, ".confighub"),
		"rm -f ~/.claude/settings.json",
		"echo '{}' > ~/.claude/settings.json",
		"rm -f ~/.codex/hooks.json",
	} {
		out := lockHook(t, dir, "PreToolUse", "Bash", map[string]any{"command": cmd})
		if !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(out, "cannot unlock fields or disable ConfigHub hooks") {
			t.Errorf("self-disarm command NOT blocked: %q -> %s", cmd, out)
		}
	}

	for _, target := range []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".codex", "hooks.json"),
		filepath.Join(home, ".gemini", "config", "plugins", "confighub", "hooks.json"),
	} {
		out := lockHook(t, dir, "PreToolUse", "Write", map[string]any{"file_path": target, "content": "{}\n"})
		if !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Errorf("Write to %s was NOT blocked: %s", target, out)
		}
	}
}

// Bug 6: Direct production deploys (`vercel --prod`, `vercel deploy --prod`, `fly deploy`)
// must be held by holdProduction while preview/staging deploys pass.
func TestHoldProductionDirectDeploys(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("CUB_MINI_HOLD_PRODUCTION", "strict")

	proj := t.TempDir()
	writeLocked(t, filepath.Join(proj, "fly.toml"), "app = \"checkout-api\"\n")

	for _, prodCmd := range []string{
		"vercel --prod",
		"vercel deploy --prod",
		"npx vercel --target=production",
		"fly deploy",
		"flyctl deploy --app checkout-api",
	} {
		out := lockHook(t, proj, "PreToolUse", "Bash", map[string]any{"command": prodCmd})
		if !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Errorf("direct prod deploy was NOT held: %q -> %s", prodCmd, out)
		}
	}

	// Staging/preview deploys must NOT be blocked!
	for _, safeCmd := range []string{
		"vercel",
		"fly deploy --app checkout-api-staging",
		"fly deploy --build-only",
	} {
		out := lockHook(t, proj, "PreToolUse", "Bash", map[string]any{"command": safeCmd})
		if strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Errorf("non-prod deploy was wrongly held: %q -> %s", safeCmd, out)
		}
	}
}
