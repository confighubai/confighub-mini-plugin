package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func addedInput(t *testing.T) string {
	t.Helper()
	files := plainKustomizeApp()
	files[prodKustomization] = "namespace: shop\nresources: [../../base, extra.yaml]\n"
	files["overlays/prod/extra.yaml"] = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: production-only}\ndata: {FEATURE: enabled}\n---\napiVersion: v1\nkind: Namespace\nmetadata: {name: shop}\n"
	dir := filepath.Join(t.TempDir(), "api")
	writeInput(t, dir, kustomizeInput{Files: files})
	return dir
}

// A resource an overlay adds is put in its copy whole, with upsert-resources,
// as that copy's own: the base and the other copy do not get it.
func TestAdoptPutsAResourceAnOverlayAddsInItsCopy(t *testing.T) {
	needsRenderer(t)
	dir := addedInput(t)
	copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": rendered(t, filepath.Join(dir, "overlays/prod"))}
	cub, log := hubStandIn(t, "api", copies)
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
	if err != nil {
		t.Fatalf("an overlay that adds a resource was refused: %v\n%s", err, said)
	}
	calls := hubWrites(t, log)
	var upserts []string
	for _, c := range calls {
		if strings.Contains(c, "upsert-resources") {
			upserts = append(upserts, c)
		}
	}
	if len(upserts) != 2 {
		t.Fatalf("want two resources put in live, got:\n%s", strings.Join(calls, "\n"))
	}
	for i, want := range []string{`"ResourceName":"shop/production-only"`, `"ResourceName":"/shop"`} {
		if !strings.Contains(upserts[i], "--space api-live") || !strings.Contains(upserts[i], "--unit app -- upsert-resources") || !strings.Contains(upserts[i], want) {
			t.Errorf("not put in live as %s: %s", want, upserts[i])
		}
	}
	if !strings.Contains(said, "adds ConfigMap/production-only") {
		t.Errorf("adopt does not say live holds what its overlay adds:\n%s", said)
	}
}

// The read-back judges a resource an overlay adds too: a live copy without
// it is not adopted, and what was made is removed.
func TestAdoptReadsBackALiveCopyWithoutTheResourceItsOverlayAdds(t *testing.T) {
	needsRenderer(t)
	dir := addedInput(t)
	cub, _ := hubStandIn(t, "api", map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")),
		"live": rendered(t, filepath.Join(dir, "overlays/staging"))})
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
	if err == nil {
		t.Fatalf("a live copy without the resource its overlay adds was adopted:\n%s", said)
	}
	for _, want := range []string{"api-live did not come to hold what overlays/prod renders", "What it had made in the hub was removed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q:\n%v", want, err)
		}
	}
}

// An upload compares a resource an overlay adds value by value: a value the
// overlay changes in it is set on it in the copy, and a copy that does not
// hold it, as one adopted before adopt carried such a resource, has it named
// as staying in the repository.
func TestAKustomizeUploadSetsWhatAnOverlayChangesInAResourceItAdds(t *testing.T) {
	needsRenderer(t)
	files := plainKustomizeApp()
	files["overlays/staging/kustomization.yaml"] = "namespace: shop-staging\nresources: [../../base, extra.yaml]\n"
	files["overlays/staging/extra.yaml"] = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: staging-only}\ndata: {FEATURE: enabled}\n"
	files[prodKustomization] = "namespace: shop\nresources: [../../base, extra.yaml]\n"
	files["overlays/prod/extra.yaml"] = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: production-only}\ndata: {FEATURE: enabled}\n"
	repo := filepath.Join(t.TempDir(), "api")
	writeInput(t, repo, kustomizeInput{Files: files})
	held := map[string]map[string]ownField{}
	for copy, folder := range map[string]string{"base": "base", "staging": "overlays/staging", "live": "base"} {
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
	if err := os.WriteFile(filepath.Join(repo, "overlays/staging/extra.yaml"), []byte(strings.Replace(files["overlays/staging/extra.yaml"], "enabled", "disabled", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, err = readKustomize(repo, false); err != nil {
		t.Fatal(err)
	}
	names := copyNames(k, held)
	notHeldAdded(k, held)
	plan, _ := planKustomize("api", k, note, true, held, []string{"api-staging"})
	if len(plan.refused) > 0 || len(plan.own["staging"]) != 1 {
		t.Fatalf("refused %v, staging's own %+v", plan.refused, plan.own["staging"])
	}
	if args := strings.Join(setArgsIn(names["staging"], "api", "staging", "why", plan.own["staging"][0].field), " "); !strings.Contains(args, "--resource ConfigMap/staging-only -- set-string-path v1/ConfigMap data.FEATURE disabled") {
		t.Errorf("staging's change is set as %s", args)
	}
	if strings.Join(k.notCarried, "\n") != "overlays/prod adds ConfigMap/production-only, which stays in the repository" {
		t.Errorf("not carried: %q", k.notCarried)
	}
}

// The way back keeps a resource an overlay adds: changed in the hub, it is
// written back as a patch to the overlay that rebuilds to what the hub holds.
func TestTheWayBackRebuildsAResourceAnOverlayAdds(t *testing.T) {
	needsRenderer(t)
	repo := addedInput(t)
	git1(t, repo, "init", "-q", "-b", "main")
	git1(t, repo, "add", ".")
	git1(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "added")
	text := strings.Replace(rendered(t, filepath.Join(repo, "overlays/prod")), "FEATURE: enabled", "FEATURE: disabled", 1)
	docs, err := documents([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(out, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := returnKustomize(repo, deployRecord{GitPath: "overlays/prod", Kustomize: true}, []string{out}, []byte("Off\n"), false); err != nil {
		t.Fatalf("the way back refused: %v", err)
	}
	got, err := renderedKustomize(repo, filepath.Join(repo, "overlays/prod"))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := configurationMap(docs)
	b, _ := configurationMap(got)
	if err := sameConfiguration(a, b); err != nil {
		t.Fatal(err)
	}
}
