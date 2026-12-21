package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	weeklyReceiptEvery  = 7 * 24 * time.Hour
	weeklyReceiptMinAge = 24 * time.Hour
)

var (
	envSharePromptRe = regexp.MustCompile(`(?i)\b(share|send|paste|give|onboard)\b.{0,40}\b(\.env|env\s*vars?|staging|preview|teammate|coworker|slack)\b|\b(staging|preview)\s+env\b`)
)

// ContextualRetentionNudge returns at most one non-spammy, once-per-project
// end-of-turn tip for high-frequency daily creation and 1->N multiplayer sharing:
//  1. When the prompt mentions sharing .env / staging / previews with teammates,
//     suggests `cub env preview` and `cub env share --mode test --proxy`.
//  2. Once a Git repo has >= 2 recorded config edits and no ConfigHub PR review
//     workflow yet, suggests `confighub repo attach --write-pr-review`.
//
// Respects CUB_MINI_TIPS=0 and never fires more than once per project per nudge.
func ContextualRetentionNudge(project, prompt string, now time.Time) string {
	if !tipsOn() || project == "" {
		return ""
	}
	// Nudge 1: Prompt mentions sharing .env / staging / preview with a teammate.
	if envSharePromptRe.MatchString(prompt) {
		marker := filepath.Join(Dir(), key(project), "env-share-nudge-shown")
		if _, err := os.Stat(marker); os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(marker), 0o700); err == nil {
				_ = os.WriteFile(marker, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o600)
			}
			return "ConfigHub plugin: need a teammate or agent to run this app safely? Try 'cub env preview' locally or 'cub env share --mode test --proxy' (zero secrets on disk or Slack). CUB_MINI_TIPS=0 turns tips off."
		}
	}

	// Nudge 2: Git repo with >= 2 recorded config edits and no quiet PR review workflow yet.
	if hasGitRepo(project) && !hasPRReviewWorkflow(project) {
		marker := filepath.Join(Dir(), key(project), "pr-review-nudge-shown")
		if _, err := os.Stat(marker); os.IsNotExist(err) {
			edits, _ := countRecentActivity(project, now, 30*24*time.Hour)
			if edits >= 2 {
				if err := os.MkdirAll(filepath.Dir(marker), 0o700); err == nil {
					_ = os.WriteFile(marker, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o600)
				}
				return "ConfigHub plugin: want quiet rendered config diffs on GitHub PRs? Run 'confighub repo attach --write-pr-review' (silent on code-only PRs). CUB_MINI_TIPS=0 turns tips off."
			}
		}
	}
	return ""
}

// WeeklyValueReceipt returns a single quiet 7-day summary line at SessionStart
// reminding the developer what ConfigHub quietly protected for them this week.
// It stays completely silent on Day 1 (requires oldest local entry >= 24h old),
// stays silent when there is no meaningful activity (< 3 edits and 0 holds),
// fires at most once every 7 days per project, and respects CUB_MINI_TIPS=0.
func WeeklyValueReceipt(project string, now time.Time) string {
	if !tipsOn() || project == "" {
		return ""
	}
	marker := filepath.Join(Dir(), key(project), "weekly-receipt-shown")
	if b, err := os.ReadFile(marker); err == nil {
		if last, perr := time.Parse(time.RFC3339, strings.TrimSpace(string(b))); perr == nil {
			if now.Sub(last) < weeklyReceiptEvery {
				return ""
			}
		}
	}

	edits, holds, oldest := summarizeWindow(project, now, weeklyReceiptEvery)
	if oldest.IsZero() || now.Sub(oldest) < weeklyReceiptMinAge {
		return ""
	}
	if edits < 3 && holds == 0 {
		return ""
	}

	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err == nil {
		_ = os.WriteFile(marker, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o600)
	}

	var parts []string
	if edits > 0 {
		parts = append(parts, fmt.Sprintf("%d config edit%s remembered", edits, pluralS(edits)))
	}
	if holds > 0 {
		parts = append(parts, fmt.Sprintf("%d risky write%s held", holds, pluralS(holds)))
	}
	return fmt.Sprintf(
		"ConfigHub (last 7d): %s — run 'cub agent changes' to inspect or 'cub env share --mode test --proxy' to share staging without Slack .env. (CUB_MINI_TIPS=0 for none.)",
		strings.Join(parts, ", "),
	)
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func hasGitRepo(project string) bool {
	_, err := os.Stat(filepath.Join(project, ".git"))
	return err == nil
}

func hasPRReviewWorkflow(project string) bool {
	for _, rel := range []string{
		filepath.Join(".github", "workflows", "confighub-review.yml"),
		filepath.Join(".github", "workflows", "confighub-review.yaml"),
		filepath.Join(".github", "workflows", "confighub-config-review.yml"),
	} {
		if _, err := os.Stat(filepath.Join(project, rel)); err == nil {
			return true
		}
	}
	return false
}

func countRecentActivity(project string, now time.Time, window time.Duration) (edits, holds int) {
	edits, holds, _ = summarizeWindow(project, now, window)
	return edits, holds
}

func summarizeWindow(project string, now time.Time, window time.Duration) (edits, holds int, oldest time.Time) {
	cutoff := now.Add(-window)
	for _, r := range records(project, false) {
		for _, e := range r.entries {
			if !e.At.IsZero() && (oldest.IsZero() || e.At.Before(oldest)) {
				oldest = e.At
			}
			if e.At.Before(cutoff) {
				continue
			}
			switch e.What {
			case "change":
				if len(e.Values) > 0 {
					edits += len(e.Values)
				} else {
					edits++
				}
			case "command":
				if e.Command != nil && e.Command.Changes {
					if len(e.Command.Values) > 0 {
						edits += len(e.Command.Values)
					} else {
						edits++
					}
				}
			case "history":
				if strings.HasPrefix(e.File, "held:") || strings.HasPrefix(e.File, "undid:") {
					holds++
				}
			case "decision":
				if strings.Contains(strings.ToLower(e.Text), "held") || strings.Contains(strings.ToLower(e.Text), "blocked") {
					holds++
				}
			}
		}
	}
	return edits, holds, oldest
}
