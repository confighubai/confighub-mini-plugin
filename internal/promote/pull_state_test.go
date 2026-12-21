package promote

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type pullFixture struct {
	cub, source, dest string
}

func newPullFixture(t *testing.T) pullFixture {
	t.Helper()
	f := pullFixture{source: t.TempDir(), dest: t.TempDir()}
	f.cub = filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
case "$3 $4" in
  "unit list") cat "$PULL_FIXTURE/units.json" ;;
  "revision data") cat "$PULL_FIXTURE/revision-$6.env" ;;
  "unit data") cat "$PULL_FIXTURE/current.env" ;;
  "space get") cat "$PULL_FIXTURE/space.json" 2>/dev/null || echo '{"Space":{"Slug":"api-live"}}' ;;
  "revision list") cat "$PULL_FIXTURE/revisions.json" 2>/dev/null || echo '[]' ;;
  "attestation list") cat "$PULL_FIXTURE/attestations.json" 2>/dev/null || echo '[]' ;;
  *) echo "unexpected request: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(f.cub, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PULL_FIXTURE", f.source)
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	f.revision(t, 5, "TIMEOUT=30\n")
	return f
}

func (f pullFixture) revision(t *testing.T, n int, data string) {
	t.Helper()
	for name, content := range map[string]string{
		"units.json":                      fmt.Sprintf(`[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env","HeadRevisionNum":%d}}]`, n),
		fmt.Sprintf("revision-%d.env", n): data,
		"current.env":                     data,
	} {
		if err := os.WriteFile(filepath.Join(f.source, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func (f pullFixture) pull(extra ...string) error {
	return Pull(f.cub, append([]string{"api", "--variant", "live", "--dir", f.dest}, extra...))
}

func TestPullPinsDataToTheListedRevision(t *testing.T) {
	f := newPullFixture(t)
	// The live head changes after unit list. An unversioned read would pair
	// the new value with the old revision number in the local receipt.
	if err := os.WriteFile(filepath.Join(f.source, "current.env"), []byte("TIMEOUT=1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := f.pull(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(f.dest, "app.env"))
	if err != nil || string(data) != "TIMEOUT=30\n" {
		t.Fatalf("pulled %q, %v; want revision 5's data", data, err)
	}
	s := readPullState(f.dest).Files["app.env"]
	if s.Revision != 5 || s.SHA256 != sha(data) {
		t.Fatalf("revision and content differ: %+v", s)
	}
}

func TestPullAdvancesRevisionWithoutRestartingIdenticalContent(t *testing.T) {
	f := newPullFixture(t)
	if err := f.pull(); err != nil {
		t.Fatal(err)
	}
	f.revision(t, 6, "TIMEOUT=30\n")
	marker := filepath.Join(f.source, "restarted")
	if err := f.pull("--restart", `touch "$PULL_FIXTURE/restarted"`); err != nil {
		t.Fatal(err)
	}
	if got := readPullState(f.dest).Files["app.env"].Revision; got != 6 {
		t.Fatalf("saved revision %d, want 6", got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("identical content restarted the service: %v", err)
	}
}

func TestPullWithoutRestartDoesNotForgetAFailedRestart(t *testing.T) {
	f := newPullFixture(t)
	if err := f.pull("--restart", "exit 3"); err == nil {
		t.Fatal("restart failure accepted")
	}
	if !readPullState(f.dest).RestartOwed {
		t.Fatal("restart failure was not saved")
	}
	for _, args := range [][]string{{"--dry-run"}, nil} {
		if err := f.pull(args...); err != nil {
			t.Fatal(err)
		}
		if !readPullState(f.dest).RestartOwed {
			t.Fatal("a pull without a restart command forgot the outstanding restart")
		}
	}
	marker := filepath.Join(f.source, "restarted")
	if err := f.pull("--restart", `touch "$PULL_FIXTURE/restarted"`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("restart was not retried: %v", err)
	}
	if readPullState(f.dest).RestartOwed {
		t.Fatal("successful retry left a restart outstanding")
	}
}

func TestPullRefusesAnUnknownRevisionBeforeWriting(t *testing.T) {
	f := newPullFixture(t)
	f.revision(t, 0, "TIMEOUT=30\n")
	if err := f.pull(); err == nil || !strings.Contains(err.Error(), "revision") {
		t.Fatalf("want a revision error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dest, "app.env")); !os.IsNotExist(err) {
		t.Fatalf("unknown revision wrote a service file: %v", err)
	}
}
