package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A base Unit made with cub unit create has no configHub.configName line.
// Adopt from it made part of the app, then failed with HTTP 400 "paths not
// found", and a retry refused. It now refuses before writing anything.
func TestAdoptFromAPatternWithoutAResourceNameRefusesBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "cub.log")
	cub := filepath.Join(dir, "cub")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "` + log + `"
case "$*" in
  *"unit data --space orders-base app"*) printf 'LIMIT=100\n' ;;
  *"space get"*|*"unit data"*|*"unit get"*|*"component get"*) exit 1 ;;
  *"unit list"*|*"changeorder list"*|*"trigger list"*|*"space list"*) echo '[]' ;;
esac
exit 0
`
	if err := os.WriteFile(cub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(t.TempDir(), "api")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, ".env"), []byte("LIMIT=60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "fake")
	t.Setenv("CUB_MINI_TIPS", "0")
	var err error
	capture(t, func() { err = Adopt(cub, []string{folder, "--name", "api", "--pattern", "orders"}) })
	if err == nil || !strings.Contains(err.Error(), "configHub.configName=app") || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Fatalf("adopt did not refuse by naming the missing line: %v", err)
	}
	ran, _ := os.ReadFile(log)
	for _, line := range strings.Split(string(ran), "\n") {
		for _, write := range []string{" create", " update", " set", "function"} {
			if strings.Contains(line, write) {
				t.Errorf("a command that writes ran before the refusal: %s", line)
			}
		}
	}
}
