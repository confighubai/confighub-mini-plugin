package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// valuesInput is an app whose prod overlay sets a fraction, changes a value's
// type and changes an element of a list of plain values.
func valuesInput(t *testing.T) string {
	t.Helper()
	files := plainKustomizeApp()
	files["base/deployment.yaml"] += "        args: [\"-text=base\", --verbose]\n"
	files[prodKustomization] += "patches:\n- path: patch.yaml\n- target: {kind: Deployment, name: api}\n  patch: |-\n    - {op: replace, path: /spec/template/spec/containers/0/args/0, value: \"-text=production\"}\n"
	files["overlays/prod/patch.yaml"] = "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  template:\n    spec:\n      containers:\n      - name: api\n        resources: {limits: {cpu: 0.5}}\n---\napiVersion: v1\nkind: Service\nmetadata: {name: api}\nspec:\n  ports:\n  - port: 80\n    targetPort: \"8080\"\n"
	dir := filepath.Join(t.TempDir(), "api")
	writeInput(t, dir, kustomizeInput{Files: files})
	return dir
}

// What the typed path functions do not write exactly is set with set-path,
// as the document it is rendered as: a fraction, which set-string-path would
// store as text; a value of another type than the base's, which the typed
// functions refuse; and an element of a list of plain values, which
// set-string-path leaves as it was.
func TestAdoptSetsWithSetPathWhatTheTypedFunctionsMiss(t *testing.T) {
	needsRenderer(t)
	dir := valuesInput(t)
	copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": rendered(t, filepath.Join(dir, "overlays/prod"))}
	cub, log := hubStandIn(t, "api", copies)
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
	if err != nil {
		t.Fatalf("refused: %v\n%s", err, said)
	}
	calls := strings.Join(hubWrites(t, log), "\n")
	for _, want := range []string{
		"--resource Deployment/api -- set-path spec.template.spec.containers.0.resources.limits.cpu 0.5",
		"--resource Service/api -- set-path spec.ports.0.targetPort \"8080\"",
		"--resource Deployment/api -- set-path spec.template.spec.containers.0.args.0 \"-text=production\"",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("adopt did not ask for %q:\n%s", want, calls)
		}
	}
}

// The read-back judges these too: a live copy that holds the fraction as the
// text "0.5", as set-string-path would leave it, is not adopted.
func TestAdoptReadsBackAFractionHeldAsText(t *testing.T) {
	needsRenderer(t)
	dir := valuesInput(t)
	prod := rendered(t, filepath.Join(dir, "overlays/prod"))
	wrong := strings.Replace(prod, "cpu: 0.5", "cpu: \"0.5\"", 1)
	if wrong == prod {
		t.Fatal("the prod overlay no longer renders cpu: 0.5")
	}
	cub, _ := hubStandIn(t, "api", map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging")), "live": wrong})
	var err error
	said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
	if err == nil {
		t.Fatalf("a live copy holding the fraction as text was adopted:\n%s", said)
	}
	if !strings.Contains(err.Error(), `spec.template.spec.containers.0.resources.limits.cpu is rendered as 0.5, and the copy has "0.5"`) {
		t.Errorf("the refusal does not name the fraction:\n%v", err)
	}
}

// The way back writes such values as they are: a fraction, a value of another
// type and an element of a list of plain values, changed in the hub, rebuild
// from the prod overlay's patches to what the hub holds.
func TestTheWayBackRebuildsValuesSetWithSetPath(t *testing.T) {
	needsRenderer(t)
	repo := valuesInput(t)
	git1(t, repo, "init", "-q", "-b", "main")
	git1(t, repo, "add", ".")
	git1(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "values")
	text := rendered(t, filepath.Join(repo, "overlays/prod"))
	for _, r := range [][2]string{{"cpu: 0.5", "cpu: 0.25"}, {"-text=production", "-text=sale"}, {"targetPort: \"8080\"", "targetPort: \"8081\""}} {
		if !strings.Contains(text, r[0]) {
			t.Fatalf("the prod overlay no longer renders %s", r[0])
		}
		text = strings.Replace(text, r[0], r[1], 1)
	}
	docs, err := documents([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(out, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := returnKustomize(repo, deployRecord{GitPath: "overlays/prod", Kustomize: true}, []string{out}, []byte("A sale\n"), false); err != nil {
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
