package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func TestAgentStarterListInspectAndApply(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	proj := filepath.Join(t.TempDir(), "shop")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CUB_MINI_CHANGES_DIR", filepath.Join(home, "changes"))
	t.Setenv("NO_COLOR", "1")

	// 1. list --json returns all 17 embedded starters
	var listBuf bytes.Buffer
	if err := agentStarter([]string{"list", "--json"}, &listBuf); err != nil {
		t.Fatalf("starter list failed: %v", err)
	}
	var entries []starterListEntry
	if err := json.Unmarshal(listBuf.Bytes(), &entries); err != nil {
		t.Fatalf("decode list json: %v\n%s", err, listBuf.String())
	}
	if len(entries) < 17 {
		t.Fatalf("expected >= 17 embedded starters, got %d", len(entries))
	}

	// 2. inspect alias ("fly" -> "rails-fly")
	var inspBuf bytes.Buffer
	if err := agentStarter([]string{"inspect", "fly"}, &inspBuf); err != nil {
		t.Fatalf("starter inspect fly failed: %v", err)
	}
	if !strings.Contains(inspBuf.String(), "rails-fly") {
		t.Fatalf("expected alias fly -> rails-fly, got:\n%s", inspBuf.String())
	}

	// 3. --dry-run does not touch disk or locks
	var dryBuf bytes.Buffer
	if err := agentStarter([]string{"vercel", "--dir", proj, "--space", "shop-staging", "--dry-run"}, &dryBuf); err != nil {
		t.Fatalf("starter vercel --dry-run failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(proj, ".env.example")); !os.IsNotExist(err) {
		t.Fatalf("expected --dry-run not to write .env.example")
	}

	// 4. Seed an existing key in .env.example and apply stripe starter
	envEx := filepath.Join(proj, ".env.example")
	if err := os.WriteFile(envEx, []byte("STRIPE_CURRENCY=gbp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var applyBuf bytes.Buffer
	if err := agentStarter([]string{"stripe", "--dir", proj, "--space", "shop-staging", "--json"}, &applyBuf); err != nil {
		t.Fatalf("starter stripe apply failed: %v", err)
	}
	var res starterApplyResult
	if err := json.Unmarshal(applyBuf.Bytes(), &res); err != nil {
		t.Fatalf("decode apply json: %v\n%s", err, applyBuf.String())
	}
	if res.Starter != "stripe" || res.Space != "shop-staging" {
		t.Fatalf("unexpected apply result: %+v", res)
	}
	if len(res.ConnectedStacks) != 1 || res.ConnectedStacks[0] != "stripe" {
		t.Fatalf("expected stripe stack connected, got %v", res.ConnectedStacks)
	}
	rawEx, err := os.ReadFile(envEx)
	if err != nil {
		t.Fatal(err)
	}
	sEx := string(rawEx)
	if !strings.Contains(sEx, "STRIPE_CURRENCY=gbp") || !strings.Contains(sEx, "STRIPE_MODE=test") {
		t.Fatalf("expected existing key preserved and STRIPE_MODE=test added, got:\n%s", sEx)
	}
	// Verify lock was armed in Space shop-staging
	restore, err := journal.WithSpace("shop-staging")
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	locks := journal.ListLocks(proj)
	found := false
	for _, fl := range locks {
		if fl.Key == "STRIPE_MODE" && strings.Contains(fl.Reason, "test mode") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected STRIPE_MODE lock armed in Space shop-staging, got %+v", locks)
	}
}
