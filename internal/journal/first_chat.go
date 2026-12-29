package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const firstChatMarkerFile = ".first-chat-shown"

// firstChatConfirmation returns a single quiet confirmation line once per
// installation on the very first fresh SessionStart when no prior config
// history exists, so a new user knows immediately that hooks are active.
// It stays silent when tips are disabled, when explicit transcript backfill
// mode is active, or on every subsequent session.
func firstChatConfirmation(project string) string {
	if os.Getenv("CUB_MINI_TIPS") == "0" {
		return ""
	}
	if readingEarlierSessionsAtStart() {
		return ""
	}
	base := Dir()
	marker := filepath.Join(base, firstChatMarkerFile)
	if _, err := os.Stat(marker); err == nil {
		return ""
	}
	// If the project already has recorded edits, mark seen silently.
	if len(RecordHistory(project)) > 0 {
		_ = markFirstChatShown(marker)
		return ""
	}
	if err := markFirstChatShown(marker); err != nil {
		return ""
	}
	spaceName, scopeLabel := SpaceScopeSummary(project)
	if cloudHubLockSyncMissing(project) {
		return fmt.Sprintf(`⚠ ConfigHub local hooks ON · Space: %s (Cloud Hub locks NOT synced — check CUB_TOKEN/network and run 'cub agent pull-locks')`, spaceName)
	}
	return fmt.Sprintf(`● ConfigHub ON · Space: %s (%s) — ConfigHub: local hooks active (offline, ~7 ms) — edit any config file with a reason to record it, or run "cub agent test" / "/cub:help".`, spaceName, scopeLabel)
}

// sessionActiveBadge returns a compact 1-line human-only SessionStart signal
// ("● ConfigHub ON · ..." or "⛔ ConfigHub HALTED ...") whenever ConfigHub is
// actively guarding this session via a halt file, named Space, active locks, or
// explicit CUB_MINI_BADGE=1. Stays quiet when CUB_MINI_QUIET=1 or CUB_MINI_TIPS=0.
func sessionActiveBadge(project string) string {
	if os.Getenv("CUB_MINI_QUIET") == "1" || os.Getenv("CUB_MINI_TIPS") == "0" {
		return ""
	}
	spaceName, scopeLabel := SpaceScopeSummary(project)
	if haltFileExists() {
		return fmt.Sprintf("⛔ ConfigHub HALTED · Space: %s (~/.confighub/halt active — run 'cub agent resume')", spaceName)
	}
	if cloudHubLockSyncMissing(project) {
		return fmt.Sprintf("⚠ ConfigHub local hooks ON · Space: %s (Cloud Hub locks NOT synced — run 'cub agent pull-locks')", spaceName)
	}
	explicitSpace := ActiveSpace()
	locks := ListLocks(project)
	forced := os.Getenv("CUB_MINI_BADGE") == "1"
	if explicitSpace == "" && len(locks) == 0 && !forced {
		return ""
	}
	parts := []string{fmt.Sprintf("Space: %s (%s)", spaceName, scopeLabel)}
	if len(locks) > 0 {
		parts = append(parts, fmt.Sprintf("%d lock(s) armed", len(locks)))
	}
	return "● ConfigHub ON · " + strings.Join(parts, " · ")
}

// cloudHubLocksSynced reports whether a Space has a synced hub-locks.json cache
// pulled from Cloud Hub (`cub agent pull-locks`).
func cloudHubLocksSynced(project string) bool {
	_, ok := cloudHubLocksSyncTime(project)
	return ok
}

// cloudHubLocksSyncTime returns the modification timestamp of the synced
// hub-locks.json cache when present for the active Space.
func cloudHubLocksSyncTime(project string) (time.Time, bool) {
	if ActiveSpace() == "" {
		return time.Time{}, false
	}
	for _, d := range projectJournalDirs(project) {
		if info, err := os.Stat(filepath.Join(d, "hub-locks.json")); err == nil {
			return info.ModTime(), true
		}
	}
	return time.Time{}, false
}

// cloudHubLockSyncMissing returns true when a container/session is configured
// to pull locks from a Cloud Hub Space (CUB_TOKEN + CONFIGHUB_SPACE set) but no
// synced hub-locks.json cache exists yet.
func cloudHubLockSyncMissing(project string) bool {
	if strings.TrimSpace(os.Getenv("CUB_TOKEN")) == "" || ActiveSpace() == "" {
		return false
	}
	return !cloudHubLocksSynced(project)
}

func haltFileExists() bool {
	p := strings.TrimSpace(os.Getenv("CUB_MINI_HALT_FILE"))
	if p == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return false
		}
		p = filepath.Join(home, ".confighub", "halt")
	}
	_, err := os.Stat(p)
	return err == nil
}

func markFirstChatShown(marker string) error {
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte("1\n"), 0o600)
}
