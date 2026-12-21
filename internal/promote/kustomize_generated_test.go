package promote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// The orders service with its settings in a generated ConfigMap: the base
// generates it, staging merges its own log level into it, and production
// takes it as it is. Kustomize names each rendering by the hash of its
// contents, so the same ConfigMap has one name in the base and another in
// staging.
func generatedFixture() map[string]string {
	files := map[string]string{}
	for p, v := range kustomizeFixture {
		files[p] = v
	}
	delete(files, "base/configmap.yaml")
	delete(files, "overlays/staging/configmap.yaml")
	delete(files, "overlays/prod/configmap.yaml")
	delete(files, "overlays/prod/deployment.yaml")
	files["base/kustomization.yaml"] = "resources: [deployment.yaml, service.yaml]\nconfigMapGenerator:\n- name: orders-config\n  literals: [LOG_LEVEL=info]\n"
	files["overlays/staging/kustomization.yaml"] = "namespace: orders-staging\nresources: [../../base]\nconfigMapGenerator:\n- name: orders-config\n  behavior: merge\n  literals: [LOG_LEVEL=debug]\n"
	files["overlays/prod/kustomization.yaml"] = "namespace: orders\nresources: [../../base]\n"
	return files
}

func generatedName(t *testing.T, repo, folder string) string {
	t.Helper()
	docs, err := renderedKustomize(repo, filepath.Join(repo, folder))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if kind, name := kindName(d); kind == "ConfigMap" {
			return name
		}
	}
	t.Fatalf("%s renders no ConfigMap", folder)
	return ""
}

// A copy holds a generated ConfigMap under the name its own overlay renders,
// which is not the base's. An upload that changes the overlay's literal sets
// the new value, and then the new name, on the resource as the copy names it
// today; a second upload of the same files proposes nothing.
func TestAKustomizeUploadSetsAGeneratedConfigMapByTheCopysName(t *testing.T) {
	if _, err := exec.LookPath("kubectl"); err != nil {
		t.Skip("kubectl renders the fixture")
	}
	repo := writeKustomizeFixture(t, generatedFixture())
	baseName, was := generatedName(t, repo, "base"), generatedName(t, repo, "overlays/staging")
	if baseName == was {
		t.Fatal("the fixture's staging overlay renders the base's name")
	}
	// What the hub holds after adopt: each copy as its overlay rendered it.
	held := map[string]map[string]ownField{}
	for copy, folder := range map[string]string{"base": "base", "staging": "overlays/staging", "live": "overlays/prod"} {
		docs, err := renderedKustomize(repo, filepath.Join(repo, folder))
		if err != nil {
			t.Fatal(err)
		}
		held[copy] = manifestFields(docs)
	}
	overlay := filepath.Join(repo, "overlays/staging/kustomization.yaml")
	b, _ := os.ReadFile(overlay)
	if err := os.WriteFile(overlay, []byte(strings.Replace(string(b), "LOG_LEVEL=debug", "LOG_LEVEL=trace", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	now := generatedName(t, repo, "overlays/staging")
	k, err := readKustomize(repo, false)
	if err != nil {
		t.Fatal(err)
	}
	names := copyNames(k, held)
	plan, _ := planKustomize("orders", k, journal.AdoptedNote{}, false, held, []string{"orders-staging"})
	if len(plan.refused) > 0 || len(plan.base) > 0 {
		t.Fatalf("refused %v, base %+v", plan.refused, plan.base)
	}
	var got []string
	for _, ch := range plan.own["staging"] {
		args := setArgsIn(names["staging"], "orders", "staging", "why", ch.field)
		resource := ""
		for i, a := range args {
			if a == "--resource" {
				resource = args[i+1]
			}
		}
		got = append(got, resource+" "+ch.field.Path+"="+ch.to)
	}
	want := []string{
		"ConfigMap/" + was + " data.LOG_LEVEL=trace",
		"ConfigMap/" + was + " metadata.name=" + now,
		"Deployment/orders spec.template.spec.containers.0.envFrom.0.configMapRef.name=" + now,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("staging's own is set as\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if len(plan.own["live"]) != 0 {
		t.Errorf("live's own %+v", plan.own["live"])
	}
	// Once the name is set, the resource is found by it.
	if args := strings.Join(setArgsIn(names["staging"], "orders", "staging", "why", plan.own["staging"][0].field), " "); !strings.Contains(args, "--resource ConfigMap/"+now) {
		t.Errorf("after the rename, set as %s", args)
	}

	// The hub now holds what the overlay renders: nothing is left to propose.
	docs, err := renderedKustomize(repo, filepath.Join(repo, "overlays/staging"))
	if err != nil {
		t.Fatal(err)
	}
	held["staging"] = manifestFields(docs)
	copyNames(k, held)
	if plan, _ = planKustomize("orders", k, journal.AdoptedNote{}, false, held, []string{"orders-staging"}); len(plan.own["staging"]) != 0 {
		t.Errorf("a second upload proposes %+v", plan.own["staging"])
	}
}

// A literal changed in the base's own generator renames the ConfigMap every
// copy starts from. It is refused in one line that names the generator, not
// as a resource added and another taken out, and nothing else is proposed.
func TestAKustomizeUploadRefusesABaseGeneratorsNewNameByName(t *testing.T) {
	if _, err := exec.LookPath("kubectl"); err != nil {
		t.Skip("kubectl renders the fixture")
	}
	repo := writeKustomizeFixture(t, generatedFixture())
	was := generatedName(t, repo, "base")
	held := map[string]map[string]ownField{}
	for copy, folder := range map[string]string{"base": "base", "staging": "overlays/staging", "live": "overlays/prod"} {
		docs, err := renderedKustomize(repo, filepath.Join(repo, folder))
		if err != nil {
			t.Fatal(err)
		}
		held[copy] = manifestFields(docs)
	}
	generator := filepath.Join(repo, "base/kustomization.yaml")
	b, _ := os.ReadFile(generator)
	if err := os.WriteFile(generator, []byte(strings.Replace(string(b), "LOG_LEVEL=info", "LOG_LEVEL=error", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	now := generatedName(t, repo, "base")
	k, err := readKustomize(repo, false)
	if err != nil {
		t.Fatal(err)
	}
	copyNames(k, held)
	plan, _ := planKustomize("orders", k, journal.AdoptedNote{}, false, held, []string{"orders-staging"})
	if len(plan.refused) != 1 || !strings.HasPrefix(plan.refused[0], "ConfigMap/"+was+" (configMapGenerator orders-config in base now renders it as "+now) {
		t.Fatalf("refused %q", plan.refused)
	}
}

// Against the released, unchanged ConfigHub server, in a hub of its own: a
// literal a staging overlay merges into a generated ConfigMap changes, and
// the upload leaves staging holding what the overlay renders, under its new
// name, with production as it was. Then a literal of the base's own generator
// changes, which renames the ConfigMap every copy starts from: that is
// refused by name, and nothing is changed.
func TestUploadOfAGeneratedConfigMapAgainstReleasedServer(t *testing.T) {
	pkg := os.Getenv("PRD_LIVE_PACKAGE")
	if pkg == "" {
		t.Skip("set PRD_LIVE_PACKAGE for the isolated native-server probe")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	work, err := os.MkdirTemp(home, ".confighub-prd-wp1-generated-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", filepath.Join(work, "config"))
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("PATH", filepath.Join(pkg, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	cub := filepath.Join(pkg, "bin/cub")
	if b, e := exec.Command(filepath.Join(pkg, "bin/confighub-mini-app"), "mini", "install-plugin", os.Getenv("CUB_CONFIG")).CombinedOutput(); e != nil {
		t.Fatalf("fixture plugin setup: %v %s", e, b)
	}
	run := func(args ...string) []byte {
		t.Helper()
		b, e := exec.Command(cub, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("cub %v: %v\n%s", args, e, b)
		}
		return b
	}
	t.Cleanup(func() {
		if b, e := exec.Command(cub, "mini", "uninstall", "--name", "wp1-generated", "--delete-data").CombinedOutput(); e != nil {
			t.Errorf("own hub cleanup: %v %s; retained %s", e, b, work)
			return
		}
		os.RemoveAll(work)
	})
	run("mini", "install", "--name", "wp1-generated")
	context, err := os.ReadFile(filepath.Join(work, "config", "servers", "wp1-generated", "owner-context"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONTEXT", strings.TrimSpace(string(context)))
	repo := writeKustomizeFixture(t, generatedFixture())
	if err := Adopt(cub, []string{repo, "--name", "orders"}); err != nil {
		t.Fatal(err)
	}
	holds := func(copy, folder string) error {
		t.Helper()
		got, err := documents(run("unit", "data", "--space", "orders-"+copy, "app"))
		if err != nil {
			t.Fatal(err)
		}
		want, err := renderedKustomize(repo, filepath.Join(repo, folder))
		if err != nil {
			t.Fatal(err)
		}
		a, err := configurationMap(want)
		if err != nil {
			t.Fatal(err)
		}
		b, err := configurationMap(got)
		if err != nil {
			t.Fatal(err)
		}
		return sameConfiguration(a, b)
	}
	edit := func(file, old, new string) {
		t.Helper()
		p := filepath.Join(repo, file)
		b, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(b), old) {
			t.Fatalf("%s does not hold %q: %v", file, old, err)
		}
		if err := os.WriteFile(p, []byte(strings.Replace(string(b), old, new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := holds("staging", "overlays/staging"); err != nil {
		t.Fatalf("after adopt: %v", err)
	}
	liveBefore := string(run("unit", "data", "--space", "orders-live", "app"))

	edit("overlays/staging/kustomization.yaml", "LOG_LEVEL=debug", "LOG_LEVEL=trace")
	if err := Upload(cub, []string{repo, "--component", "orders", "--change-desc", "Trace logging on staging while the timeout is looked into"}); err != nil {
		t.Fatalf("upload of a literal changed in the staging overlay: %v", err)
	}
	if err := holds("staging", "overlays/staging"); err != nil {
		t.Fatalf("staging does not hold what its overlay renders: %v", err)
	}
	if got := string(run("unit", "data", "--space", "orders-live", "app")); got != liveBefore {
		t.Fatal("a staging literal changed production")
	}
	// A literal changed a second time, from a hub that now holds the renamed
	// ConfigMap, and with the note the first upload wrote.
	edit("overlays/staging/kustomization.yaml", "LOG_LEVEL=trace", "LOG_LEVEL=warn")
	if err := Upload(cub, []string{repo, "--component", "orders", "--change-desc", "Back to warnings on staging"}); err != nil {
		t.Fatalf("second upload: %v", err)
	}
	if err := holds("staging", "overlays/staging"); err != nil {
		t.Fatalf("after the second upload: %v", err)
	}

	// The base's own generator: its ConfigMap's name is the one every copy
	// starts from, and a new name is a resource the base gains and one it
	// loses. Refused, naming the generator; the hub is left as it was.
	stagingBefore := string(run("unit", "data", "--space", "orders-staging", "app"))
	baseBefore := string(run("unit", "data", "--space", "orders-base", "app"))
	edit("base/kustomization.yaml", "LOG_LEVEL=info", "LOG_LEVEL=error")
	err = Upload(cub, []string{repo, "--component", "orders", "--change-desc", "Errors only"})
	if err == nil || !strings.Contains(err.Error(), "nothing was proposed") || !strings.Contains(err.Error(), "configMapGenerator orders-config") {
		t.Fatalf("a literal changed in the base's generator: %v", err)
	}
	if string(run("unit", "data", "--space", "orders-base", "app")) != baseBefore || string(run("unit", "data", "--space", "orders-staging", "app")) != stagingBefore || string(run("unit", "data", "--space", "orders-live", "app")) != liveBefore {
		t.Fatal("a refused upload changed the hub")
	}
}
