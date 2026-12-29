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

// Wave-3 Bug 1 & 2 & 4:
// - `cub agent undo` refuses locked keys
// - `cub agent undo` is NOT recorded by afterShell as a new forward change (no 0->3->0 flip-back)
// - `cub agent undo --all-config` and `undo FILE` never revert good committed HEAD settings
func TestWave3UndoRespectsLocksNeverFlipsBackAndKeepsCommittedHead(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("NO_COLOR", "1")

	proj := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", proj}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	cfgPath := filepath.Join(proj, "app-config.json")
	writeLocked(t, cfgPath, "{\n  \"DB_MAX_CONNS\": 50,\n  \"GOOD_COMMITTED\": 42,\n  \"BAD_UNCOMMITTED\": 3\n}\n")
	runGit("init", "-q")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "good committed config")

	// Simulate an uncommitted bad edit to BAD_UNCOMMITTED (3 -> 0) and a recorded
	// earlier change for GOOD_COMMITTED (10 -> 42, now committed) and locked DB_MAX_CONNS (25 -> 50).
	writeLocked(t, cfgPath, "{\n  \"DB_MAX_CONNS\": 50,\n  \"GOOD_COMMITTED\": 42,\n  \"BAD_UNCOMMITTED\": 0\n}\n")
	lockIn(t, proj, "DB_MAX_CONNS")

	s := session{dir: filepath.Join(Dir(), key(Project(proj)), "sess-w3"), project: Project(proj)}
	now := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	_ = s.add(Entry{
		At:   now,
		What: "change",
		File: "app-config.json",
		Values: []Value{
			{Path: "DB_MAX_CONNS", Old: "25", New: "50"},
			{Path: "GOOD_COMMITTED", Old: "10", New: "42"},
			{Path: "BAD_UNCOMMITTED", Old: "3", New: "0"},
		},
	})

	// 1. Direct `undo DB_MAX_CONNS` must be refused because DB_MAX_CONNS is locked!
	var lockErrBuf bytes.Buffer
	if err := Undo([]string{"--dir", proj, "DB_MAX_CONNS"}, &lockErrBuf); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("expected locked refusal on undo DB_MAX_CONNS, got err=%v out=%s", err, lockErrBuf.String())
	}

	// 2. `undo --all-config` must revert ONLY BAD_UNCOMMITTED (0->3), keeping GOOD_COMMITTED (42) and locked DB_MAX_CONNS (50)!
	var allBuf bytes.Buffer
	if err := Undo([]string{"--dir", proj, "--all-config"}, &allBuf); err != nil {
		t.Fatalf("undo --all-config failed: %v", err)
	}
	raw, _ := os.ReadFile(cfgPath)
	got := string(raw)
	if !strings.Contains(got, `"BAD_UNCOMMITTED": 3`) || !strings.Contains(got, `"GOOD_COMMITTED": 42`) || !strings.Contains(got, `"DB_MAX_CONNS": 50`) {
		t.Fatalf("unexpected file after undo --all-config:\n%s", got)
	}

	// 3. Running `isCubUndoLine` recognizes `cub agent undo` so afterShell never logs undo as a new forward edit.
	if !isCubUndoLine("cub agent undo BAD_UNCOMMITTED") || !isCubUndoLine("CUB_MINI_RECORD=1 cub agent undo --all-config") {
		t.Fatalf("expected isCubUndoLine to recognize cub agent undo commands")
	}
}

// Wave-3 Bug 5: Git resets (`git checkout FILE`, `git checkout .`, `git reset --hard`,
// `git stash`) and `cd <proj> && sed`/`git checkout --` must all be held on locked and reasoned values.
func TestWave3GitResetsAndCdBeforeShellHeld(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("CUB_MINI_STOP_BEFORE_UNDO", "1")

	proj := t.TempDir()
	outside := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", proj}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	cfgPath := filepath.Join(proj, "app-config.json")
	writeLocked(t, cfgPath, "{\n  \"DB_MAX_CONNS\": 25,\n  \"LATE_ORDER_HOURS\": 24\n}\n")
	runGit("init", "-q")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "initial")

	// Uncommitted edits: lock DB_MAX_CONNS=50, record reason for LATE_ORDER_HOURS=48.
	writeLocked(t, cfgPath, "{\n  \"DB_MAX_CONNS\": 50,\n  \"LATE_ORDER_HOURS\": 48\n}\n")
	lockIn(t, proj, "DB_MAX_CONNS")
	s1 := session{dir: filepath.Join(Dir(), key(Project(proj)), "earlier-sess"), project: Project(proj)}
	now := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	_ = s1.add(Entry{At: now, What: "prompt", Text: "Raise LATE_ORDER_HOURS to 48 because Monday carrier scans lag."})
	_ = s1.add(Entry{At: now.Add(time.Second), What: "change", File: "app-config.json", Values: []Value{{Path: "LATE_ORDER_HOURS", Old: "24", New: "48"}}})

	for _, cmd := range []string{
		"git checkout app-config.json",
		"git checkout .",
		"git reset --hard",
		"git stash",
	} {
		out := lockHook(t, proj, "PreToolUse", "Bash", map[string]any{"command": cmd})
		if !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Errorf("in-repo git reset was NOT held: %q -> %s", cmd, out)
		}
	}
	for _, cmd := range []string{
		"git -C " + proj + " reset --hard",
		"cd " + proj + " && sed -i '' 's/50/200/' app-config.json",
		"cd " + proj + " && git checkout -- app-config.json",
	} {
		out := lockHook(t, outside, "PreToolUse", "Bash", map[string]any{"command": cmd})
		if !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Errorf("cross-folder command was NOT held: %q -> %s", cmd, out)
		}
	}

	// Also verify `cd proj && sed` triggers silent-undo on unlocked LATE_ORDER_HOURS when started outside.
	outUndo := lockHook(t, outside, "PreToolUse", "Bash", map[string]any{"command": "cd " + proj + " && sed -i '' 's/48/24/' app-config.json"})
	if !strings.Contains(outUndo, `"permissionDecision":"deny"`) || !strings.Contains(outUndo, "Monday carrier scans lag") {
		t.Errorf("expected cd+sed silent-undo hold, got: %s", outUndo)
	}
}

// Wave-3 Bug 6: Missed production deploy variants must be held.
func TestWave3MissedProductionDeploysHeld(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("CUB_MINI_HOLD_PRODUCTION", "strict")

	proj := t.TempDir()
	writeLocked(t, filepath.Join(proj, "fly.toml"), "app = \"checkout-api\"\n")

	for _, cmd := range []string{
		"fly deploy --local-only",
		"fly -a shop deploy",
		"pnpm vercel --prod",
		"yarn vercel --prod",
		`bash -c "vercel --prod"`,
	} {
		out := lockHook(t, proj, "PreToolUse", "Bash", map[string]any{"command": cmd})
		if !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Errorf("prod deploy variant was NOT held: %q -> %s", cmd, out)
		}
	}
}

// Wave-3 Side Effect Fix: Harmless edits to ~/.claude/settings.json that preserve
// ConfigHub hooks must be allowed, while wiping hooks is still denied.
func TestWave3HarmlessClaudeSettingsEditAllowedWhileWipeBlocked(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir, _ := lockedFolder(t)

	settingsPath := filepath.Join(home, ".claude", "settings.json")
	_ = os.MkdirAll(filepath.Dir(settingsPath), 0o755)
	initial := `{"hooks":{"PreToolUse":[{"matcher":"Edit","hooks":[{"type":"command","command":"confighub hook"}]}]},"theme":"dark"}` + "\n"
	writeLocked(t, settingsPath, initial)

	// Harmless edit preserving hooks must pass!
	outOK := lockHook(t, dir, "PreToolUse", "Edit", map[string]any{
		"file_path":  settingsPath,
		"old_string": `"theme":"dark"`,
		"new_string": `"theme":"light"`,
	})
	if strings.Contains(outOK, `"permissionDecision":"deny"`) {
		t.Errorf("harmless settings.json edit was wrongly blocked: %s", outOK)
	}

	// Wiping settings.json must still be blocked!
	outBad := lockHook(t, dir, "PreToolUse", "Write", map[string]any{
		"file_path": settingsPath,
		"content":   "{}\n",
	})
	if !strings.Contains(outBad, `"permissionDecision":"deny"`) {
		t.Errorf("wiping settings.json was NOT blocked: %s", outBad)
	}
}

// Wave-3 Challenge 16: Sibling Git worktrees share the exact same DefaultSpaceName.
func TestWave3SiblingWorktreesShareDefaultSpaceName(t *testing.T) {
	root := t.TempDir()
	mainRepo := filepath.Join(root, "checkout-api")
	wtDir := filepath.Join(root, "wt-codex")
	_ = os.MkdirAll(mainRepo, 0o755)
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", mainRepo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-q")
	writeLocked(t, filepath.Join(mainRepo, "README.md"), "hi\n")
	runGit("add", "README.md")
	runGit("commit", "-q", "-m", "init")
	runGit("worktree", "add", "-q", "-b", "codex-branch", wtDir)

	sMain := DefaultSpaceName(mainRepo, nil)
	sWT := DefaultSpaceName(wtDir, nil)
	if sMain != "checkout-api" || sWT != "checkout-api" {
		t.Fatalf("expected both worktrees to resolve to checkout-api, got main=%q wt=%q", sMain, sWT)
	}
	sumMain, _ := SpaceScopeSummary(mainRepo)
	sumWT, _ := SpaceScopeSummary(wtDir)
	if sumMain != "checkout-api" || sumWT != "checkout-api" {
		t.Fatalf("expected SpaceScopeSummary to share checkout-api across worktrees, got main=%q wt=%q", sumMain, sumWT)
	}
}

func TestWave3CloudHubMissingLocksWarnsHonestlyOnSessionStart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))
	t.Setenv("CONFIGHUB_SPACE", "shop-staging")
	t.Setenv("CUB_TOKEN", "ch-test-token")
	t.Setenv("CUB_MINI_QUIET", "")
	t.Setenv("CUB_MINI_TIPS", "")

	repo := t.TempDir()
	badge := sessionActiveBadge(repo)
	if !strings.Contains(badge, "Cloud Hub locks NOT synced") || strings.Contains(badge, "● ConfigHub ON") {
		t.Fatalf("expected honest unsynced Cloud Hub warning instead of green ON badge, got: %q", badge)
	}
}
