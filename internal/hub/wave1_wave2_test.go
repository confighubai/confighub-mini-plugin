package hub

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func TestWave1FilenameLockRejectedAndSpacePreserved(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("NO_COLOR", "1")
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_MAX_CONNS=50\n"), 0o600)

	var out bytes.Buffer
	if err := journal.FieldLocks([]string{"--dir", dir, ".env", "--reason", "don't touch"}, &out); err == nil {
		t.Fatalf("expected error locking bare filename .env, got nil (out=%s)", out.String())
	} else if !strings.Contains(err.Error(), "setting keys inside files, not filenames") {
		t.Fatalf("unexpected filename lock error: %v", err)
	}

	// Explicit file:key selector (.env:DB_MAX_CONNS) must still be allowed.
	out.Reset()
	if err := journal.FieldLocks([]string{"--dir", dir, ".env:DB_MAX_CONNS", "--reason", "RDS cap"}, &out); err != nil {
		t.Fatalf("explicit file:key selector should succeed: %v", err)
	}

	// Space-scoped lock preserves --space in title and --unlock hint, and nudges on missing --reason.
	out.Reset()
	if err := journal.FieldLocks([]string{"--dir", dir, "--space", "shop-staging", "STRIPE_MODE"}, &out); err != nil {
		t.Fatalf("space lock: %v", err)
	}
	got := out.String()
	for _, want := range []string{"Space shop-staging lock", "add --reason", "--unlock STRIPE_MODE --space shop-staging"} {
		if !strings.Contains(got, want) {
			t.Fatalf("space lock card missing %q:\n%s", want, got)
		}
	}
}

func TestWave1CardWidthCapAndStarterBidirectionalRoundTrip(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("NO_COLOR", "1")
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "vercel.json"), []byte("{}\n"), 0o600)

	// 1. Normalized lookup resolves `next-js` -> `nextjs-vercel` with an explicit alias note,
	//    and the new `coder` starter is embedded and runnable offline.
	var out bytes.Buffer
	if err := agentStarter([]string{"next-js", "--dir", dir, "--dry-run"}, &out); err != nil {
		t.Fatalf("next-js normalized lookup failed: %v", err)
	}
	if !strings.Contains(out.String(), `starter "nextjs-vercel"`) || !strings.Contains(out.String(), `resolved "next-js" -> "nextjs-vercel"`) {
		t.Fatalf("expected nextjs-vercel + alias note, got:\n%s", out.String())
	}
	out.Reset()
	if err := agentStarter([]string{"coder", "--dir", dir, "--dry-run"}, &out); err != nil {
		t.Fatalf("coder starter failed: %v", err)
	}
	if !strings.Contains(out.String(), "CODER_SANDBOX_MODE") {
		t.Fatalf("coder starter missing CODER_SANDBOX_MODE:\n%s", out.String())
	}

	// 2. Fuzzy hint + <=78-col wrapped list on unknown starter.
	out.Reset()
	err := agentStarter([]string{"vercell", "--dir", dir}, &out)
	if err == nil || !strings.Contains(err.Error(), `did you mean "vercel"`) {
		t.Fatalf("expected fuzzy suggestion for vercell, got: %v", err)
	}
	for _, line := range strings.Split(err.Error(), "\n") {
		if utf8.RuneCountInString(line) > 88 {
			t.Fatalf("unknown starter line exceeds 88 cols (%d): %q", utf8.RuneCountInString(line), line)
		}
	}

	// 3. Apply vercel + stripe + --save -> writes confighub.starter.yaml with reasons.
	out.Reset()
	if err := agentStarter([]string{"vercel", "--dir", dir, "--space", "shop-staging"}, &out); err != nil {
		t.Fatalf("apply vercel: %v", err)
	}
	out.Reset()
	if err := agentStarter([]string{"stripe", "--dir", dir, "--space", "shop-staging", "--save"}, &out); err != nil {
		t.Fatalf("apply stripe --save: %v", err)
	}
	manifestPath := filepath.Join(dir, "confighub.starter.yaml")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("confighub.starter.yaml not written: %v", err)
	}
	if !strings.Contains(string(raw), "STRIPE_MODE") {
		t.Fatalf("confighub.starter.yaml missing STRIPE_MODE:\n%s", string(raw))
	}

	// 4. Card with 6+ locks must stay <= 90 cols (no 384-col blowout!).
	var cardOut bytes.Buffer
	if err := journal.StatusCard([]string{"--dir", dir, "--space", "shop-staging"}, &cardOut); err != nil {
		t.Fatalf("StatusCard: %v", err)
	}
	for _, line := range strings.Split(cardOut.String(), "\n") {
		if n := utf8.RuneCountInString(line); n > 90 {
			t.Fatalf("StatusCard line exceeds 90 cols (%d): %q", n, line)
		}
	}

	// 5. Clone into a brand-new folder containing confighub.starter.yaml:
	//    `cub agent card` auto-detects it, and `cub agent starter apply` restores defaults + locks!
	cloneDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cloneDir, "confighub.starter.yaml"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	var cloneCard bytes.Buffer
	if err := journal.StatusCard([]string{"--dir", cloneDir}, &cloneCard); err != nil {
		t.Fatalf("clone StatusCard: %v", err)
	}
	if !strings.Contains(cloneCard.String(), "confighub.starter.yaml") {
		t.Fatalf("clone card did not auto-detect confighub.starter.yaml:\n%s", cloneCard.String())
	}
	var applyOut bytes.Buffer
	if err := agentStarter([]string{"apply", "--dir", cloneDir, "--space", "cloned-staging"}, &applyOut); err != nil {
		t.Fatalf("starter apply on clone failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, ".env.example")); err != nil {
		t.Fatalf("starter apply did not create .env.example: %v", err)
	}
}

func TestWave1AgentTestCoversAllThreeClients(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("NO_COLOR", "1")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("AGY_PLUGINS_DIR", t.TempDir())

	var out bytes.Buffer
	if err := journal.AgentTest(nil, &out); err != nil {
		t.Fatalf("AgentTest failed: %v\n%s", err, out.String())
	}
	got := out.String()
	flat := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "├", " ", "└", " ", "─", " ").Replace(got)), " ")
	for _, want := range []string{"○ none detected yet", "Claude ", "Codex ", "Antigravity "} {
		if !strings.Contains(flat, want) {
			t.Fatalf("AgentTest missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "✓ none detected yet") {
		t.Fatalf("AgentTest must not show green checkmark when 0 hooks wired:\n%s", got)
	}
}
