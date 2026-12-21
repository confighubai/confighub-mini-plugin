package promote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSavedProductionUsesCompletedLocalDays(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, loc) // Friday after the fall clock change.
	for _, tc := range []struct{ selector, flag, value string }{
		{"Friday", "--where", "CreatedAt < '2026-10-31T04:00:00Z'"},
		{"sunday", "--where", "CreatedAt < '2026-11-02T05:00:00Z'"},
		{"2026-11-01", "--where", "CreatedAt < '2026-11-02T05:00:00Z'"},
		{"2026-11-01T01:30:00.17-04:00", "--where", "CreatedAt <= '2026-11-01T05:30:00.17Z'"},
		{"2", "--where", "RevisionNum = 2"},
		{"Tag:first-release", "--tag", "first-release"},
	} {
		got, err := savedRevisionFilter(tc.selector, now)
		if err != nil || !slices.Equal(got, []string{tc.flag, tc.value}) {
			t.Errorf("%q: got %v (%v), want %s %s", tc.selector, got, err, tc.flag, tc.value)
		}
	}
	for _, selector := range []string{"2026-11-06", "2026-11-07", "2026-11-06T18:00:00Z", "0", "-1", "2026-11-31", "Tag:", "fridya", ""} {
		if _, err := savedRevisionFilter(selector, now); err == nil {
			t.Errorf("accepted %q", selector)
		}
	}
}

func TestSavedProductionPreviewRejectsAmbiguousActions(t *testing.T) {
	for _, args := range [][]string{
		{"--try="}, {"--from-live="}, {"--from-live", "2", "--status"}, {"--from-live", "2", "--stop"},
		{"--from-live", "2", "--set", "BANNER=blue", "--change-desc", "try blue"},
	} {
		if err := Preview("", args); err == nil || strings.Contains(err.Error(), "root of the attached app") {
			t.Errorf("preview %v did not reject its arguments: %v", args, err)
		}
	}
	for _, args := range [][]string{
		{"shop", "test", "--at="}, {"shop", "test", "--at", "Friday"},
		{"shop", "test", "--from", "live", "--at", "Friday", "--drop"},
	} {
		if err := Try("", args); err == nil || !strings.Contains(err.Error(), "production revision") && !strings.Contains(err.Error(), "use --at only") {
			t.Errorf("try %v did not reject its arguments: %v", args, err)
		}
	}
}

// Exercise the real server query and the pinned upstream link. The initial
// production import creates the two different retry limits before the test reads it.
func TestSavedProductionVariantPinsTheRequestedRevision(t *testing.T) {
	h := newBareStarterHub(t, "saved-preview")
	t.Setenv("CUB_MINI_STARTERS", filepath.Join(os.Getenv("STARTER_LIVE_PACKAGE"), "starters"))
	app := filepath.Join(h.dir, "batch")
	if err := os.Mkdir(app, 0700); err != nil {
		t.Fatal(err)
	}
	for file, body := range map[string]string{"app.env": "DAYTONA_BATCH_LIMIT=90\n", ".env.production": "DAYTONA_RETRY_LIMIT=4\n"} {
		if err := os.WriteFile(filepath.Join(app, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h.run("mini", "adopt", app, "--name", "batch")
	before := h.run("revision", "list", "app", "--space", "batch-live", "-o", "json")
	var revisions []struct {
		Revision struct {
			RevisionNum int
			CreatedAt   string
		}
	}
	if err := json.Unmarshal([]byte(before), &revisions); err != nil {
		t.Fatal(err)
	}
	cutoff := ""
	for _, row := range revisions {
		if row.Revision.RevisionNum == 2 {
			cutoff = row.Revision.CreatedAt
		}
	}
	current := h.run("unit", "data", "app", "--space", "batch-live")
	saved := h.run("revision", "data", "app", "2", "--space", "batch-live")
	if cutoff == "" || !strings.Contains(current, "DAYTONA_RETRY_LIMIT=4") || !strings.Contains(saved, "DAYTONA_RETRY_LIMIT=2") || !strings.Contains(saved, "REPLICAS=2") {
		t.Fatal("the two starters did not produce distinct historical and current fixtures")
	}
	if err := Try(h.cub, []string{"batch", "old", "--from", "live", "--at", cutoff}); err != nil {
		t.Fatal(err)
	}
	if got := h.run("unit", "data", "app", "--space", "batch-try-old"); got != saved {
		t.Errorf("pinned variant differs from the selected revision: %s", got)
	}
	if got := strings.TrimSpace(h.run("unit", "get", "app", "--space", "batch-try-old", "-o", "jq=.Unit.UpstreamRevisionNum")); got != "2" {
		t.Errorf("upstream revision = %s", got)
	}
	if err := Try(h.cub, []string{"batch", "missing", "--from", "live", "--at", "1"}); err == nil || !strings.Contains(err.Error(), "no saved settings") {
		t.Fatalf("opened the empty initial revision: %v", err)
	}
	after := h.run("revision", "list", "app", "--space", "batch-live", "-o", "json")
	if before != after || current != h.run("unit", "data", "app", "--space", "batch-live") {
		t.Fatal("production changed")
	}
}
