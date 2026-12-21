package journal

import (
	"os"
	"path/filepath"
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
	return `ConfigHub: local hooks active (offline, ~19 ms) — edit any config file with a reason to record it, or run "cub agent test" / "/confighub:help".`
}

func markFirstChatShown(marker string) error {
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte("1\n"), 0o600)
}
