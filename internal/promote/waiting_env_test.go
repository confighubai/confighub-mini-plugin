package promote

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func TestEnvApprovalPreviewDoesNotShowQuotingAsAnotherChange(t *testing.T) {
	dir := t.TempDir()
	cub := filepath.Join(dir, "cub")
	script := `#!/bin/sh
shift 2
case "$1 $2" in
  'api POST') echo '{"Stages":[{"Gates":[{"Attestation":{"Unsatisfied":[{"UnitSlug":"app","RevisionNum":3}]}}]}]}'; exit 1;;
  'unit get') echo '{"Unit":{"ToolchainType":"AppConfig/Env"}}';;
  'unit data') echo 'GREETING="Hello, world!"';;
  'unit diff') printf '%s\n' '1: -GREETING="Hello, world!"' '1: +GREETING="Welcome to the neighborhood!"';;
  *) echo '[]';;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	client := cubclient.Client{Cub: cub, Config: dir, Context: "hub"}
	w := waitingOrder{id: "test", base: "greeter-base",
		proposes: []string{"app: GREETING=Hello, world! → GREETING=Welcome to the neighborhood!"}}
	changes, _, _ := shipped(client, &w, "greeter-live")
	w.changes = [][]string{changes}
	if len(changes) != 1 || len(w.alsoCarried(0)) != 0 {
		t.Fatalf("preview reports dotenv quoting as another change: changes=%q, extra=%q", changes, w.alsoCarried(0))
	}
	w.proposes = []string{"app: GREETING=Hello, world! → GREETING=Something else"}
	if len(w.alsoCarried(0)) != 1 {
		t.Fatalf("preview hid a distinct setting: %q", changes)
	}
}
