package journal

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The inventory of a GitOps repository: each overlay and what deploys it, a
// Helm release, an Argo CD Application, a folder nothing deploys, and, where
// kubectl or kustomize can render them, the values the environments differ in.
func TestInventory(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "")
	t.Setenv(KeepEnv, "")
	root := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("apps/api/base/deployment.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n  selector: {matchLabels: {app: api}}\n  template:\n    metadata: {labels: {app: api}}\n    spec:\n      containers:\n      - {name: api, image: shop-api:1.8.2}\n")
	write("apps/api/base/kustomization.yaml", "resources:\n- deployment.yaml\n")
	write("apps/api/overlays/staging/kustomization.yaml", "resources:\n- ../../base\n")
	write("apps/api/overlays/prod/kustomization.yaml", "resources:\n- ../../base\npatches:\n- path: replicas.yaml\n")
	write("apps/api/overlays/prod/replicas.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 6\n")
	write("clusters/prod/api.yaml", "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\nmetadata: {name: api, namespace: flux-system}\nspec:\n  path: ./apps/api/overlays/prod\n  sourceRef: {kind: GitRepository, name: flux-system}\n")
	write("infra/redis/helmrelease.yaml", "apiVersion: source.toolkit.fluxcd.io/v1\nkind: HelmRepository\nmetadata: {name: bitnami, namespace: flux-system}\nspec: {url: https://charts.bitnami.com/bitnami}\n---\napiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata: {name: redis, namespace: shop}\nspec:\n  chart:\n    spec: {chart: redis, version: 18.1.0, sourceRef: {kind: HelmRepository, name: bitnami, namespace: flux-system}}\n")
	write("argocd/payments.yaml", "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata: {name: payments, namespace: argocd}\nspec:\n  source: {repoURL: https://github.com/example/shop, path: apps/payments, targetRevision: main}\n  destination: {server: https://kubernetes.default.svc, namespace: payments}\n")
	write("apps/payments/config.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: payments-config}\ndata: {CURRENCY: EUR}\n")
	write("k8s-tools/cleanup.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cleanup}\n")

	var out bytes.Buffer
	if err := Inventory([]string{root}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"apps/api/overlays/prod, built on apps/api/base",
		"deployed by: Flux Kustomization flux-system/api (clusters/prod/api.yaml)",
		"apps/api/overlays/staging, built on apps/api/base\n      deployed by: nothing in this repository",
		"shop/redis: chart redis 18.1.0 from https://charts.bitnami.com/bitnami (infra/redis/helmrelease.yaml)",
		"Application argocd/payments: apps/payments in https://github.com/example/shop at main",
		"apps/payments/: ConfigMap payments-config\n      deployed by: Argo CD Application argocd/payments",
		"k8s-tools/: ConfigMap cleanup",
		"Next: on each pull request, a GitHub Action can say what every changed value becomes on each cluster, and why, while Argo CD and Flux keep reading Git.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
	if kustomizeRenderer() != nil && !regexpMatch(`Deployment/api/spec.replicas\s+6\s+2`, got) {
		t.Errorf("the environments' difference not shown:\n%s", got)
	}
	t.Setenv("CUB_MINI_TIPS", "0")
	out.Reset()
	_ = Inventory([]string{root}, &out)
	if strings.Contains(out.String(), "GitHub Action") {
		t.Errorf("the next step's line with CUB_MINI_TIPS=0")
	}
	t.Setenv("CUB_MINI_TIPS", "")
	planted = "tip-ignores-gitops"
	defer func() { planted = "" }()
	out.Reset()
	_ = Inventory([]string{root}, &out)
	if strings.Contains(out.String(), "GitHub Action") {
		t.Errorf("with the planted fault, a Flux repository should get the local hub's line")
	}
}

func regexpMatch(pattern, s string) bool { return regexp.MustCompile(pattern).MatchString(s) }

// Layouts from the public examples of Flux and Argo CD: a Flux Kustomization
// whose source is an ArtifactGenerator's artifact, Flux's own folder, a base
// deployed through its overlays, a HelmRelease patch beside its release, an
// ApplicationSet with a Git directory generator, charts kept in the
// repository, and a file that is a template rather than YAML.
func TestInventoryOfPublicLayouts(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv(KeepEnv, "")
	root := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	release := "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata: {name: podinfo, namespace: podinfo}\n"
	write("apps/base/podinfo/kustomization.yaml", "resources:\n- release.yaml\n- repository.yaml\n")
	write("apps/base/podinfo/release.yaml", release+"spec:\n  chart:\n    spec: {chart: podinfo, sourceRef: {kind: HelmRepository, name: podinfo}}\n")
	write("apps/base/podinfo/repository.yaml", "apiVersion: source.toolkit.fluxcd.io/v1\nkind: HelmRepository\nmetadata: {name: podinfo, namespace: podinfo}\nspec: {url: https://stefanprodan.github.io/podinfo}\n")
	write("apps/staging/kustomization.yaml", "resources:\n- ../base/podinfo\npatches:\n- path: podinfo-values.yaml\n")
	write("apps/staging/podinfo-values.yaml", release+"spec:\n  values: {replicaCount: 1}\n")
	write("clusters/staging/flux-system/kustomization.yaml", "resources:\n- gotk-components.yaml\n")
	write("clusters/staging/flux-system/gotk-components.yaml", "# generated by flux bootstrap\n")
	write("clusters/staging/artifacts.yaml", "apiVersion: source.extensions.fluxcd.io/v1beta1\nkind: ArtifactGenerator\nmetadata: {name: flux-system, namespace: flux-system}\nspec:\n  artifacts:\n  - name: apps\n    copy:\n    - {from: \"@monorepo/apps/base/**\", to: \"@artifact/base/\"}\n    - {from: \"@monorepo/apps/staging/**\", to: \"@artifact/staging/\"}\n")
	write("clusters/staging/apps.yaml", "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\nmetadata: {name: apps, namespace: flux-system}\nspec:\n  path: ./staging\n  sourceRef: {kind: ExternalArtifact, name: apps}\n")
	write("applicationset/git.yaml", "apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nmetadata: {name: dirs, namespace: argocd}\nspec:\n  generators:\n  - git:\n      repoURL: https://github.com/example/apps\n      directories:\n      - path: lightweight/*\n      - {path: lightweight/skip, exclude: true}\n  template:\n    spec:\n      source: {repoURL: https://github.com/example/apps, path: '{{path}}'}\n")
	write("lightweight/app-a/cm.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n")
	write("lightweight/skip/cm.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: skipped}\n")
	write("guestbook-chart/Chart.yaml", "name: guestbook\nversion: 0.1.0\n")
	write("guestbook-chart/charts/redis/Chart.yaml", "name: redis\nversion: 1.0.0\n")
	write("hooks/job.yaml", "apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: {{ .Values.name }}\n  : broken\n")

	done := make(chan string)
	go func() {
		var out bytes.Buffer
		if err := Inventory([]string{root}, &out); err != nil {
			t.Error(err)
		}
		done <- out.String()
	}()
	var got string
	select {
	case got = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the inventory did not finish: a file that is not YAML kept it reading")
	}
	for _, want := range []string{
		"apps/staging, built on apps/base/podinfo\n      deployed by: Flux Kustomization flux-system/apps (clusters/staging/apps.yaml)",
		"clusters/staging/flux-system\n      Flux itself",
		"podinfo/podinfo: chart podinfo from https://stefanprodan.github.io/podinfo (apps/base/podinfo/release.yaml)\n      deployed through apps/staging",
		"guestbook-chart/: chart guestbook 0.1.0",
		"ApplicationSet argocd/dirs: one Application for each folder matching lightweight/*",
		"lightweight/app-a/: ConfigMap a\n      deployed by: Argo CD ApplicationSet argocd/dirs",
		"lightweight/skip/: ConfigMap skipped\n      deployed by: nothing in this repository",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"podinfo-values.yaml", "chart redis"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("%q should not be listed:\n%s", unwanted, got)
		}
	}
}

// Layouts that fooled the inventory: an Application of another repository's
// folder of the same name, an app-of-apps chart, a file taken by an overlay
// from a folder, a JSON manifest, and a dev tool's config that looks like a
// manifest.
func TestInventoryNotFooled(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv(KeepEnv, "")
	root := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	if out, err := exec.Command("git", "-C", root, "remote", "add", "origin", "https://github.com/acme/shop.git").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	app := func(name, repo string) string {
		return "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata: {name: " + name + ", namespace: argocd}\nspec:\n  source:\n    repoURL: " + repo + "\n    path: apps/" + name + "\n  destination: {server: https://kubernetes.default.svc}\n"
	}
	cm := func(name string) string { return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + "}\n" }
	write("apps/other/config.yaml", cm("other"))
	write("argocd/other.yaml", app("other", "https://github.com/acme/platform.git"))
	write("apps/api/config.yaml", cm("api"))
	write("argocd/apps/Chart.yaml", "apiVersion: v2\nname: apps\nversion: 0.1.0\n")
	write("argocd/apps/templates/api.yaml", "{{- if .Values.api }}\n"+app("api", "{{ .Values.repoURL }}")+"{{- end }}\n")
	write("argocd/apps/templates/service.yaml", "apiVersion: v1\nkind: Service\nmetadata: {name: {{ .Release.Name }}}\n")
	write("base/config.yaml", cm("base"))
	write("overlays/prod/kustomization.yaml", "resources:\n- ../../base/config.yaml\n")
	write("apps/web/deployment.json", `{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "web"}}`)
	write("apps/web/package.json", `{"name": "web"}`)
	write("skaffold.yaml", "apiVersion: skaffold/v4beta11\nkind: Config\nmetadata: {name: shop}\n")

	var out bytes.Buffer
	if err := Inventory([]string{root}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	line := func(folder string) string {
		ls := strings.Split(got, "\n")
		for i, l := range ls {
			if strings.HasPrefix(strings.TrimSpace(l), folder+"/:") && i+1 < len(ls) {
				return strings.TrimSpace(ls[i+1])
			}
		}
		return ""
	}
	for folder, want := range map[string]string{
		"apps/other": "nothing in this repository",
		"apps/api":   "Argo CD Application argocd/api (argocd/apps/templates/api.yaml)",
		"base":       "deployed through overlays/prod",
		"apps/web":   "nothing in this repository",
	} {
		if l := line(folder); !strings.Contains(l, want) {
			t.Errorf("%s: %q, want %q\n%s", folder, l, want, got)
		}
	}
	for _, not := range []string{"Config shop", "Service ", "package"} {
		if strings.Contains(got, not) {
			t.Errorf("listed %q:\n%s", not, got)
		}
	}
	if !strings.Contains(got, "Application argocd/api: apps/api in {{…}}") {
		t.Errorf("the app-of-apps Application not shown as the template writes it:\n%s", got)
	}
	if !strings.Contains(got, "apps/web/: Deployment web") {
		t.Errorf("the JSON manifest not listed:\n%s", got)
	}
}
