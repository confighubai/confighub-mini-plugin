package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContextualRetentionNudgeEnvShareOnceAndOptOut(t *testing.T) {
	t.Setenv("CUB_MINI_DIR", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "1")
	proj := t.TempDir()
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	// Unrelated prompt should not fire.
	if got := ContextualRetentionNudge(proj, "refactor login button CSS", now); got != "" {
		t.Fatalf("expected empty nudge on code prompt, got %q", got)
	}

	// Sharing .env / staging prompt fires once.
	got := ContextualRetentionNudge(proj, "How do I share .env with a teammate on staging?", now)
	if !strings.Contains(got, "cub env share --mode test --proxy") || !strings.Contains(got, "cub env preview") {
		t.Fatalf("unexpected env-share nudge: %q", got)
	}
	if again := ContextualRetentionNudge(proj, "send .env to Slack", now.Add(time.Hour)); again != "" {
		t.Fatalf("expected once-per-project suppression, got %q", again)
	}

	// Opt-out via CUB_MINI_TIPS=0 suppresses completely.
	t.Setenv("CUB_MINI_TIPS", "0")
	proj2 := t.TempDir()
	if off := ContextualRetentionNudge(proj2, "share .env with teammate", now); off != "" {
		t.Fatalf("expected CUB_MINI_TIPS=0 opt-out, got %q", off)
	}
}

func TestContextualRetentionNudgePRReviewOnceForGitRepos(t *testing.T) {
	t.Setenv("CUB_MINI_DIR", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "1")
	proj := t.TempDir()
	if err := os.Mkdir(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	s := session{dir: filepath.Join(Dir(), key(proj), "sess-1"), project: proj}
	_ = s.add(Entry{At: now.Add(-2 * time.Hour), What: "change", File: ".env", Values: []Value{{Path: "CACHE_SECONDS", Old: "0", New: "30"}}})
	// Only 1 edit -> should not fire yet.
	if got := ContextualRetentionNudge(proj, "update cache", now); got != "" {
		t.Fatalf("expected no PR review nudge after 1 edit, got %q", got)
	}

	_ = s.add(Entry{At: now.Add(-1 * time.Hour), What: "change", File: ".env", Values: []Value{{Path: "RATE_LIMIT", Old: "100", New: "600"}}})
	got := ContextualRetentionNudge(proj, "update rate limit", now)
	if !strings.Contains(got, "confighub repo attach --write-pr-review") {
		t.Fatalf("expected PR review nudge after 2 edits, got %q", got)
	}
	if again := ContextualRetentionNudge(proj, "another edit", now.Add(time.Minute)); again != "" {
		t.Fatalf("expected once-per-project PR review nudge, got %q", again)
	}

	// If workflow already exists, should never fire.
	proj2 := t.TempDir()
	_ = os.MkdirAll(filepath.Join(proj2, ".git"), 0o755)
	_ = os.MkdirAll(filepath.Join(proj2, ".github", "workflows"), 0o755)
	_ = os.WriteFile(filepath.Join(proj2, ".github", "workflows", "confighub-review.yml"), []byte("name: review\n"), 0o644)
	s2 := session{dir: filepath.Join(Dir(), key(proj2), "sess-2"), project: proj2}
	_ = s2.add(Entry{At: now.Add(-2 * time.Hour), What: "change", File: ".env", Values: []Value{{Path: "A", New: "1"}, {Path: "B", New: "2"}}})
	if got := ContextualRetentionNudge(proj2, "edit env", now); got != "" {
		t.Fatalf("expected no nudge when workflow exists, got %q", got)
	}
}

func TestWeeklyValueReceiptSilentDay1ThenFiresOncePer7Days(t *testing.T) {
	t.Setenv("CUB_MINI_DIR", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "1")
	proj := t.TempDir()
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	s := session{dir: filepath.Join(Dir(), key(proj), "sess-w"), project: proj}
	// Day-1 activity (< 24h old): must stay silent.
	_ = s.add(Entry{At: now.Add(-2 * time.Hour), What: "change", File: ".env", Values: []Value{{Path: "A", New: "1"}, {Path: "B", New: "2"}, {Path: "C", New: "3"}}})
	if got := WeeklyValueReceipt(proj, now); got != "" {
		t.Fatalf("expected silence on Day 1, got %q", got)
	}

	// Add an entry >= 24h old plus a held risky write -> should fire cleanly.
	_ = s.add(Entry{At: now.Add(-48 * time.Hour), What: "history", File: "held:STRIPE_KEY on Vercel's production environment"})
	got := WeeklyValueReceipt(proj, now)
	if !strings.Contains(got, "3 config edits remembered") || !strings.Contains(got, "1 risky write held") {
		t.Fatalf("unexpected weekly receipt: %q", got)
	}

	// Within 7 days -> silent.
	if again := WeeklyValueReceipt(proj, now.Add(3*24*time.Hour)); again != "" {
		t.Fatalf("expected 7-day suppression, got %q", again)
	}

	// After 7 days with fresh activity -> fires again.
	later := now.Add(8 * 24 * time.Hour)
	_ = s.add(Entry{At: later.Add(-time.Hour), What: "history", File: "held:RATE_LIMIT"})
	got2 := WeeklyValueReceipt(proj, later)
	if !strings.Contains(got2, "1 risky write held") {
		t.Fatalf("expected weekly receipt after 7 days, got %q", got2)
	}
}
