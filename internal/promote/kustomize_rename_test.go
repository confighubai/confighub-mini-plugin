package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func renamingInput(t *testing.T, field, value string) (dir string) {
	t.Helper()
	files := plainKustomizeApp()
	files[prodKustomization] += field + ": " + value + "\n"
	dir = filepath.Join(t.TempDir(), "api")
	writeInput(t, dir, kustomizeInput{Files: files})
	return dir
}

// An overlay that sets namePrefix or nameSuffix is adopted: its copy holds
// each resource under the overlay's name, and each reference Kustomize
// changes with it, as the copy's own values. A field of a resource is set on
// it by the name the copy holds it under at that moment.
func TestAdoptCarriesAnOverlayThatRenamesEveryResource(t *testing.T) {
	needsRenderer(t)
	for _, c := range []struct{ field, value, config, deployment string }{
		{"namePrefix", "production-", "production-api-config", "production-api"},
		{"nameSuffix", "-production", "api-config-production", "api-production"},
	} {
		t.Run(c.field, func(t *testing.T) {
			dir := renamingInput(t, c.field, c.value)
			copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": rendered(t, filepath.Join(dir, "overlays/prod"))}
			cub, log := hubStandIn(t, "api", copies)
			var err error
			said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
			if err != nil {
				t.Fatalf("an overlay that sets %s was refused: %v\n%s", c.field, err, said)
			}
			calls := strings.Join(hubWrites(t, log), "\n")
			for _, want := range []string{
				"--space api-live --toolchain Kubernetes/YAML --protect --change-desc api's live, from overlays/prod --resource ConfigMap/api-config -- set-string-path v1/ConfigMap metadata.name " + c.config,
				"--space api-live --toolchain Kubernetes/YAML --protect --change-desc api's live, from overlays/prod --resource Deployment/" + c.deployment + " -- set-string-path apps/v1/Deployment spec.template.spec.containers.0.envFrom.0.configMapRef.name " + c.config,
				"--space api-live --toolchain Kubernetes/YAML --protect --change-desc api's live, from overlays/prod --resource Deployment/api -- set-string-path apps/v1/Deployment metadata.name " + c.deployment,
				"--space api-live --toolchain Kubernetes/YAML --protect --change-desc api's live, from overlays/prod --resource Service/api -- set-string-path v1/Service metadata.name " + c.deployment,
			} {
				if !strings.Contains(calls, want) {
					t.Errorf("adopt did not ask for %q:\n%s", want, calls)
				}
			}
			// Once Deployment/api is renamed, nothing more is set on it by its old name.
			if i := strings.Index(calls, "--resource Deployment/api -- set-string-path apps/v1/Deployment metadata.name"); i >= 0 && strings.Contains(calls[i+1:], "--resource Deployment/api ") {
				t.Errorf("a field was set on Deployment/api after it was renamed:\n%s", calls)
			}
			if !strings.Contains(said, "ConfigHub now keeps api's configuration, as kustomize renders it from ") || !strings.Contains(said, "metadata.name="+c.config) {
				t.Errorf("adopt does not say what live holds as its own:\n%s", said)
			}
		})
	}
}

// The read-back is the judge of a renamed copy too: a live copy that kept the
// base's names, as it would if a name were set and did not take, is not
// adopted, and what was made is removed.
func TestAdoptReadsARenamedCopyBack(t *testing.T) {
	needsRenderer(t)
	dir := renamingInput(t, "namePrefix", "production-")
	prod := rendered(t, filepath.Join(dir, "overlays/prod"))
	wrong := strings.ReplaceAll(prod, "name: production-api-config", "name: api-config")
	if wrong == prod {
		t.Fatal("the prod overlay no longer renders production-api-config")
	}
	copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": wrong}
	cub, log := hubStandIn(t, "api", copies)
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
	if err == nil {
		t.Fatalf("a live copy that kept the base's name was adopted:\n%s", said)
	}
	for _, want := range []string{"api-live did not come to hold what overlays/prod renders", "What it had made in the hub was removed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q:\n%v", want, err)
		}
	}
	if calls := strings.Join(hubWrites(t, log), "\n"); !strings.Contains(calls, "space delete --recursive --detach api-live") {
		t.Errorf("what adopt made was not removed:\n%s", calls)
	}
}

// An upload of an app whose overlay renames every resource: a change to the
// base reaches staging on the resource by the name staging holds it under,
// and the names, kept by the overlay, are not proposed again.
func TestAKustomizeUploadFollowsARenamedCopy(t *testing.T) {
	needsRenderer(t)
	files := plainKustomizeApp()
	files["overlays/staging/kustomization.yaml"] += "namePrefix: staging-\n"
	repo := filepath.Join(t.TempDir(), "api")
	writeInput(t, repo, kustomizeInput{Files: files})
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
	// The base changes its replicas.
	p := filepath.Join(repo, "base/deployment.yaml")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), "replicas: 2", "replicas: 4", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, err = readKustomize(repo, false); err != nil {
		t.Fatal(err)
	}
	names := copyNames(k, held)
	plan, _ := planKustomize("api", k, note, true, held, []string{"api-staging"})
	if len(plan.refused) > 0 || len(plan.own["staging"]) > 0 {
		t.Fatalf("refused %v, staging's own proposed again %+v", plan.refused, plan.own["staging"])
	}
	if len(plan.takes["api-staging"]) != 1 {
		t.Fatalf("staging takes %+v, keeps %v", plan.takes["api-staging"], plan.keeps["api-staging"])
	}
	args := strings.Join(setArgsIn(names["staging"], "api", "staging", "why", plan.takes["api-staging"][0].field), " ")
	if !strings.Contains(args, "--resource Deployment/staging-api -- set-int-path apps/v1/Deployment spec.replicas 4") {
		t.Errorf("the base's change is set in staging as %s", args)
	}
}

// The overlay's namePrefix itself changes: the copy holds its resources under
// the old names, which the note of the last upload keeps, and each is renamed
// on the resource by the name the copy holds it under.
func TestAKustomizeUploadRenamesACopyAgainWhenItsPrefixChanges(t *testing.T) {
	needsRenderer(t)
	files := plainKustomizeApp()
	files["overlays/staging/kustomization.yaml"] += "namePrefix: staging-\n"
	repo := filepath.Join(t.TempDir(), "api")
	writeInput(t, repo, kustomizeInput{Files: files})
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
	p := filepath.Join(repo, "overlays/staging/kustomization.yaml")
	if err := os.WriteFile(p, []byte(strings.Replace(files["overlays/staging/kustomization.yaml"], "staging-", "stg-", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, err = readKustomize(repo, false); err != nil {
		t.Fatal(err)
	}
	names := copyNames(k, held)
	namesFromNote(note.Last, held, names)
	plan, _ := planKustomize("api", k, note, true, held, []string{"api-staging"})
	if len(plan.refused) > 0 || len(plan.base) > 0 {
		t.Fatalf("refused %v, base %+v", plan.refused, plan.base)
	}
	var got []string
	for _, ch := range plan.own["staging"] {
		args := setArgsIn(names["staging"], "api", "staging", "why", ch.field)
		resource := ""
		for i, a := range args {
			if a == "--resource" {
				resource = args[i+1]
			}
		}
		got = append(got, resource+" "+ch.field.Path+"="+ch.to)
	}
	want := []string{
		"ConfigMap/staging-api-config metadata.name=stg-api-config",
		"Deployment/staging-api metadata.name=stg-api",
		"Deployment/stg-api spec.template.spec.containers.0.envFrom.0.configMapRef.name=stg-api-config",
		"Service/staging-api metadata.name=stg-api",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("staging is renamed as\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// The way back for a copy whose overlay renames every resource: the hub's
// live copy, with a value changed there, is written back as patches to the
// prod overlay that rebuild to exactly what the hub holds.
func TestTheWayBackRebuildsARenamedCopy(t *testing.T) {
	needsRenderer(t)
	for _, field := range []string{"namePrefix: production-", "nameSuffix: -production"} {
		t.Run(strings.Split(field, ":")[0], func(t *testing.T) {
			files := plainKustomizeApp()
			files[prodKustomization] += field + "\n"
			repo := filepath.Join(t.TempDir(), "api")
			writeInput(t, repo, kustomizeInput{Files: files})
			git1(t, repo, "init", "-q", "-b", "main")
			git1(t, repo, "add", ".")
			git1(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "renamed")
			docs, err := renderedKustomize(repo, filepath.Join(repo, "overlays/prod"))
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range docs {
				if str(d, "kind") == "Deployment" {
					d["spec"].(map[string]any)["replicas"] = 5
				}
			}
			out := filepath.Join(t.TempDir(), "app.yaml")
			if err := os.WriteFile(out, marshalDocs(docs), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := returnKustomize(repo, deployRecord{GitPath: "overlays/prod", Kustomize: true}, []string{out}, []byte("Five replicas\n"), false); err != nil {
				t.Fatalf("the way back refused a renamed copy: %v", err)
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
		})
	}
}
