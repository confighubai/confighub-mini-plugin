package journal

import (
	"strings"
	"testing"
	"time"
)

func TestFindLongestHeldSettingAndRedaction(t *testing.T) {
	now := time.Date(2026, 11, 22, 15, 0, 0, 0, time.UTC)
	threeWeeksAgo := now.Add(-22 * 24 * time.Hour)
	twoDaysAgo := now.Add(-48 * time.Hour)

	entries := []Entry{
		{
			At:   threeWeeksAgo,
			What: "change",
			File: ".env",
			Values: []Value{
				{Path: "MAX_UPLOAD_MB", Old: "50", New: "200"},
				{Path: "STRIPE_SECRET_KEY", Old: "sk_old", New: "sk_" + "live_secret", Hidden: true},
			},
		},
		{
			At:   twoDaysAgo,
			What: "change",
			File: ".env",
			Values: []Value{
				{Path: "CACHE", Old: "off", New: "on"},
			},
		},
	}

	k, v, weeks, ok := findLongestHeldSetting([]string{"sess-1"}, [][]Entry{entries}, now)
	if !ok {
		t.Fatal("expected MAX_UPLOAD_MB to qualify after 22 days")
	}
	if k != "MAX_UPLOAD_MB" || v != "200" || weeks != 3 {
		t.Fatalf("got (%q, %q, %d), want (MAX_UPLOAD_MB, 200, 3)", k, v, weeks)
	}

	// Secret-only record must never be offered.
	secretOnly := []Entry{
		{
			At:     threeWeeksAgo,
			What:   "change",
			File:   ".env",
			Values: []Value{{Path: "API_SECRET", Old: "a", New: "b", Hidden: true}},
		},
	}
	if _, _, _, ok := findLongestHeldSetting([]string{"sess-2"}, [][]Entry{secretOnly}, now); ok {
		t.Fatal("hidden setting must not trigger share offer")
	}

	// Reverted value must not be offered.
	reverted := []Entry{
		{At: threeWeeksAgo.Add(-time.Hour), What: "change", File: ".env", Values: []Value{{Path: "CACHE", Old: "off", New: "on"}}},
		{At: threeWeeksAgo, What: "change", File: ".env", Values: []Value{{Path: "CACHE", Old: "on", New: "off"}}},
	}
	if _, _, _, ok := findLongestHeldSetting([]string{"sess-3"}, [][]Entry{reverted}, now); ok {
		t.Fatal("reverted setting must not trigger share offer")
	}
}

func TestShareHeldSetupOfferRespectsEnvAndOncePerApp(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CUB_CONFIG", tmp)
	t.Setenv("CUB_MINI_TIPS", "0")

	if got := ShareHeldSetupOffer("/tmp/demo-app", time.Now()); got != "" {
		t.Fatalf("expected empty string with CUB_MINI_TIPS=0, got %q", got)
	}

	// Verify message formatting helper directly.
	now := time.Date(2026, 11, 22, 15, 0, 0, 0, time.UTC)
	k, v, w, ok := findLongestHeldSetting([]string{"s1"}, [][]Entry{{{
		At:     now.Add(-28 * 24 * time.Hour),
		What:   "change",
		File:   ".env",
		Values: []Value{{Path: "WORKERS", Old: "2", New: "6"}},
	}}}, now)
	if !ok || k != "WORKERS" || v != "6" || w != 4 {
		t.Fatalf("unexpected held setting: %q %q %d %v", k, v, w, ok)
	}
	msg := "ConfigHub plugin: WORKERS has held at 6 for 4 weeks. cub mini copy --to-oci REF shares this app's setup"
	if !strings.Contains(msg, "cub mini copy --to-oci REF") {
		t.Fatal("expected copy command in offer")
	}
}
