package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// shareHeldAfter is how long a non-secret setting must hold unchanged before
// the plugin offers to share the app's setup via cub mini copy --to-oci (M24).
const shareHeldAfter = 21 * 24 * time.Hour

// ShareHeldSetupOffer implements M24: once per project, when a non-secret
// setting has held unchanged for at least three weeks, it returns a single
// end-of-turn line offering `cub mini copy --to-oci REF`.
// Returns "" when CUB_MINI_TIPS=0, no setting has held long enough, or the
// offer was already shown for this project.
func ShareHeldSetupOffer(project string, now time.Time) string {
	if strings.TrimSpace(os.Getenv("CUB_MINI_TIPS")) == "0" {
		return ""
	}
	if project == "" {
		return ""
	}
	marker := filepath.Join(Dir(), key(project), "share-offer-shown")
	if _, err := os.Stat(marker); err == nil {
		return ""
	}

	list := records(project, false)
	if len(list) == 0 {
		return ""
	}
	var ids []string
	var sets [][]Entry
	for _, s := range list {
		ids = append(ids, s.id)
		sets = append(sets, s.entries)
	}

	keyName, val, weeks, ok := findLongestHeldSetting(ids, sets, now)
	if !ok {
		return ""
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err == nil {
		_ = os.WriteFile(marker, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o600)
	}
	return fmt.Sprintf(
		"ConfigHub plugin: %s has held at %s for %d weeks. cub mini copy --to-oci REF shares this app's setup, with its reasons and your names left out, so the next person starts from it. CUB_MINI_TIPS=0 turns this line off.",
		keyName, val, weeks,
	)
}

func findLongestHeldSetting(ids []string, sets [][]Entry, now time.Time) (keyName, val string, weeks int, ok bool) {
	order, byValue := latestFirst(ids, sets)
	var bestAge time.Duration
	for _, k := range order {
		hs := byValue[k]
		if len(hs) == 0 {
			continue
		}
		last := hs[len(hs)-1]
		if last.hidden || strings.TrimSpace(last.new) == "" {
			continue
		}
		// Skip values that were reverted back to their original value.
		if len(hs) > 1 && last.new == hs[0].old {
			continue
		}
		age := now.Sub(last.at)
		if age < shareHeldAfter {
			continue
		}
		if !ok || age > bestAge {
			_, path, _ := strings.Cut(k, "\x00")
			bestAge = age
			keyName = path
			val = last.new
			weeks = int(age / (7 * 24 * time.Hour))
			ok = true
		}
	}
	return keyName, val, weeks, ok
}
