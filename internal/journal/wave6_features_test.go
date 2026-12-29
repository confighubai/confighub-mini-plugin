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

// Wave-6 Feature 1: Blocking PR lock check (`review --fail-on-locked`) enforces
// the exact same locked keys declared in confighub.starter.yaml (read from base
// so a PR cannot silently delete its own lock).
func TestWave6ReviewFailOnLockedEnforcesCommittedStarterLocks(t *testing.T) {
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

	writeLocked(t, filepath.Join(repo, "app-config.json"), "{\n  \"DB_MAX_CONNS\": 50,\n  \"CACHE_TTL\": 60\n}\n")
	writeLocked(t, filepath.Join(repo, "confighub.starter.yaml"), `starter: checkout
version: 1
about: "Team guardrails"
looks_for:
  any_file: [app-config.json]
owns: [DB_MAX_CONNS]
defaults:
  - key: DB_MAX_CONNS
    value: "50"
    reason: "RDS db.t3.medium connection ceiling"
`)
	runGit("init", "-q", "-b", "main")
	runGit("add", "app-config.json", "confighub.starter.yaml")
	runGit("commit", "-q", "-m", "init with starter lock")

	// Branch 1: edits unlocked CACHE_TTL -> --fail-on-locked MUST PASS!
	runGit("checkout", "-q", "-b", "feat-cache")
	writeLocked(t, filepath.Join(repo, "app-config.json"), "{\n  \"DB_MAX_CONNS\": 50,\n  \"CACHE_TTL\": 120\n}\n")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "Raise CACHE_TTL to 120")

	var okOut bytes.Buffer
	if err := Review([]string{"--dir", repo, "--base", "main", "--markdown", "--fail-on-locked"}, &okOut); err != nil {
		t.Fatalf("expected unlocked PR edit to pass --fail-on-locked, got err=%v\n%s", err, okOut.String())
	}
	if strings.Contains(okOut.String(), "Locked configuration changed") {
		t.Fatalf("unexpected locked violation banner on unlocked edit:\n%s", okOut.String())
	}

	// Branch 2: modifies locked DB_MAX_CONNS AND even deletes confighub.starter.yaml
	// in the same PR -> MUST STILL FAIL because base commit carries the lock!
	runGit("checkout", "-q", "main")
	runGit("checkout", "-q", "-b", "feat-bypass")
	writeLocked(t, filepath.Join(repo, "app-config.json"), "{\n  \"DB_MAX_CONNS\": 200,\n  \"CACHE_TTL\": 60\n}\n")
	_ = os.Remove(filepath.Join(repo, "confighub.starter.yaml"))
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "Try raising DB_MAX_CONNS and removing starter")

	var failOut bytes.Buffer
	err := Review([]string{"--dir", repo, "--base", "main", "--markdown", "--fail-on-locked"}, &failOut)
	if err == nil {
		t.Fatalf("expected --fail-on-locked to fail when locked DB_MAX_CONNS changes, output:\n%s", failOut.String())
	}
	if !strings.Contains(failOut.String(), "Locked configuration changed") || !strings.Contains(failOut.String(), "RDS db.t3.medium connection ceiling") {
		t.Fatalf("expected PR markdown comment to list locked violation and reason, got:\n%s", failOut.String())
	}
}

// Wave-6 Feature 2: `cub agent scan` detects A->B->A config flip-flops and
// churn hotspots strictly read-only from Git history while skipping secrets.
func TestWave6ScanFindsGitFlipFlopsAndSkipsSecrets(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-q", "-b", "main")
	cfg := filepath.Join(repo, "app-config.json")
	writeLocked(t, cfg, `{"REPLICAS": 4, "API_SECRET": "sk_live_secret1"}`+"\n")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "c1")

	writeLocked(t, cfg, `{"REPLICAS": 2, "API_SECRET": "sk_live_secret2"}`+"\n")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "c2")

	writeLocked(t, cfg, `{"REPLICAS": 4, "API_SECRET": "sk_live_secret1"}`+"\n")
	runGit("add", "app-config.json")
	runGit("commit", "-q", "-m", "c3")

	var jsonOut bytes.Buffer
	if err := Scan([]string{"--dir", repo, "--json"}, &jsonOut); err != nil {
		t.Fatalf("Scan --json failed: %v", err)
	}
	if strings.Contains(jsonOut.String(), "sk_live_") || strings.Contains(jsonOut.String(), "API_SECRET") {
		t.Fatalf("Scan leaked credential key/value:\n%s", jsonOut.String())
	}
	var rep ScanReport
	if err := json.Unmarshal(jsonOut.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal ScanReport: %v\n%s", err, jsonOut.String())
	}
	if len(rep.FlipFlops) != 1 || rep.FlipFlops[0].Key != "REPLICAS" || rep.FlipFlops[0].From != "4" || rep.FlipFlops[0].To != "2" || rep.FlipFlops[0].BackTo != "4" {
		t.Fatalf("expected 1 REPLICAS 4->2->4 flip-flop, got %+v", rep.FlipFlops)
	}

	var cardOut bytes.Buffer
	t.Setenv("NO_COLOR", "1")
	if err := Scan([]string{"--dir", repo}, &cardOut); err != nil {
		t.Fatalf("Scan card failed: %v", err)
	}
	if !strings.Contains(cardOut.String(), "REPLICAS: 4 → 2 → 4") || !strings.Contains(cardOut.String(), "cub agent lock REPLICAS") {
		t.Fatalf("unexpected Scan card output:\n%s", cardOut.String())
	}
}

// Wave-6 Feature 4: Coder synced StatusCard displays lock author/date AND exact
// UTC last-sync timestamp of hub-locks.json.
func TestWave6StatusCardShowsLockAuthorAndHubSyncTimestamp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_DIR", filepath.Join(home, "j"))
	t.Setenv("CONFIGHUB_SPACE", "shop-staging")
	t.Setenv("CUB_TOKEN", "ch-test-token")
	t.Setenv("NO_COLOR", "1")

	repo := t.TempDir()
	hubDir := filepath.Join(Dir(), key(Project(repo)))
	_ = os.MkdirAll(hubDir, 0o700)
	_ = os.WriteFile(filepath.Join(hubDir, "hub-locks.json"), []byte(`{"DB_MAX_CONNS":{"key":"DB_MAX_CONNS","reason":"RDS ceiling","locked_by":"platform-lead","locked_at":"2026-12-29T10:00:00Z"}}`+"\n"), 0o600)

	var out bytes.Buffer
	if err := StatusCard([]string{"--dir", repo}, &out); err != nil {
		t.Fatalf("StatusCard failed: %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"Cloud Hub locks synced",
		"UTC)",
		"by platform-lead",
		"2026-12-29",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected StatusCard to include %q, got:\n%s", want, text)
		}
	}
}
