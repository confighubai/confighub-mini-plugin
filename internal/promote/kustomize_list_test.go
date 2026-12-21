package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func listInput(t *testing.T) (string, map[string]string) {
	t.Helper()
	files := plainKustomizeApp()
	env := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  template:\n    spec:\n      containers:\n      - name: api\n        env:\n        - {name: MODE, value: %s}\n"
	files["overlays/staging/kustomization.yaml"] += "patches:\n- path: patch.yaml\n"
	files["overlays/staging/patch.yaml"] = strings.Replace(env, "%s", "staging", 1)
	files[prodKustomization] += "patches:\n- path: patch.yaml\n"
	files["overlays/prod/patch.yaml"] = strings.Replace(env, "%s", "production", 1)
	dir := filepath.Join(t.TempDir(), "api")
	writeInput(t, dir, kustomizeInput{Files: files})
	return dir, files
}

// A list the base does not have, such as a container's env, is set whole in
// the copy with set-path.
func TestAdoptSetsAListAnOverlayAddsWhole(t *testing.T) {
	needsRenderer(t)
	dir, _ := listInput(t)
	copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": rendered(t, filepath.Join(dir, "overlays/prod"))}
	cub, log := hubStandIn(t, "api", copies)
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
	if err != nil {
		t.Fatalf("refused: %v\n%s", err, said)
	}
	calls := strings.Join(hubWrites(t, log), "\n")
	for _, want := range []string{
		`--space api-live --toolchain Kubernetes/YAML --protect --change-desc api's live, from overlays/prod --resource Deployment/api -- set-path spec.template.spec.containers.0.env [{"name":"MODE","value":"production"}]`,
		`--space api-staging --toolchain Kubernetes/YAML --protect --change-desc api's staging, from overlays/staging --resource Deployment/api -- set-path spec.template.spec.containers.0.env [{"name":"MODE","value":"staging"}]`,
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("adopt did not ask for %q:\n%s", want, calls)
		}
	}
}

// The read-back judges it: a live copy without the list is not adopted.
func TestAdoptReadsBackALiveCopyWithoutTheListItsOverlayAdds(t *testing.T) {
	needsRenderer(t)
	dir, _ := listInput(t)
	cub, _ := hubStandIn(t, "api", map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": rendered(t, filepath.Join(dir, "base"))})
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
	if err == nil {
		t.Fatalf("a live copy without the env its overlay adds was adopted:\n%s", said)
	}
	if !strings.Contains(err.Error(), "api-live did not come to hold what overlays/prod renders") {
		t.Errorf("the refusal does not name live:\n%v", err)
	}
}

// An upload compares such a list element by element, as the copy holds it:
// a value the overlay changes in it is set on that element, and nothing is
// proposed where the copy holds what the overlay renders.
func TestAKustomizeUploadComparesAListAnOverlayAddsElementByElement(t *testing.T) {
	needsRenderer(t)
	repo, files := listInput(t)
	held := map[string]map[string]ownField{}
	for copy, folder := range map[string]string{"base": "base", "staging": "overlays/staging", "live": "overlays/prod"} {
		docs, err := renderedKustomize(repo, filepath.Join(repo, folder))
		if err != nil {
			t.Fatal(err)
		}
		held[copy] = manifestFields(docs)
	}
	k, err := readKustomize(repo, false)
	if err != nil {
		t.Fatal(err)
	}
	note := journal.AdoptedNote{Name: "api", Last: map[string]map[string]string{"base": fieldText(held["base"])}}
	for copy, o := range k.own {
		note.Last[copy] = fieldText(overlayFields(o.Fields))
	}
	if plan, _ := planKustomize("api", k, note, true, held, []string{"api-staging"}); len(plan.own["staging"]) != 0 || len(plan.refused) != 0 {
		t.Fatalf("with nothing changed, refused %v and proposed %+v", plan.refused, plan.own["staging"])
	}
	if err := os.WriteFile(filepath.Join(repo, "overlays/staging/patch.yaml"), []byte(strings.Replace(files["overlays/staging/patch.yaml"], "value: staging", "value: canary", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, err = readKustomize(repo, false); err != nil {
		t.Fatal(err)
	}
	names := copyNames(k, held)
	plan, _ := planKustomize("api", k, note, true, held, []string{"api-staging"})
	if len(plan.own["staging"]) != 1 {
		t.Fatalf("staging's own %+v", plan.own["staging"])
	}
	if args := strings.Join(setArgsIn(names["staging"], "api", "staging", "why", plan.own["staging"][0].field), " "); !strings.Contains(args, "--resource Deployment/api -- set-string-path apps/v1/Deployment spec.template.spec.containers.0.env.0.value canary") {
		t.Errorf("staging's change is set as %s", args)
	}
}
