package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Whether starters are on is asked of the hub once an upgrade, not once for
// every key of every app: with the setting unset, each ask is a cub process
// and a request to the hub.
func TestAnUpgradeAsksWhetherStartersAreOnOnce(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	cub := filepath.Join(dir, "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"unit list --space base --where Slug = 'pat'"*) echo '[{"Unit":{"UnitID":"p1","HeadRevisionNum":2}}]' ;;
  *"space list"*) echo '[{"Space":{"SpaceID":"s1","Slug":"a1-base","ComponentID":"c1"}},{"Space":{"SpaceID":"s2","Slug":"a2-base","ComponentID":"c2"}}]' ;;
  *"unit list --space * --where UpstreamUnitID"*) echo '[{"Unit":{"UnitID":"u1","SpaceID":"s1","Slug":"app","ToolchainType":"AppConfig/Env","UpstreamRevisionNum":1}},{"Unit":{"UnitID":"u2","SpaceID":"s2","Slug":"app","ToolchainType":"AppConfig/Env","UpstreamRevisionNum":1}}]' ;;
  *"revision data pat"*) printf 'A=1\nB=2\nC=3\n' ;;
  *"unit data --space a"*) printf 'A=1\nB=2\nC=3\nD=4\nE=5\n' ;;
  *"mutation-sources"*) echo '[]' ;;
  *"space get"*) exit 1 ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", dir)
	t.Setenv("CUB_CONTEXT", "hub")
	t.Setenv(startersSetting, "")
	var err error
	out := capture(t, func() { err = Upgrade(cub, []string{"base/pat", "--dry-run"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, _ := os.ReadFile(log)
	if n := strings.Count(string(b), "space get"); n > 2 {
		t.Errorf("asked the hub %d times whether it keeps starters, for two apps of five keys", n)
	}
}
