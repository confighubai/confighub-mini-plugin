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

func setupFakeSandboxHub(t *testing.T) (proj, cfgDir, logPath, offlineFlag string) {
	t.Helper()
	home := t.TempDir()
	proj = filepath.Join(home, "proj")
	cfgDir = filepath.Join(home, ".confighub")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath = filepath.Join(home, "cub.log")
	offlineFlag = filepath.Join(home, "offline")
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cub := filepath.Join(binDir, "cub")
	script := `#!/bin/sh
echo "$*" >> ` + logPath + `
if [ -f ` + offlineFlag + ` ]; then
  exit 1
fi
if [ "$1" = "--context" ]; then
  shift 2
fi
name="none"
if [ -f .confighub-app ]; then
  name=$(head -n 1 .confighub-app | tr -d '\r\n')
fi
case "$1 $2" in
  "space list")
    case "$*" in
      *"--where"*) echo '[{"Space":{"SpaceID":"b","ComponentID":"k","Slug":"'$name'-base"}}]' ;;
      *) echo '[]' ;;
    esac
    ;;
  "unit list")
    echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env","HeadRevisionNum":1}}]'
    ;;
  "space get")
    echo '{"Space":{"ComponentID":"k"}}'
    ;;
  "component get")
    echo '{"Component":{"Slug":"'$name'"}}'
    ;;
  "unit get")
    echo '{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env","HeadRevisionNum":1}}'
    ;;
  "unit data")
    space=""
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--space" ]; then space="$a"; fi
      prev="$a"
    done
    echo "SOURCE_NAME=$space"
    echo "BATCH_SIZE=20"
    echo "RETRY_LIMIT=3"
    ;;
  "function set")
    case "$*" in
      *"--dry-run"*)
        echo "Resource: NoSchema app"
        echo "  ~ [Update] $*"
        ;;
    esac
    ;;
esac
exit 0
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	t.Setenv("CUB_CONFIG", cfgDir)
	t.Setenv("CUB_CONTEXT", "audit")
	t.Setenv("NO_COLOR", "1")
	return proj, cfgDir, logPath, offlineFlag
}

func TestSandboxAppIsolationAndBinding(t *testing.T) {
	proj, _, logPath, _ := setupFakeSandboxHub(t)
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	hooks := sandboxHooks("")

	// 1. Mismatch between --app and .confighub-app must stop before reading Hub or running child.
	if err := os.WriteFile(filepath.Join(proj, ".confighub-app"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	booted := filepath.Join(proj, "booted")
	var out bytes.Buffer
	err = journal.SandboxExecWithHooks([]string{
		"--app", "beta", "--pull", "--env", "staging", "--mode", "test",
		"--", "sh", "-c", `echo "$SOURCE_NAME" > booted`,
	}, &out, hooks)
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected app mismatch error, got %v", err)
	}
	if _, statErr := os.Stat(booted); statErr == nil {
		t.Fatal("child ran despite --app / .confighub-app mismatch")
	}
	if _, statErr := os.Stat(logPath); statErr == nil {
		raw, _ := os.ReadFile(logPath)
		t.Fatalf("Hub was queried despite --app mismatch:\n%s", string(raw))
	}

	// 2. Matching --app beta succeeds and pulls beta-staging.
	if err := os.WriteFile(filepath.Join(proj, ".confighub-app"), []byte("beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = journal.SandboxExecWithHooks([]string{
		"--app", "beta", "--pull", "--env", "staging", "--mode", "test",
		"--", "sh", "-c", `echo "$SOURCE_NAME" > booted`,
	}, &out, hooks)
	if err != nil {
		t.Fatalf("matching --app failed: %v", err)
	}
	gotBooted, _ := os.ReadFile(booted)
	if strings.TrimSpace(string(gotBooted)) != "beta-staging" {
		t.Fatalf("expected beta-staging, got %q", string(gotBooted))
	}
	_ = os.Remove(booted)

	// 3. Required --pull with no .confighub-app fails closed before running child.
	_ = os.Remove(filepath.Join(proj, ".confighub-app"))
	err = journal.SandboxExecWithHooks([]string{
		"--app", "beta", "--pull", "--env", "staging", "--mode", "test",
		"--", "sh", "-c", `echo "ran" > booted`,
	}, &out, hooks)
	if err == nil {
		t.Fatal("expected required --pull with no binding to fail")
	}
	if _, statErr := os.Stat(booted); statErr == nil {
		t.Fatal("child ran despite unresolved required --pull")
	}

	// 4. Intentional offline run (no --pull, no binding) still boots cleanly.
	err = journal.SandboxExecWithHooks([]string{
		"--app", "beta", "--env", "staging", "--mode", "test",
		"--", "sh", "-c", `echo "offline-ok" > booted`,
	}, &out, hooks)
	if err != nil {
		t.Fatalf("intentional offline run failed: %v", err)
	}
	gotOffline, _ := os.ReadFile(booted)
	if strings.TrimSpace(string(gotOffline)) != "offline-ok" {
		t.Fatalf("expected offline-ok, got %q", string(gotOffline))
	}
}

func TestSandboxQueueBindingLegacyAndConflictProtection(t *testing.T) {
	proj, _, logPath, offlineFlag := setupFakeSandboxHub(t)
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	hooks := sandboxHooks("")
	cfgFile := filepath.Join(proj, "app-config.json")

	// 1. Offline capture for "shop" queues BATCH_SIZE 20 -> 30.
	_ = os.WriteFile(offlineFlag, nil, 0o600)
	_ = os.WriteFile(filepath.Join(proj, ".confighub-app"), []byte("shop\n"), 0o644)
	_ = os.WriteFile(cfgFile, []byte(`{"BATCH_SIZE":"20","RETRY_LIMIT":"3"}`+"\n"), 0o644)
	var out bytes.Buffer
	if err := journal.SandboxExecWithHooks([]string{
		"--app", "shop", "--env", "staging", "--file", "app-config.json",
		"--reason", "Set batch size to 30", "--capture", "--",
		"sh", "-c", `echo '{"BATCH_SIZE":"30","RETRY_LIMIT":"3"}' > app-config.json`,
	}, &out, hooks); err != nil {
		t.Fatalf("offline shop capture failed: %v", err)
	}

	// 2. Also plant a legacy pending handoff lacking TargetSpace/TargetContext.
	legacyDir := filepath.Join(journal.Dir(), filepath.Base(filepath.Dir(filepath.Join(proj, "x"))))
	_ = legacyDir
	pending := journal.PendingSandboxHandoffs(proj)
	if len(pending) != 1 || pending[0].App != "shop" || pending[0].TargetSpace != "shop-base" {
		t.Fatalf("expected 1 bound shop pending handoff, got %+v", pending)
	}
	legacy := journal.SandboxHandoff{
		ID:         "20260101T000000.000000000Z",
		App:        "store",
		Env:        "staging",
		Reason:     "Legacy pre-binding capture",
		Status:     "waiting",
		CapturedAt: "2026-01-01T00:00:00Z",
		Changes:    []journal.SandboxChange{{File: "app-config.json", Key: "RETRY_LIMIT", Old: "3", HadOld: true, New: "9"}},
	}
	if err := journal.UpdateSandboxHandoffBinding(proj, legacy); err != nil {
		t.Fatalf("write legacy handoff: %v", err)
	}

	// 3. Rebind folder to "store" and run connected capture for BATCH_SIZE 20 -> 45.
	_ = os.Remove(offlineFlag)
	_ = os.WriteFile(logPath, nil, 0o600)
	_ = os.WriteFile(filepath.Join(proj, ".confighub-app"), []byte("store\n"), 0o644)
	_ = os.WriteFile(cfgFile, []byte(`{"BATCH_SIZE":"20","RETRY_LIMIT":"3"}`+"\n"), 0o644)
	out.Reset()
	if err := journal.SandboxExecWithHooks([]string{
		"--app", "store", "--env", "staging", "--file", "app-config.json",
		"--reason", "Set batch size to 45", "--capture", "--",
		"sh", "-c", `echo '{"BATCH_SIZE":"45","RETRY_LIMIT":"3"}' > app-config.json`,
	}, &out, hooks); err != nil {
		t.Fatalf("connected store capture failed: %v", err)
	}

	raw, _ := os.ReadFile(logPath)
	calls := string(raw)
	if !strings.Contains(calls, "--space store-base") || !strings.Contains(calls, "BATCH_SIZE 45") {
		t.Fatalf("expected store-base write for 45:\n%s", calls)
	}
	if strings.Contains(calls, "BATCH_SIZE 30") {
		t.Fatalf("cross-app pending shop handoff was redirected to store-base:\n%s", calls)
	}
	if strings.Contains(calls, "RETRY_LIMIT 9") {
		t.Fatalf("legacy handoff without binding metadata was auto-replayed:\n%s", calls)
	}
	rem := journal.PendingSandboxHandoffs(proj)
	if len(rem) != 2 {
		t.Fatalf("expected both shop and legacy handoffs to remain pending, got %+v", rem)
	}
	for _, h := range rem {
		if h.ReplayBlocked == "" {
			b, _ := json.Marshal(h)
			t.Fatalf("expected ReplayBlocked recovery explanation on pending handoff: %s", string(b))
		}
	}

	// 4. Same-app stale conflict: switch back to "shop" and capture 20 -> 45.
	// Pending "shop" 20 -> 30 must NOT overwrite 45, while an independent
	// "shop" capture (RETRY_LIMIT 3 -> 6) must still replay cleanly.
	indep := journal.SandboxHandoff{
		ID:            "20260102T000000.000000000Z",
		App:           "shop",
		Env:           "staging",
		TargetHub:     os.Getenv("CUB_CONFIG"),
		TargetContext: "audit",
		TargetSpace:   "shop-base",
		TargetUnit:    "app",
		Reason:        "Independent retry bump",
		Status:        "waiting",
		CapturedAt:    "2026-01-02T00:00:00Z",
		Changes:       []journal.SandboxChange{{File: "app-config.json", Key: "RETRY_LIMIT", Old: "3", HadOld: true, New: "6"}},
	}
	if err := journal.UpdateSandboxHandoffBinding(proj, indep); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(logPath, nil, 0o600)
	_ = os.WriteFile(filepath.Join(proj, ".confighub-app"), []byte("shop\n"), 0o644)
	_ = os.WriteFile(cfgFile, []byte(`{"BATCH_SIZE":"20","RETRY_LIMIT":"3"}`+"\n"), 0o644)
	out.Reset()
	if err := journal.SandboxExecWithHooks([]string{
		"--app", "shop", "--env", "staging", "--file", "app-config.json",
		"--reason", "Set batch size to 45", "--capture", "--",
		"sh", "-c", `echo '{"BATCH_SIZE":"45","RETRY_LIMIT":"3"}' > app-config.json`,
	}, &out, hooks); err != nil {
		t.Fatalf("connected shop capture failed: %v", err)
	}
	raw, _ = os.ReadFile(logPath)
	calls = string(raw)
	if !strings.Contains(calls, "BATCH_SIZE 45") {
		t.Fatalf("expected BATCH_SIZE 45 write:\n%s", calls)
	}
	if strings.Contains(calls, "BATCH_SIZE 30") {
		t.Fatalf("stale BATCH_SIZE 30 overwrote newer 45:\n%s", calls)
	}
	if !strings.Contains(calls, "RETRY_LIMIT 6") {
		t.Fatalf("independent RETRY_LIMIT 6 edit should have replayed:\n%s", calls)
	}
	var sawConflict bool
	for _, h := range journal.PendingSandboxHandoffs(proj) {
		if h.App == "shop" && strings.Contains(h.ReplayBlocked, `old="20", current="45", proposed="30"`) {
			sawConflict = true
		}
	}
	if !sawConflict {
		t.Fatalf("expected conflict reason showing old/current/proposed on stale shop handoff: %+v", journal.PendingSandboxHandoffs(proj))
	}
}
