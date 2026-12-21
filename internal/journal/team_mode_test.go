package journal

import (
	"bytes"
	"strings"
	"testing"
)

func TestLazyEarlierSessionsSkipsStartAndRunsOnDemand(t *testing.T) {
	project, _, send := switchesFolder(t)
	t.Setenv(ModeEnv, "")
	t.Setenv(EarlierSessionsEnv, "lazy")

	// SessionStart must not eagerly read earlier Claude Code transcripts.
	if start := send(map[string]any{"hook_event_name": "SessionStart"}); strings.Contains(start, "Product Hunt") {
		t.Fatalf("lazy mode read earlier sessions at SessionStart: %s", start)
	}

	// On-demand `cub mini changes` reads the earlier session cleanly.
	var rec bytes.Buffer
	if err := Changes([]string{"--dir", project}, &rec); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.String(), "Product Hunt") {
		t.Fatalf("lazy mode did not backfill on demand:\n%s", rec.String())
	}
}

func TestStrictProductionHoldRefusesEveryAttempt(t *testing.T) {
	_, send := holdFolder(t)
	t.Setenv(ModeEnv, "")
	t.Setenv(HoldProductionEnv, "strict")

	cmd := "fly secrets set RATE_LIMIT=200 -a api-production"
	for attempt := 1; attempt <= 3; attempt++ {
		out := send("s1", cmd)
		if !held(out) {
			t.Fatalf("attempt %d was not refused under strict hold: %s", attempt, out)
		}
		if !strings.Contains(out, "Strict production hold is active") {
			t.Fatalf("attempt %d missing strict explanation: %s", attempt, out)
		}
	}
}

func TestTeamModeBundleAndOverrides(t *testing.T) {
	project, _, send := switchesFolder(t)
	t.Setenv(ModeEnv, "team")
	t.Setenv(EarlierSessionsEnv, "")
	t.Setenv(HoldProductionEnv, "")
	t.Setenv(AutoAllowBashEnv, "")
	t.Setenv("CUB_MINI_COUNT", "")

	if !TeamMode() {
		t.Fatal("TeamMode() = false, want true")
	}
	if AutoAllowBash() {
		t.Fatal("AutoAllowBash() = true in team mode, want false")
	}
	if countingFlows() {
		t.Fatal("countingFlows() = true in team mode, want false")
	}

	// Earlier sessions stay off both at SessionStart and on demand.
	if start := send(map[string]any{"hook_event_name": "SessionStart"}); strings.Contains(start, "Product Hunt") {
		t.Fatalf("team mode read earlier sessions at start: %s", start)
	}
	var rec bytes.Buffer
	if err := Changes([]string{"--dir", project}, &rec); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.String(), "Product Hunt") {
		t.Fatalf("team mode read earlier sessions on demand:\n%s", rec.String())
	}

	// Production hold refuses every attempt in team mode.
	_, holdSend := holdFolder(t)
	t.Setenv(ModeEnv, "team")
	cmd := "echo 200 | vercel env add RATE_LIMIT production"
	if out1 := holdSend("s1", cmd); !held(out1) {
		t.Fatalf("team mode did not hold 1st attempt: %s", out1)
	}
	if out2 := holdSend("s1", cmd); !held(out2) {
		t.Fatalf("team mode did not hold 2nd attempt: %s", out2)
	}

	// Explicit overrides take precedence over team mode.
	t.Setenv(AutoAllowBashEnv, "1")
	if !AutoAllowBash() {
		t.Fatal("AutoAllowBash() = false with explicit CUB_MINI_AUTO_ALLOW_BASH=1")
	}
	t.Setenv(HoldProductionEnv, "once")
	if holdingProductionStrict() {
		t.Fatal("holdingProductionStrict() = true with explicit CUB_MINI_HOLD_PRODUCTION=once")
	}
}

func TestOptInDefaultsKeepBackfillAndAutoAllowBashOff(t *testing.T) {
	project, _, send := switchesFolder(t)
	t.Setenv(ModeEnv, "")
	t.Setenv(EarlierSessionsEnv, "")
	t.Setenv(AutoAllowBashEnv, "")

	if AutoAllowBash() {
		t.Fatal("AutoAllowBash() = true by default, want false (opt-in)")
	}
	if start := send(map[string]any{"hook_event_name": "SessionStart"}); strings.Contains(start, "Product Hunt") {
		t.Fatalf("default mode eagerly read earlier sessions at SessionStart: %s", start)
	}
	var rec bytes.Buffer
	if err := Changes([]string{"--dir", project}, &rec); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.String(), "Product Hunt") {
		t.Fatalf("default mode read earlier sessions on demand without opt-in:\n%s", rec.String())
	}

	// Explicit opt-in still backfills earlier sessions cleanly.
	t.Setenv(EarlierSessionsEnv, "1")
	rec.Reset()
	if err := Changes([]string{"--dir", project}, &rec); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.String(), "Product Hunt") {
		t.Fatalf("explicit CUB_MINI_EARLIER_SESSIONS=1 did not backfill:\n%s", rec.String())
	}
}
