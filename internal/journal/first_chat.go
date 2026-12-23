package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	return `● ConfigHub ON — ConfigHub: local hooks active (offline, ~19 ms) — edit any config file with a reason to record it, or run "cub agent test" / "/confighub:help".`
}

// sessionActiveBadge returns a compact 1-line human-only SessionStart signal
// ("● ConfigHub ON · ..." or "⛔ ConfigHub HALTED ...") whenever ConfigHub is
// actively guarding this session via a halt file, named Space, active locks, or
// explicit CUB_MINI_BADGE=1. Stays quiet when CUB_MINI_QUIET=1 or CUB_MINI_TIPS=0.
func sessionActiveBadge(project string) string {
	if os.Getenv("CUB_MINI_QUIET") == "1" || os.Getenv("CUB_MINI_TIPS") == "0" {
		return ""
	}
	if haltFileExists() {
		return "⛔ ConfigHub HALTED (~/.confighub/halt active — remove it or run 'cub agent halt --clear' to resume)"
	}
	space := ActiveSpace()
	locks := ListLocks(project)
	forced := os.Getenv("CUB_MINI_BADGE") == "1"
	if space == "" && len(locks) == 0 && !forced {
		return ""
	}
	var parts []string
	if space != "" {
		parts = append(parts, fmt.Sprintf("space %q", space))
	}
	if len(locks) > 0 {
		parts = append(parts, fmt.Sprintf("%d lock(s) armed", len(locks)))
	}
	if len(parts) == 0 {
		parts = append(parts, "local hooks active")
	}
	return "● ConfigHub ON · " + strings.Join(parts, " · ")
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
