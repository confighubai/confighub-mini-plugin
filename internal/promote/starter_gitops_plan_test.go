package promote

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitOpsPlanRequiresOneTargetAndReportsFluxOrder(t *testing.T) {
	plan := filepath.Join(t.TempDir(), "flux.json")
	data := []byte(`{"components":[{"stages":[{"name":"dev","variants":[{"cluster":"dev","kustomization":"flux-system/apps","path":"apps/dev"}]},{"name":"prod","variants":[{"cluster":"prod","kustomization":"flux-system/apps","path":"apps/prod"}]}]}],"reconcileOrder":[["infra"],["apps","tenants"]],"writesToGit":["image automation"]}`)
	if err := os.WriteFile(plan, data, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := readGitOpsPlan(plan, "apps", "", &out); err == nil ||
		!strings.Contains(out.String(), "apps/dev") || !strings.Contains(out.String(), "apps/prod") {
		t.Fatalf("ambiguous plan: %v\n%s", err, &out)
	}
	out.Reset()
	target, err := readGitOpsPlan(plan, "flux-system/apps", "prod", &out)
	if err != nil || target.controller != "flux" || target.path != "apps/prod" ||
		!strings.Contains(out.String(), "infra → apps, tenants") || !strings.Contains(out.String(), "writes to Git") {
		t.Fatalf("selected target: %+v, %v\n%s", target, err, &out)
	}
}
