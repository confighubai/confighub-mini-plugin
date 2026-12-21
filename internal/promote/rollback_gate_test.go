package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// On a copy behind an approval, a rollback writes nothing there: it sets the
// value back in the base, where it is still what the change order brought,
// and asks for the copy with a change order. A value the base changed since
// is named and left.
func TestARollbackOfProductionIsAProposal(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	cub := filepath.Join(dir, "cub")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"unit get --space billing-base app"*) echo '{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env"}}' ;;
  *"unit data app --space billing-base"*) printf 'SSM_MAX_RETRIES=2\nLOG_LEVEL=debug\n' ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: dir, Context: "hub"}
	steps := []baseStep{
		{unit: "app", toolchain: "AppConfig/Env", path: "SSM_MAX_RETRIES", from: "2", to: "5"},
		{unit: "app", toolchain: "AppConfig/Env", path: "LOG_LEVEL", from: "warn", to: "info"},
	}
	var err error
	said := capture(t, func() {
		err = rollbackByOrder(c, "billing-live", "billing-base", "upload-1", "billing-live-approval", "Invoices are out", steps, nil, nil, false)
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, said)
	}
	b, _ := os.ReadFile(log)
	calls := string(b)
	if strings.Contains(calls, "--space billing-live --unit") {
		t.Errorf("production was written:\n%s", calls)
	}
	if !strings.Contains(calls, "function set --space billing-base --unit app") || !strings.Contains(calls, "SSM_MAX_RETRIES 5") {
		t.Errorf("the base was not set back:\n%s", calls)
	}
	if !strings.Contains(calls, "changeorder create --space billing-base") || !strings.Contains(calls, "--in-scope-space billing-live") {
		t.Errorf("no change order asks for production:\n%s", calls)
	}
	if !strings.Contains(said, "LOG_LEVEL is debug in billing-base, changed after the change order") || !strings.Contains(said, "mini approve billing-base/") {
		t.Errorf("what it says:\n%s", said)
	}
}
