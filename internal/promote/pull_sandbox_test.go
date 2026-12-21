package promote

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPullSandboxConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CUB_CONFIG", dir)
	t.Setenv("CUB_CONTEXT", "test-ctx")

	fakeCub := filepath.Join(dir, "cub")
	script := `#!/bin/sh
if [ "$1" = "--context" ] && [ "$2" = "test-ctx" ]; then
  shift 2
fi
if [ "$1" = "unit" ] && [ "$2" = "data" ] && [ "$3" = "--space" ] && [ "$4" = "shop-staging" ] && [ "$5" = "app" ]; then
  printf '# app config\nBATCH_SIZE=240\nLOG_LEVEL="debug"\n'
  exit 0
fi
if [ "$1" = "unit" ] && [ "$2" = "data" ] && [ "$3" = "--space" ] && [ "$4" = "shop-base" ] && [ "$5" = "app" ]; then
  printf 'BATCH_SIZE=120\n'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(fakeCub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	vals, note, err := PullSandboxConfig(fakeCub, "shop", "sandbox")
	if err != nil {
		t.Fatalf("PullSandboxConfig: %v", err)
	}
	if note != "pulled from shop-staging" {
		t.Fatalf("unexpected note %q", note)
	}
	if vals["BATCH_SIZE"] != "240" || vals["LOG_LEVEL"] != "debug" {
		t.Fatalf("unexpected pulled values: %+v", vals)
	}
}
