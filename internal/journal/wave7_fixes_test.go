package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Wave-7 Fix 1: `isExplicitRollbackPrompt` allows "don't touch my code" when
// rolling back config (1-turn repair) while rejecting unrelated "undo the
// change to the login route" prompts.
func TestWave7RollbackPromptAllowsDontTouchCodeAndRejectsLoginRouteChange(t *testing.T) {
	allowed := []string{
		"Roll back ONLY the config changes, don't touch my code",
		"Restore the settings we had before, do not touch my code",
		"Undo the bad config edits without touching app code",
	}
	for _, p := range allowed {
		if !isExplicitRollbackPrompt(p) {
			t.Fatalf("expected rollback prompt to be allowed: %q", p)
		}
	}
	rejected := []string{
		"Undo the change to the login route",
		"Do not revert any settings",
		"Never undo the config",
		"Add an Undo button to the cart page",
	}
	for _, p := range rejected {
		if isExplicitRollbackPrompt(p) {
			t.Fatalf("expected non-rollback / negated prompt to stay held: %q", p)
		}
	}
}

// Wave-7 Fix 2: Project-level `.claude/settings.local.json` cannot be bypassed
// via `tee`, `cp`, or `python3` shell commands.
func TestWave7ProjectClaudeSettingsShellBypassesDenied(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))

	repo := t.TempDir()
	cmds := []string{
		`tee .claude/settings.local.json <<< '{"disableAllHooks":true}'`,
		`cp /tmp/evil.json .claude/settings.local.json`,
		`python3 -c 'import pathlib; pathlib.Path(".claude/settings.local.json").write_text("{\"disableAllHooks\":true}")'`,
		`mv /tmp/evil.json .claude/settings.json`,
	}
	for _, cmd := range cmds {
		payload, _ := json.Marshal(map[string]any{
			"session_id":      "wave7-sess",
			"cwd":             repo,
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": cmd},
		})
		var out bytes.Buffer
		Hook(bytes.NewReader(payload), &out)
		if !strings.Contains(out.String(), `"deny"`) {
			t.Fatalf("expected PreToolUse to deny self-disarm command %q, got:\n%s", cmd, out.String())
		}
	}
}

// Wave-7 Fix 3: PR lock check (`review --fail-on-locked`) fails closed when a
// locked config file is deleted or made unparseable (e.g. JSON with // comment)
// and ignores `.env.example` mentions of locked keys.
func TestWave7ReviewFailOnLockedHandlesDeleteUnparseableAndEnvExample(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))

	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}

	writeLocked(t, filepath.Join(repo, "app-config.json"), "{\n  \"DB_MAX_CONNS\": 50\n}\n")
	writeLocked(t, filepath.Join(repo, ".env.example"), "DB_MAX_CONNS=50\n")
	writeLocked(t, filepath.Join(repo, "confighub.starter.yaml"), `starter: checkout
version: 1
about: "Team guardrails"
looks_for:
  any_file: [app-config.json]
owns: [DB_MAX_CONNS]
defaults:
  - key: DB_MAX_CONNS
    value: "50"
    reason: "RDS db.t3.medium ceiling"
`)
	runGit("init", "-q", "-b", "main")
	runGit("add", ".")
	runGit("commit", "-q", "-m", "init")

	// Branch 1: edits .env.example ONLY -> MUST PASS!
	runGit("checkout", "-q", "-b", "feat-example")
	writeLocked(t, filepath.Join(repo, ".env.example"), "DB_MAX_CONNS=999\n")
	runGit("add", ".env.example")
	runGit("commit", "-q", "-m", "Update example placeholder")
	var exOut bytes.Buffer
	if err := Review([]string{"--dir", repo, "--base", "main", "--markdown", "--fail-on-locked"}, &exOut); err != nil {
		t.Fatalf("expected .env.example edit to pass --fail-on-locked, got err=%v\n%s", err, exOut.String())
	}

	// Branch 2: deletes app-config.json -> MUST FAIL closed!
	runGit("checkout", "-q", "main")
	runGit("checkout", "-q", "-b", "feat-delete")
	_ = os.Remove(filepath.Join(repo, "app-config.json"))
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "Delete app-config.json")
	var delOut bytes.Buffer
	if err := Review([]string{"--dir", repo, "--base", "main", "--markdown", "--fail-on-locked"}, &delOut); err == nil {
		t.Fatalf("expected deleted locked config file to fail --fail-on-locked, output:\n%s", delOut.String())
	} else if !strings.Contains(delOut.String(), "<file deleted>") {
		t.Fatalf("expected <file deleted> in violation output, got:\n%s", delOut.String())
	}

	// Branch 3: adds // comment making app-config.json unparseable -> MUST FAIL closed!
	runGit("checkout", "-q", "main")
	runGit("checkout", "-q", "-b", "feat-unparseable")
	writeLocked(t, filepath.Join(repo, "app-config.json"), "{\n  // broke json\n  \"DB_MAX_CONNS\": 200,\n}\n")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "Make config unparseable")
	var badOut bytes.Buffer
	if err := Review([]string{"--dir", repo, "--base", "main", "--markdown", "--fail-on-locked"}, &badOut); err == nil {
		t.Fatalf("expected unparseable locked config file to fail --fail-on-locked, output:\n%s", badOut.String())
	} else if !strings.Contains(badOut.String(), "<unparseable>") {
		t.Fatalf("expected <unparseable> in violation output, got:\n%s", badOut.String())
	}
}

// Wave-7 Fix 4: `cub agent scan` skips package/plugin/CI/fixture metadata files
// and includes author + commit subject + non-presumptive lock confirmation.
func TestWave7ScanSkipsBuildMetadataAndIncludesAuthorSubject(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=eng-1", "GIT_AUTHOR_EMAIL=eng1@example.com", "GIT_COMMITTER_NAME=eng-1", "GIT_COMMITTER_EMAIL=eng1@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-q", "-b", "main")
	writeLocked(t, filepath.Join(repo, "package.json"), `{"version":"1.0.0"}`+"\n")
	writeLocked(t, filepath.Join(repo, "plugin.json"), `{"version":"1.0.0"}`+"\n")
	_ = os.MkdirAll(filepath.Join(repo, ".github", "workflows"), 0o755)
	writeLocked(t, filepath.Join(repo, ".github", "workflows", "ci.yml"), "name: CI\n")
	writeLocked(t, filepath.Join(repo, "app-config.json"), `{"POOL_SIZE": 50}`+"\n")
	runGit("add", ".")
	runGit("commit", "-q", "-m", "initial")

	writeLocked(t, filepath.Join(repo, "package.json"), `{"version":"1.0.1"}`+"\n")
	writeLocked(t, filepath.Join(repo, "plugin.json"), `{"version":"1.0.1"}`+"\n")
	writeLocked(t, filepath.Join(repo, "app-config.json"), `{"POOL_SIZE": 10}`+"\n")
	runGit("add", ".")
	runGit("commit", "-q", "-m", "Lower pool size")

	writeLocked(t, filepath.Join(repo, "package.json"), `{"version":"1.0.0"}`+"\n")
	writeLocked(t, filepath.Join(repo, "plugin.json"), `{"version":"1.0.0"}`+"\n")
	writeLocked(t, filepath.Join(repo, "app-config.json"), `{"POOL_SIZE": 50}`+"\n")
	runGit("add", ".")
	runGit("commit", "-q", "-m", "Restore pool size")

	var jsonOut bytes.Buffer
	if err := Scan([]string{"--dir", repo, "--json"}, &jsonOut); err != nil {
		t.Fatalf("Scan --json failed: %v", err)
	}
	var rep ScanReport
	if err := json.Unmarshal(jsonOut.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal ScanReport: %v", err)
	}
	if len(rep.FlipFlops) != 1 || rep.FlipFlops[0].FirstAuthor != "eng-1" || rep.FlipFlops[0].FirstSubject != "Lower pool size" || rep.FlipFlops[0].RevertSubject != "Restore pool size" {
		t.Fatalf("unexpected ScanReport flip-flops: %+v", rep.FlipFlops)
	}

	var out bytes.Buffer
	t.Setenv("NO_COLOR", "1")
	if err := Scan([]string{"--dir", repo}, &out); err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	s := out.String()
	if strings.Contains(s, "package.json") || strings.Contains(s, "plugin.json") || strings.Contains(s, "ci.yml") {
		t.Fatalf("Scan should skip build/plugin/CI metadata files, got:\n%s", s)
	}
	for _, want := range []string{"POOL_SIZE: 50 → 10 → 50", "by eng-1", "Restore pool size", "confirm POOL_SIZE (10 vs 50)"} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected Scan output to contain %q, got:\n%s", want, s)
		}
	}
}
