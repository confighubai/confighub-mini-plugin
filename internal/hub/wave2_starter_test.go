package hub

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
)

// Bug 1: `cub agent starter --save` must emit a confighub.starter.yaml that
// `cub agent starter apply` loads cleanly in a fresh clone — even when
// vercel.json contains list keys like `crons[0].path` and ordinary settings
// lack explicit --reason flags.
func TestStarterSaveRoundTripsCleanlyWithVercelCronsAndNoExplicitReasons(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CONFIGHUB_SPACE", "")
	t.Setenv("NO_COLOR", "1")

	repo := t.TempDir()
	// Repo with vercel.json containing crons[0].path (list key) + app-config.json without reasons + a Space lock.
	if err := os.WriteFile(filepath.Join(repo, "vercel.json"), []byte(`{"framework":"nextjs","crons":[{"path":"/api/cron","schedule":"0 5 * * *"}]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "app-config.json"), []byte(`{"DB_MAX_CONNS":50,"CACHE_TTL":120}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var lockSink bytes.Buffer
	if err := journal.FieldLocks([]string{"--dir", repo, "DB_MAX_CONNS", "--reason", "RDS db.t3.medium ceiling"}, &lockSink); err != nil {
		t.Fatal(err)
	}

	var saveOut bytes.Buffer
	if err := agentStarter([]string{"--dir", repo, "--save"}, &saveOut); err != nil {
		t.Fatalf("starter --save failed: %v", err)
	}

	manifestPath := filepath.Join(repo, "confighub.starter.yaml")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", manifestPath, err)
	}
	if strings.Contains(string(raw), "crons[0]") {
		t.Fatalf("exported starter must skip list-indexed keys like crons[0].path:\n%s", string(raw))
	}
	m, err := starter.Parse("confighub.starter.yaml", raw)
	if err != nil {
		t.Fatalf("exported starter failed starter.Parse: %v\n%s", err, string(raw))
	}
	if len(m.Defaults) != 1 || m.Defaults[0].Key != "DB_MAX_CONNS" {
		t.Fatalf("expected starter --save to export ONLY explicitly locked/reasoned keys (not unreasoned CACHE_TTL), got %+v", m.Defaults)
	}

	// Simulate a teammate cloning into a fresh repo and running `cub agent starter apply`!
	clone := t.TempDir()
	if err := os.WriteFile(filepath.Join(clone, "confighub.starter.yaml"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	var applyOut bytes.Buffer
	if err := agentStarter([]string{"apply", "--dir", clone}, &applyOut); err != nil {
		t.Fatalf("starter apply failed in fresh clone: %v\nmanifest:\n%s", err, string(raw))
	}
	if !strings.Contains(applyOut.String(), "RDS db.t3.medium ceiling") {
		t.Fatalf("expected applied starter card to display lock rationale, got:\n%s", applyOut.String())
	}
	cloneLocks := journal.ListLocks(journal.Project(clone))
	foundLock := false
	for _, fl := range cloneLocks {
		if fl.Key == "DB_MAX_CONNS" && strings.Contains(fl.Reason, "RDS db.t3.medium ceiling") {
			foundLock = true
		}
	}
	if !foundLock {
		t.Fatalf("expected DB_MAX_CONNS lock to be armed in fresh clone, got %+v", cloneLocks)
	}
}
