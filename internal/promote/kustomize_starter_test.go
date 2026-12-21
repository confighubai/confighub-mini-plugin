package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// After the kustomize-argocd starter connected an app, its base and staging
// hold the starter's annotations, which the repository does not render. An
// upload of a change to the staging overlay, with no note of what the
// repository last rendered, refused them all as taken out of the base, and
// the person's change did not reach the hub. They are ConfigHub mini's own,
// kept in the hub only: the upload leaves them out of the comparison.
func TestAKustomizeUploadLeavesOutTheAnnotationsAStarterKeepsInTheHub(t *testing.T) {
	needsRenderer(t)
	starters, _ := filepath.Abs(filepath.Join("..", "..", "starters"))
	t.Setenv("CUB_MINI_STARTERS", starters)
	dir := writeKustomizeFixture(t, kustomizeFixture)
	hubOnly := "    argocd.argoproj.io/compare-options: ServerSideDiff=true\n    argocd.argoproj.io/sync-options: ServerSideApply=true\n    argocd.argoproj.io/sync-wave: \"0\"\n"
	data := map[string]string{}
	for copy, folder := range map[string]string{"base": "base", "staging": "overlays/staging", "live": "overlays/prod"} {
		text := rendered(t, filepath.Join(dir, folder))
		if copy != "live" {
			text = strings.ReplaceAll("\n"+text, "\nmetadata:\n", "\nmetadata:\n  annotations:\n"+hubOnly)[1:]
		}
		data["orders-"+copy] = text
	}
	// The person's change, in the staging overlay.
	overlay := filepath.Join(dir, "overlays/staging/configmap.yaml")
	b, _ := os.ReadFile(overlay)
	if !strings.Contains(string(b), "LOG_LEVEL: debug") {
		t.Fatal("the fixture's staging overlay no longer sets LOG_LEVEL: debug")
	}
	os.WriteFile(overlay, []byte(strings.Replace(string(b), "LOG_LEVEL: debug", "LOG_LEVEL: trace", 1)), 0o644)
	script := "#!/bin/sh\ncase \"$*\" in\n"
	for space, text := range data {
		f := filepath.Join(t.TempDir(), space+".yaml")
		os.WriteFile(f, []byte(text), 0o644)
		script += "  *\"unit data app --space " + space + "\"*) cat " + f + " ;;\n"
	}
	script += `  *"unit list --space orders-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"Kubernetes/YAML"}}]' ;;
  *"component get orders"*) echo '{"Component":{"Slug":"orders","Annotations":{"confighub-mini.starter":"kustomize-argocd@1"}}}' ;;
  *"space get orders-live"*) echo '{"Space":{"Slug":"orders-live","ComponentID":"c1"}}' ;;
  *"space get orders-staging"*) echo '{"Space":{"Slug":"orders-staging","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"orders","AllowedChangeWorkflowIDs":["w1"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"orders-live-approval","Stages":[{"Name":"live","Prerequisites":[{"Kind":"approval"}]}]}}' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	cub := filepath.Join(t.TempDir(), "cub")
	os.WriteFile(cub, []byte(script), 0o755)
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	var err error
	out := capture(t, func() {
		err = proposeKustomize(cub, c, "orders", dir, []string{"orders-live", "orders-staging"}, "Trace in staging", true, "")
	})
	if err != nil {
		t.Fatalf("the upload refused: %v\n%s", err, out)
	}
	if !strings.Contains(out, "LOG_LEVEL=trace") {
		t.Errorf("the person's change is not proposed for staging:\n%s", out)
	}
	if strings.Contains(out, "argocd.argoproj.io") {
		t.Errorf("the starter's annotations are named as a difference:\n%s", out)
	}
}
