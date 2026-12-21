package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSiblingWorktreesShareFileHistoryAndAskBeforeUndo(t *testing.T) {
	t.Setenv("CUB_MINI_CHANGES_DIR", t.TempDir())
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	t.Setenv("CUB_MINI_TIPS", "0")

	base := t.TempDir()
	mainRepo := filepath.Join(base, "app-main")
	wt2 := filepath.Join(base, "app-worker-2")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit(mainRepo, "init", "-b", "main")
	envMain := filepath.Join(mainRepo, ".env")
	if err := os.WriteFile(envMain, []byte("CACHE=false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(mainRepo, "add", ".env")
	runGit(mainRepo, "commit", "-m", "initial")
	runGit(mainRepo, "worktree", "add", "-b", "worker-2", wt2, "HEAD")

	// Verify siblingWorktrees discovers both directions cleanly.
	sibsFromMain := siblingWorktrees(mainRepo)
	sibsFromWT2 := siblingWorktrees(wt2)
	if len(sibsFromMain) != 1 || filepath.Base(sibsFromMain[0]) != "app-worker-2" {
		t.Fatalf("siblingWorktrees(mainRepo) = %v, want [app-worker-2]", sibsFromMain)
	}
	if len(sibsFromWT2) != 1 || filepath.Base(sibsFromWT2[0]) != "app-main" {
		t.Fatalf("siblingWorktrees(wt2) = %v, want [app-main]", sibsFromWT2)
	}

	// Worker 1 edits .env in mainRepo with a reason (uncommitted).
	t1 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	s1 := session0(mainRepo, "worker-1")
	if err := s1.add(Entry{At: t1, What: "prompt", Text: "Turn on CACHE for Saturday flash sale"}); err != nil {
		t.Fatal(err)
	}
	if err := s1.add(Entry{
		At:     t1.Add(time.Second),
		What:   "change",
		File:   ".env",
		Kind:   "env",
		Values: []Value{{Path: "CACHE", Old: "false", New: "true"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Worker 2 in sibling worktree wt2 reads .env -> receives Worker 1's uncommitted edit & reason!
	s2 := session0(wt2, "worker-2")
	envWT2 := filepath.Join(wt2, ".env")
	if err := os.WriteFile(envWT2, []byte("CACHE=true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	readIn, _ := json.Marshal(map[string]string{"file_path": envWT2})
	var out bytes.Buffer
	if err := s2.giveHistory(event{Event: "PostToolUse", Tool: "Read", Input: readIn}, t1.Add(5*time.Second), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Saturday flash sale") || !strings.Contains(out.String(), "CACHE") {
		t.Fatalf("worker-2 in sibling worktree did not receive worker-1's reason; got:\n%s", out.String())
	}

	// Worker 2 attempts to silently revert CACHE back to false -> askBeforeUndo holds it!
	editIn, _ := json.Marshal(map[string]string{"file_path": envWT2, "old_string": "CACHE=true", "new_string": "CACHE=false"})
	var holdOut bytes.Buffer
	held, err := s2.askBeforeUndo(event{Event: "PreToolUse", Tool: "Edit", Input: editIn}, t1.Add(6*time.Second), &holdOut)
	if err != nil {
		t.Fatal(err)
	}
	if !held || !strings.Contains(holdOut.String(), "Saturday flash sale") {
		t.Fatalf("askBeforeUndo did not hold cross-worktree silent undo; held=%v out=%s", held, holdOut.String())
	}
}

func TestGiveHistoryWatermarksPeerUpdatesMidSession(t *testing.T) {
	t.Setenv("CUB_MINI_CHANGES_DIR", t.TempDir())
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	t.Setenv("CUB_MINI_TIPS", "0")

	proj := t.TempDir()
	envFile := filepath.Join(proj, ".env")
	if err := os.WriteFile(envFile, []byte("CACHE=false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)

	// Earlier baseline change so .env is indexed.
	s0 := session0(proj, "worker-0")
	_ = s0.add(Entry{At: t0, What: "prompt", Text: "Initialize defaults"})
	_ = s0.add(Entry{At: t0.Add(time.Second), What: "change", File: ".env", Kind: "env", Values: []Value{{Path: "CACHE", Old: "", New: "false"}}})

	// Worker B reads .env at t0+5s.
	sB := session0(proj, "worker-B")
	readIn, _ := json.Marshal(map[string]string{"file_path": envFile})
	var out1 bytes.Buffer
	if err := sB.giveHistory(event{Event: "PostToolUse", Tool: "Read", Input: readIn}, t0.Add(5*time.Second), &out1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out1.String(), "CACHE") {
		t.Fatalf("first read should inject initial history, got: %s", out1.String())
	}

	// Worker B reads .env again at t0+8s with no peer changes -> stays silent.
	var out2 bytes.Buffer
	if err := sB.giveHistory(event{Event: "PostToolUse", Tool: "Read", Input: readIn}, t0.Add(8*time.Second), &out2); err != nil {
		t.Fatal(err)
	}
	if out2.Len() != 0 {
		t.Fatalf("second read with no new peer changes should stay silent, got: %s", out2.String())
	}

	// Peer Worker A writes a NEW change to .env at t0+15s.
	if err := os.WriteFile(envFile, []byte("CACHE=true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sA := session0(proj, "worker-A")
	_ = sA.add(Entry{At: t0.Add(14 * time.Second), What: "prompt", Text: "Enable cache for peak traffic"})
	_ = sA.add(Entry{At: t0.Add(15 * time.Second), What: "change", File: ".env", Kind: "env", Values: []Value{{Path: "CACHE", Old: "false", New: "true"}}})

	// Worker B reads .env at t0+20s -> watermark advances and injects Worker A's new change!
	var out3 bytes.Buffer
	if err := sB.giveHistory(event{Event: "PostToolUse", Tool: "Read", Input: readIn}, t0.Add(20*time.Second), &out3); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out3.String(), "peak traffic") {
		t.Fatalf("third read after peer edit should inject new peer reason, got: %s", out3.String())
	}

	// Worker B reads .env a 4th time at t0+25s with no further peer edits -> silent again!
	var out4 bytes.Buffer
	if err := sB.giveHistory(event{Event: "PostToolUse", Tool: "Read", Input: readIn}, t0.Add(25*time.Second), &out4); err != nil {
		t.Fatal(err)
	}
	if out4.Len() != 0 {
		t.Fatalf("fourth read after watermark update should stay silent, got: %s", out4.String())
	}
}

func TestFieldLocksSharedAcrossSiblingWorktrees(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_CHANGES_DIR", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")

	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	root := t.TempDir()
	mainRepo := filepath.Join(root, "tacoprime")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(mainRepo, "init", "-b", "main")
	cfgMain := filepath.Join(mainRepo, "deploy-config.yaml")
	baseYAML := "db:\n  max_connections: 50\nedge:\n  cart_cache_ttl: 0\n  static_cache_ttl: 60\n"
	if err := os.WriteFile(cfgMain, []byte(baseYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(mainRepo, "add", "deploy-config.yaml")
	runGit(mainRepo, "commit", "-m", "initial")

	wtCodex := filepath.Join(root, "wt-codex")
	wtAgy := filepath.Join(root, "wt-antigravity")
	runGit(mainRepo, "worktree", "add", "-b", "feat/worker", wtCodex, "HEAD")
	runGit(mainRepo, "worktree", "add", "-b", "feat/storefront", wtAgy, "HEAD")

	// Claude locks db.max_connections and edge.cart_cache_ttl from mainRepo.
	var buf bytes.Buffer
	if err := FieldLocks([]string{"db.max_connections", "--dir", mainRepo, "--reason", "shared Postgres ceiling across all pods"}, &buf); err != nil {
		t.Fatal(err)
	}
	if err := FieldLocks([]string{"edge.cart_cache_ttl", "--dir", mainRepo, "--reason", "never cache authenticated cart responses"}, &buf); err != nil {
		t.Fatal(err)
	}

	// Sibling worktrees both see the locks via ListLocks.
	for _, wt := range []string{wtCodex, wtAgy} {
		locks := ListLocks(wt)
		if len(locks) != 2 {
			t.Fatalf("ListLocks(%s) = %d locks, want 2: %+v", wt, len(locks), locks)
		}
	}

	// Codex worktree trying to overwrite db.max_connections is denied pre-write with Claude's reason.
	cfgCodex := filepath.Join(wtCodex, "deploy-config.yaml")
	sCodex := session0(wtCodex, "codex-worker")
	badEdit, _ := json.Marshal(map[string]any{
		"file_path":  cfgCodex,
		"old_string": "max_connections: 50",
		"new_string": "max_connections: 80",
	})
	var denyOut bytes.Buffer
	blocked, err := sCodex.checkLockedFields(event{Event: "PreToolUse", Tool: "Edit", Input: badEdit}, &denyOut)
	if err != nil {
		t.Fatal(err)
	}
	if !blocked || !strings.Contains(denyOut.String(), "shared Postgres ceiling across all pods") {
		t.Fatalf("expected sibling worktree edit to db.max_connections to be blocked with reason; blocked=%v out=%s", blocked, denyOut.String())
	}

	// Unlocking from sibling worktree clears it everywhere (no resurrection).
	buf.Reset()
	if err := FieldLocks([]string{"--dir", wtCodex, "--unlock", "db.max_connections"}, &buf); err != nil {
		t.Fatal(err)
	}
	if got := ListLocks(mainRepo); len(got) != 1 || got[0].Key != "edge.cart_cache_ttl" {
		t.Fatalf("expected unlock from sibling worktree to remove db.max_connections everywhere, got %+v", got)
	}
}
