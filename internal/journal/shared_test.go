package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// reached says a turn's line is the one about a file several environments read.
func reached(said string) bool { return strings.Contains(said, " would change ") }

func writeFiles(t *testing.T, project string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		path := filepath.Join(project, name)
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// An agent lowers a value in the tfvars file both environments read: the
// person is told it reaches staging and prod, and which file would change
// staging alone. In the first week, with no hub, since it offers nothing. An
// edit to staging's own file says nothing, nor does a second edit to the
// shared file in the same week, nor any with CUB_MINI_TIPS=0.
func TestLineWhenATfvarsFileSeveralEnvironmentsReadChanges(t *testing.T) {
	noor := map[string]string{
		"README.md": "# api infrastructure\n\nBoth environments read common.tfvars first, then their own file:\n\n" +
			"    terraform apply -var-file=common.tfvars -var-file=staging.tfvars\n    terraform apply -var-file=common.tfvars -var-file=prod.tfvars\n",
		"common.tfvars":  "cpu = 512\nmemory_mb = 2048\nlog_retention_days = 14\n",
		"staging.tfvars": "env = \"staging\"\ndesired_count = 1\n",
		"prod.tfvars":    "env = \"prod\"\ndesired_count = 3\n",
		"variables.tf":   "variable \"env\" {}\nvariable \"memory_mb\" {}\n",
	}
	lower := map[string][2]string{"common.tfvars": {noor["common.tfvars"], "cpu = 512\nmemory_mb = 1024\nlog_retention_days = 14\n"}}

	project, _ := setupTipTest(t)
	writeFiles(t, project, noor)
	said := tipTurn(t, project, "one", lower)
	want := "ConfigHub plugin: memory_mb 2048 → 1024 in common.tfvars reaches staging and prod. staging.tfvars would change staging only."
	if said != want {
		t.Errorf("got  %q\nwant %q", said, want)
	}
	if again := tipTurn(t, project, "two", map[string][2]string{"common.tfvars": {lower["common.tfvars"][1], "cpu = 256\nmemory_mb = 1024\nlog_retention_days = 14\n"}}); reached(again) {
		t.Errorf("said again for the same file within the week: %q", again)
	}

	project, _ = setupTipTest(t)
	writeFiles(t, project, noor)
	if said := tipTurn(t, project, "three", map[string][2]string{"staging.tfvars": {noor["staging.tfvars"], "env = \"staging\"\ndesired_count = 2\n"}}); reached(said) {
		t.Errorf("said for a file one environment reads: %q", said)
	}

	project, _ = setupTipTest(t)
	writeFiles(t, project, noor)
	if said := tipTurnSaying(t, project, "five", lower, "I lowered memory_mb in common.tfvars, which both environments read; to change staging only, set it in staging.tfvars instead."); reached(said) {
		t.Errorf("said when the agent had already named the file that would change one environment: %q", said)
	}

	project, _ = setupTipTest(t)
	writeFiles(t, project, noor)
	t.Setenv("CUB_MINI_TIPS", "0")
	if said := tipTurn(t, project, "four", lower); reached(said) {
		t.Errorf("said with CUB_MINI_TIPS=0: %q", said)
	}

	// The agent changed staging's own file in the same turn: it knew which
	// file is whose, and the person is told nothing.
	project, _ = setupTipTest(t)
	writeFiles(t, project, noor)
	both := map[string][2]string{"common.tfvars": lower["common.tfvars"], "staging.tfvars": {noor["staging.tfvars"], "env = \"staging\"\ndesired_count = 2\n"}}
	if said := tipTurn(t, project, "five", both); reached(said) {
		t.Errorf("said when the environment's own file was edited too: %q", said)
	}

	// Without a README, a file named common.tfvars beside each environment's
	// own is taken to be read by each of them.
	project, _ = setupTipTest(t)
	delete(noor, "README.md")
	writeFiles(t, project, noor)
	if said := tipTurn(t, project, "six", lower); said != want {
		t.Errorf("without a README:\ngot  %q\nwant %q", said, want)
	}

	// A tfvars file alone, with no other environment beside it, is nobody's shared file.
	project, _ = setupTipTest(t)
	writeFiles(t, project, map[string]string{"common.tfvars": noor["common.tfvars"], "variables.tf": noor["variables.tf"]})
	if said := tipTurn(t, project, "seven", lower); reached(said) {
		t.Errorf("said with one tfvars file: %q", said)
	}
}

// An agent changes a Kustomize base that two overlays build on: the person is
// told it reaches both, and that the overlay's own patch would change one.
func TestLineWhenAKustomizeBaseChanges(t *testing.T) {
	deploy := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: %s\n"
	repo := map[string]string{
		"base/kustomization.yaml":             "resources: [api.yaml]\n",
		"base/api.yaml":                       strings.Replace(deploy, "%s", "2", 1),
		"overlays/staging/kustomization.yaml": "resources: [../../base]\npatches: [{path: api.yaml}]\n",
		"overlays/staging/api.yaml":           strings.Replace(deploy, "%s", "1", 1),
		"overlays/prod/kustomization.yaml":    "resources: [../../base]\n",
		"overlays/prod/ingress.yaml":          "apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata: {name: api}\n",
	}
	project, _ := setupTipTest(t)
	writeFiles(t, project, repo)
	said := tipTurn(t, project, "one", map[string][2]string{"base/api.yaml": {repo["base/api.yaml"], strings.Replace(deploy, "%s", "4", 1)}})
	want := "ConfigHub plugin: replicas 2 → 4 in base/api.yaml reaches staging and prod. overlays/staging/api.yaml would change staging only."
	if said != want {
		t.Errorf("got  %q\nwant %q", said, want)
	}
	project, _ = setupTipTest(t)
	writeFiles(t, project, repo)
	if said := tipTurn(t, project, "two", map[string][2]string{"overlays/staging/api.yaml": {repo["overlays/staging/api.yaml"], strings.Replace(deploy, "%s", "3", 1)}}); reached(said) {
		t.Errorf("said for an overlay's own file: %q", said)
	}
	// An overlay with no patch of its own is pointed at its kustomization.
	project, _ = setupTipTest(t)
	delete(repo, "overlays/staging/api.yaml")
	repo["overlays/staging/kustomization.yaml"] = "resources: [../../base]\n"
	writeFiles(t, project, repo)
	if said := tipTurn(t, project, "three", map[string][2]string{"base/api.yaml": {repo["base/api.yaml"], strings.Replace(deploy, "%s", "4", 1)}}); !strings.HasSuffix(said, " overlays/staging/kustomization.yaml would change staging only.") {
		t.Errorf("without a patch file: %q", said)
	}
}

// An agent changes a chart's values.yaml that two Argo CD Applications
// release: the person is told it reaches both, and which values file one
// of them alone reads.
func TestLineWhenASharedHelmValuesFileChanges(t *testing.T) {
	app := func(name, env string) string {
		return "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata: {name: " + name + ", namespace: argocd}\nspec:\n" +
			"  destination: {server: https://kubernetes.default.svc, namespace: " + env + "}\n" +
			"  source:\n    repoURL: https://github.com/shop/infra\n    path: charts/api\n    helm:\n      valueFiles: [values.yaml, values-" + env + ".yaml]\n"
	}
	repo := map[string]string{
		"charts/api/Chart.yaml":          "apiVersion: v2\nname: api\nversion: 1.0.0\n",
		"charts/api/values.yaml":         "replicas: 2\nmemory: 256Mi\n",
		"charts/api/values-staging.yaml": "replicas: 1\n",
		"charts/api/values-prod.yaml":    "replicas: 3\n",
		"apps/api-staging.yaml":          app("api-staging", "staging"),
		"apps/api-prod.yaml":             app("api-prod", "prod"),
	}
	project, _ := setupTipTest(t)
	writeFiles(t, project, repo)
	said := tipTurn(t, project, "one", map[string][2]string{"charts/api/values.yaml": {repo["charts/api/values.yaml"], "replicas: 2\nmemory: 512Mi\n"}})
	want := "ConfigHub plugin: memory 256Mi → 512Mi in charts/api/values.yaml reaches api-staging and api-prod. charts/api/values-staging.yaml would change api-staging only."
	if said != want {
		t.Errorf("got  %q\nwant %q", said, want)
	}
	project, _ = setupTipTest(t)
	writeFiles(t, project, repo)
	if said := tipTurn(t, project, "two", map[string][2]string{"charts/api/values-prod.yaml": {repo["charts/api/values-prod.yaml"], "replicas: 4\n"}}); reached(said) {
		t.Errorf("said for one release's own values file: %q", said)
	}
}

func TestWhichEnvironmentsReadAFile(t *testing.T) {
	project := t.TempDir()
	writeFiles(t, project, map[string]string{
		"infra/README.md":         "Run:\n\n    terraform apply -var-file=shared.tfvars -var-file=envs/dev.tfvars\n    terraform apply -var-file shared.tfvars -var-file envs/live.tfvars\n",
		"infra/shared.tfvars":     "a = 1\n",
		"infra/envs/dev.tfvars":   "b = 1\n",
		"infra/envs/live.tfvars":  "b = 2\n",
		"infra/variables.tf":      "",
		"auto/terraform.tfvars":   "a = 1\n",
		"auto/region.auto.tfvars": "r = eu\n",
		"auto/staging.tfvars":     "b = 1\n",
		"auto/prod.tfvars":        "b = 2\n",
		"auto/main.tf":            "",
	})
	for file, want := range map[string]string{
		"infra/shared.tfvars":     "dev infra/envs/dev.tfvars, live infra/envs/live.tfvars",
		"infra/envs/dev.tfvars":   "",
		"auto/terraform.tfvars":   "staging auto/staging.tfvars, prod auto/prod.tfvars",
		"auto/region.auto.tfvars": "staging auto/staging.tfvars, prod auto/prod.tfvars",
		"auto/prod.tfvars":        "",
	} {
		var got []string
		for _, r := range environmentsReading(project, file) {
			got = append(got, r.env+" "+r.own)
		}
		if g := strings.Join(got, ", "); g != want {
			t.Errorf("%s: got %q, want %q", file, g, want)
		}
	}
}
