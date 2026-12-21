package promote

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFakeReplayCub(t *testing.T, dir, dataBody, revSeq string) (cubPath, logPath string) {
	t.Helper()
	logPath = filepath.Join(dir, "cub.log")
	revFile := filepath.Join(dir, "rev.seq")
	if err := os.WriteFile(revFile, []byte(revSeq), 0o600); err != nil {
		t.Fatal(err)
	}
	dataFile := filepath.Join(dir, "unit.data")
	if err := os.WriteFile(dataFile, []byte(dataBody), 0o600); err != nil {
		t.Fatal(err)
	}
	cubPath = filepath.Join(dir, "cub")
	script := `#!/bin/sh
echo "$*" >> ` + logPath + `
if [ "$1" = "--context" ]; then
  shift 2
fi
case "$1 $2" in
  "space list")
    case "$*" in
      *"--where"*) echo '[{"Space":{"SpaceID":"b","ComponentID":"k","Slug":"shop-base"}}]' ;;
      *) echo '[]' ;;
    esac
    ;;
  "unit list")
    echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env","HeadRevisionNum":2}}]'
    ;;
  "space get")
    echo '{"Space":{"ComponentID":"k"}}'
    ;;
  "component get")
    echo '{"Component":{"Slug":"shop"}}'
    ;;
  "unit get")
    rev=$(head -n 1 ` + revFile + `)
    tail -n +2 ` + revFile + ` > ` + revFile + `.tmp && [ -s ` + revFile + `.tmp ] && mv ` + revFile + `.tmp ` + revFile + ` || rm -f ` + revFile + `.tmp
    [ -z "$rev" ] && rev=2
    echo '{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env","HeadRevisionNum":'$rev'}}'
    ;;
  "unit data")
    cat ` + dataFile + `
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
	if err := os.WriteFile(cubPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cubPath, logPath
}

func TestProposeSandboxHandoffSafeThreeWayAndIdempotency(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "audit")

	t.Run("stale overlap blocks write and reports old current proposed", func(t *testing.T) {
		cub, logPath := writeFakeReplayCub(t, t.TempDir(), "BATCH_SIZE=45\nRETRY_LIMIT=3\n", "2\n2\n")
		_, _, err := ProposeSandboxHandoffSafe(cub, "shop", "app", "staging", "stale offline edit", []SandboxProposalChange{
			{Key: "BATCH_SIZE", Old: "20", HadOld: true, New: "30"},
		}, nil)
		var cerr *SandboxConflictError
		if !errors.As(err, &cerr) {
			t.Fatalf("expected *SandboxConflictError, got %v", err)
		}
		if len(cerr.Conflicts) != 1 || cerr.Conflicts[0].Old != "20" || cerr.Conflicts[0].Current != "45" || cerr.Conflicts[0].Proposed != "30" {
			t.Fatalf("unexpected conflict details: %+v", cerr.Conflicts)
		}
		raw, _ := os.ReadFile(logPath)
		if strings.Contains(string(raw), "function set") {
			t.Fatalf("expected zero function set writes on conflict, got:\n%s", string(raw))
		}
	})

	t.Run("independent edit succeeds and preserves other newer keys", func(t *testing.T) {
		cub, logPath := writeFakeReplayCub(t, t.TempDir(), "BATCH_SIZE=45\nRETRY_LIMIT=3\n", "2\n2\n")
		note, applied, err := ProposeSandboxHandoffSafe(cub, "shop", "app", "staging", "bump retries", []SandboxProposalChange{
			{Key: "RETRY_LIMIT", Old: "3", HadOld: true, New: "6"},
		}, nil)
		if err != nil {
			t.Fatalf("unexpected error for independent key: %v", err)
		}
		if !strings.Contains(note, "shop-base") || applied["RETRY_LIMIT"] != "6" {
			t.Fatalf("unexpected result note=%q applied=%+v", note, applied)
		}
		raw, _ := os.ReadFile(logPath)
		if !strings.Contains(string(raw), "RETRY_LIMIT 6") || strings.Contains(string(raw), "BATCH_SIZE") {
			t.Fatalf("expected only RETRY_LIMIT write, got:\n%s", string(raw))
		}
	})

	t.Run("lost ack retry is idempotent with zero duplicate writes", func(t *testing.T) {
		cub, logPath := writeFakeReplayCub(t, t.TempDir(), "BATCH_SIZE=30\n", "3\n3\n")
		note, applied, err := ProposeSandboxHandoffSafe(cub, "shop", "app", "staging", "retried edit", []SandboxProposalChange{
			{Key: "BATCH_SIZE", Old: "20", HadOld: true, New: "30"},
		}, nil)
		if err != nil {
			t.Fatalf("expected idempotent success, got %v", err)
		}
		if !strings.Contains(note, "idempotent") || applied["BATCH_SIZE"] != "30" {
			t.Fatalf("unexpected idempotent note=%q applied=%+v", note, applied)
		}
		raw, _ := os.ReadFile(logPath)
		if strings.Contains(string(raw), "function set") {
			t.Fatalf("expected zero function set writes on idempotent retry, got:\n%s", string(raw))
		}
	})

	t.Run("concurrent head revision move fails closed before write", func(t *testing.T) {
		cub, logPath := writeFakeReplayCub(t, t.TempDir(), "BATCH_SIZE=20\n", "2\n3\n")
		_, _, err := ProposeSandboxHandoffSafe(cub, "shop", "app", "staging", "racing edit", []SandboxProposalChange{
			{Key: "BATCH_SIZE", Old: "20", HadOld: true, New: "30"},
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "concurrent revision change") {
			t.Fatalf("expected concurrent revision error, got %v", err)
		}
		raw, _ := os.ReadFile(logPath)
		if strings.Contains(string(raw), "function set") {
			t.Fatalf("expected zero function set writes on concurrent rev change, got:\n%s", string(raw))
		}
	})
}
