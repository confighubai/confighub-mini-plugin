package journal

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The inventory of ApplicationSets, in small repositories shaped like a
// platform team's: a catalog of charts, one ApplicationSet each, and value
// files kept for each cluster. Each case is checked as it is, then with the
// fault planted that takes out what makes it right: it must then fail, so
// that the check is seen to depend on that part of the reading.
func TestInventoryOfApplicationSets(t *testing.T) {
	const origin = "https://github.com/acme/platform-gitops.git"
	appSet := func(name, generators, template string) string {
		return "apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nmetadata: {name: " + name + ", namespace: argocd}\nspec:\n  generators:\n" +
			generators + "  template:\n    metadata: {name: '{{name}}-" + name + "'}\n    spec:\n      project: default\n" + template +
			"      destination: {name: '{{name}}', namespace: " + name + "}\n"
	}
	clusters := func(label string) string {
		return "    - clusters:\n        selector:\n          matchLabels: {" + label + "}\n"
	}
	chart := func(name string) string { return "apiVersion: v2\nname: " + name + "\nversion: 0.1.0\n" }
	cm := func(name string) string { return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + "}\n" }

	cases := []struct {
		name   string
		files  map[string]string
		checks map[string]string // folder -> how the line under it must start
		output []string          // what else the output must hold
		differ string            // the table of values that differ, as a pattern
		faults []string          // each must make the case fail
	}{
		{
			name: "single source, for clusters with a label",
			files: map[string]string{
				"catalog/ingress/Chart.yaml": chart("ingress"),
				"appsets/ingress.yaml": appSet("ingress", clusters("tier: platform"),
					"      source: {repoURL: 'git@github.com:acme/platform-gitops.git', path: catalog/ingress, targetRevision: main}\n"),
			},
			checks: map[string]string{
				"catalog/ingress": "deployed by: Argo CD ApplicationSet argocd/ingress (appsets/ingress.yaml), for each cluster labeled tier=platform",
			},
			output: []string{"ApplicationSet argocd/ingress: one Application for each cluster labeled tier=platform (appsets/ingress.yaml)\n      deploys catalog/ingress in this repository, at main"},
			faults: []string{"no-source", "no-generator"},
		},
		{
			name: "several sources, with value files for each cluster through a ref",
			files: map[string]string{
				"catalog/monitoring/Chart.yaml":  chart("monitoring"),
				"catalog/monitoring/values.yaml": "retention: 1d\n",
				"appsets/monitoring.yaml": appSet("monitoring", clusters("monitoring: enabled"),
					"      sources:\n      - {ref: values, repoURL: '"+origin+"', targetRevision: main}\n"+
						"      - repoURL: '"+origin+"'\n        path: catalog/monitoring\n        targetRevision: main\n"+
						"        helm:\n          valueFiles:\n          - values.yaml\n          - $values/clusters/{{name}}/monitoring/values.yaml\n"),
				"clusters/eu-west/monitoring/values.yaml": "retention: 7d\nreplicas: 2\n",
				"clusters/us-east/monitoring/values.yaml": "retention: 30d\nreplicas: 2\n",
			},
			checks: map[string]string{
				"catalog/monitoring":          "deployed by: Argo CD ApplicationSet argocd/monitoring (appsets/monitoring.yaml), for each cluster labeled monitoring=enabled",
				"clusters/eu-west/monitoring": "read as Helm values by: Argo CD ApplicationSet argocd/monitoring (appsets/monitoring.yaml), where {{name}} is eu-west",
				"clusters/us-east/monitoring": "read as Helm values by: Argo CD ApplicationSet argocd/monitoring (appsets/monitoring.yaml), where {{name}} is us-east",
			},
			output: []string{
				"with values from clusters/{{name}}/monitoring/values.yaml, kept here for eu-west, us-east",
				"clusters/{{name}}/monitoring/values.yaml, read by ApplicationSet argocd/monitoring:\n",
			},
			differ: `eu-west\s+us-east\n\s+retention\s+7d\s+30d\n`,
			faults: []string{"no-sources", "no-ref"},
		},
		{
			name: "a list generator, filled in for each entry",
			files: map[string]string{
				"appsets/api.yaml": appSet("api", "    - list:\n        elements:\n        - {name: prod-eu, env: prod}\n",
					"      source: {repoURL: '"+origin+"', path: 'apps/api/{{env}}', targetRevision: main}\n"),
				"apps/api/prod/config.yaml":    cm("api"),
				"apps/api/staging/config.yaml": cm("api"),
			},
			checks: map[string]string{
				"apps/api/prod":    "deployed by: Argo CD ApplicationSet argocd/api (appsets/api.yaml), for each entry of its list: prod-eu",
				"apps/api/staging": "deployed by: nothing in this repository",
			},
			faults: []string{"no-list"},
		},
		{
			name: "a Git files generator, filled in from each file",
			files: map[string]string{
				"appsets/web.yaml": appSet("web", "    - git:\n        repoURL: '"+origin+"'\n        revision: main\n        files:\n        - path: 'targets/*/target.yaml'\n",
					"      source: {repoURL: '"+origin+"', path: 'apps/web/{{region}}', targetRevision: main}\n"),
				"targets/one/target.yaml": "name: one\nregion: eu\n",
				"apps/web/eu/config.yaml": cm("web"),
				"apps/web/us/config.yaml": cm("web"),
			},
			checks: map[string]string{
				"apps/web/eu": "deployed by: Argo CD ApplicationSet argocd/web (appsets/web.yaml), for each file matching targets/*/target.yaml at main",
				"apps/web/us": "deployed by: nothing in this repository",
			},
			faults: []string{"no-files"},
		},
		{
			name: "a path in another repository",
			files: map[string]string{
				"catalog/ingress/Chart.yaml": chart("ingress"),
				"appsets/ingress.yaml": appSet("ingress", clusters("tier: platform"),
					"      source: {repoURL: 'https://github.com/acme/charts.git', path: catalog/ingress}\n"),
			},
			checks: map[string]string{"catalog/ingress": "deployed by: nothing in this repository"},
			output: []string{"deploys catalog/ingress in https://github.com/acme/charts.git, another repository, so nothing of this one"},
			faults: []string{"any-repo"},
		},
		{
			name: "templated paths the files cannot fill in",
			files: map[string]string{
				"appsets/regional.yaml": appSet("regional", clusters("regional: 'yes'"),
					"      source: {repoURL: '"+origin+"', path: 'apps/{{metadata.labels.region}}/api'}\n"),
				"appsets/anything.yaml": appSet("anything", clusters("jobs: 'on'"),
					"      source: {repoURL: '"+origin+"', path: '{{metadata.annotations.jobs-path}}'}\n"),
				"apps/eu/api/config.yaml": cm("api"),
				"k8s/jobs/config.yaml":    cm("jobs"),
			},
			checks: map[string]string{
				"apps/eu/api": "perhaps deployed by: Argo CD ApplicationSet argocd/regional (appsets/regional.yaml), whose path apps/{{metadata.labels.region}}/api Argo CD fills in when it runs",
				"k8s/jobs":    "not known: nothing else in this repository deploys it, but it may be deployed by Argo CD ApplicationSet argocd/anything (appsets/anything.yaml), whose path {{metadata.annotations.jobs-path}} is made only when Argo CD runs it",
			},
			output: []string{"deploys {{metadata.annotations.jobs-path}}: the path is made when Argo CD runs it, and the files do not say what it is"},
			faults: []string{"no-glob", "unknown-is-nothing"},
		},
		{
			name: "an Application's value files through a ref",
			files: map[string]string{
				"argocd/shop.yaml": "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata: {name: shop, namespace: argocd}\nspec:\n  sources:\n" +
					"  - {ref: values, repoURL: '" + origin + "'}\n  - repoURL: https://charts.example.com\n    chart: shop\n    targetRevision: 1.2.0\n" +
					"    helm:\n      valueFiles: [$values/envs/prod/shop.yaml]\n  destination: {name: prod}\n",
				"envs/prod/shop.yaml": "replicas: 3\n",
			},
			checks: map[string]string{"envs/prod": "read as Helm values by: Argo CD Application argocd/shop (argocd/shop.yaml)"},
			faults: []string{"no-ref"},
		},
		{
			name: "a library chart the others are built with",
			files: map[string]string{
				"catalog/lib/Chart.yaml": "apiVersion: v2\nname: lib\ntype: library\nversion: 0.0.1\n",
				"catalog/app/Chart.yaml": "apiVersion: v2\nname: app\nversion: 0.1.0\ndependencies:\n- {name: lib, repository: 'file://../lib', version: 0.0.1}\n",
			},
			checks: map[string]string{"catalog/lib": "a library chart: Helm builds it into app, the one chart here that depends on it, and never deploys it alone"},
			faults: []string{"no-library"},
		},
	}

	run := func(root string) string {
		var out bytes.Buffer
		if err := Inventory([]string{root}, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	failures := func(got string, checks map[string]string, output []string, differ string) []string {
		var bad []string
		for folder, want := range checks {
			if l := lineUnder(got, folder); !strings.HasPrefix(l, want) {
				bad = append(bad, folder+": "+l)
			}
		}
		for _, want := range output {
			if !strings.Contains(got, want) {
				bad = append(bad, "missing "+want)
			}
		}
		if differ != "" && !regexpMatch(differ, got) {
			bad = append(bad, "the values that differ not shown")
		}
		return bad
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("CUB_CONFIG", t.TempDir())
			t.Setenv("CUB_MINI_TIPS", "0")
			t.Setenv(KeepEnv, "")
			root := t.TempDir()
			for name, body := range c.files {
				p := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", origin}} {
				if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("%s", out)
				}
			}
			got := run(root)
			if bad := failures(got, c.checks, c.output, c.differ); len(bad) > 0 {
				t.Errorf("%s\n%s", strings.Join(bad, "\n"), got)
			}
			for _, fault := range c.faults {
				planted = fault
				after := run(root)
				planted = ""
				if len(failures(after, c.checks, c.output, c.differ)) == 0 {
					t.Errorf("still right with %s planted, so the check does not depend on it:\n%s", fault, after)
				}
			}
		})
	}
}

// lineUnder is the line under a folder's entry in the inventory: what it
// says deploys the folder, or "" when the folder is not listed.
func lineUnder(out, folder string) string {
	ls := strings.Split(out, "\n")
	for i, l := range ls {
		if strings.HasPrefix(strings.TrimSpace(l), folder+"/:") && i+1 < len(ls) {
			return strings.TrimSpace(ls[i+1])
		}
	}
	return ""
}
