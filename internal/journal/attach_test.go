package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAttachDetectsStackAndStaysReadOnlyByDefault(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, ".vercel"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, ".vercel", "project.json"), []byte(`{"projectId":"p","orgId":"o"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "fly.toml"), []byte("app = 'demo'\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("RATE_LIMIT=600\nSTRIPE_KEY=sk_" + "live_51TestShouldWarn\nSUPABASE_URL=https://x.supabase.co\nNONO_SANDBOX_MODE=test\n"), 0o600)

	var out bytes.Buffer
	if err := Attach([]string{"--dir", dir, "--json"}, &out); err != nil {
		t.Fatalf("Attach --json: %v", err)
	}
	var rep AttachReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report: %v\n%s", err, out.String())
	}
	if !containsStr(rep.Hosts, "vercel") || !containsStr(rep.Hosts, "fly.io") {
		t.Fatalf("expected vercel & fly.io in hosts, got %v", rep.Hosts)
	}
	if !containsStr(rep.Services, "stripe") || !containsStr(rep.Services, "supabase") {
		t.Fatalf("expected stripe & supabase in services, got %v", rep.Services)
	}
	if !containsStr(rep.Sandboxes, "nono") {
		t.Fatalf("expected nono in sandboxes, got %v", rep.Sandboxes)
	}
	if len(rep.LiveKeyWarnings) == 0 {
		t.Fatalf("expected live key warning for sk_" + "live_ in .env")
	}
	if strings.Contains(out.String(), "sk_" + "live_51TestShouldWarn") {
		t.Fatalf("secret value must never appear in attach output")
	}
	// Read-only by default: none of the optional files should exist.
	for _, rel := range []string{".github/workflows/config-review.yml", "AGENTS.md", "confighub.starter.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err == nil {
			t.Fatalf("expected %s not to be written without --write-* flags", rel)
		}
	}
}

func TestAttachWriteFlagsAreIdempotent(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_ENV=staging\nRATE_LIMIT=600\n"), 0o600)

	var first bytes.Buffer
	if err := Attach([]string{"--dir", dir, "--write-pr-review", "--write-agents", "--write-starter", "--json"}, &first); err != nil {
		t.Fatalf("first Attach write: %v", err)
	}
	var rep1 AttachReport
	if err := json.Unmarshal(first.Bytes(), &rep1); err != nil {
		t.Fatalf("unmarshal rep1: %v", err)
	}
	if len(rep1.Written) != 3 {
		t.Fatalf("expected 3 written files, got written=%v skipped=%v", rep1.Written, rep1.Skipped)
	}

	// Second run must be idempotent (all 3 skipped, none overwritten).
	var second bytes.Buffer
	if err := Attach([]string{"--dir", dir, "--write-pr-review", "--write-agents", "--write-starter", "--json"}, &second); err != nil {
		t.Fatalf("second Attach write: %v", err)
	}
	var rep2 AttachReport
	if err := json.Unmarshal(second.Bytes(), &rep2); err != nil {
		t.Fatalf("unmarshal rep2: %v", err)
	}
	if len(rep2.Written) != 0 || len(rep2.Skipped) != 3 {
		t.Fatalf("expected idempotent skip on 2nd run, got written=%v skipped=%v", rep2.Written, rep2.Skipped)
	}
}

func containsStr(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}
