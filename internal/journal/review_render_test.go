package journal

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A change to a base reaches every overlay built on it, and each renders what
// it renders: a value an overlay patches over is not changed there.
func TestReviewSaysWhatEachOverlayRenders(t *testing.T) {
	if kustomizeRenderer() == nil {
		t.Skip("neither kubectl nor kustomize is installed")
	}
	root := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	write := func(name, text string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	deploy := func(replicas, image string) string {
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: " + replicas +
			"\n  template:\n    spec:\n      containers:\n      - name: api\n        image: " + image + "\n"
	}
	write("base/deploy.yaml", deploy("2", "shop/api:1.0"))
	write("base/kustomization.yaml", "resources: [deploy.yaml]\n")
	write("overlays/prod/kustomization.yaml", "resources: [../../base]\npatches:\n- path: replicas.yaml\n")
	write("overlays/prod/replicas.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 5\n")
	write("overlays/staging/kustomization.yaml", "resources: [../../base]\n")
	git("init", "-q")
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "start")
	base := git("rev-parse", "HEAD")
	write("base/deploy.yaml", deploy("3", "shop/api:1.1"))

	var out bytes.Buffer
	if err := Review([]string{"--dir", root, "--base", base, "--markdown"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	section := text[strings.Index(text, "### What each overlay and release renders"):]
	prod := section[strings.Index(section, "`overlays/prod`"):]
	if i := strings.Index(prod, "`overlays/staging`"); i > 0 {
		prod = prod[:i]
	}
	staging := section[strings.Index(section, "`overlays/staging`"):]
	if !strings.Contains(prod, "shop/api:1.0 → shop/api:1.1") || strings.Contains(prod, "spec.replicas") {
		t.Errorf("prod should take the new image and keep its own 5 replicas:\n%s", prod)
	}
	if !strings.Contains(staging, "shop/api:1.0 → shop/api:1.1") || !strings.Contains(staging, "2 → 3") {
		t.Errorf("staging should take the new image and the base's 3 replicas:\n%s", staging)
	}
	if strings.Contains(section, "`base`") {
		t.Errorf("a base is not rendered on its own:\n%s", section)
	}
}

// A Flux HelmRelease whose chart is in the repository renders as Flux would
// render it: a change to its values shows as what the chart makes of them.
func TestReviewSaysWhatEachHelmReleaseRenders(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	root := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	write := func(name, text string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	release := func(replicas string) string {
		return "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata: {name: api, namespace: flux-system}\nspec:\n" +
			"  targetNamespace: shop\n  chart:\n    spec:\n      chart: ./charts/api\n      sourceRef: {kind: GitRepository, name: platform}\n" +
			"  values:\n    replicas: " + replicas + "\n"
	}
	write("charts/api/Chart.yaml", "apiVersion: v2\nname: api\nversion: 1.0.0\n")
	write("charts/api/values.yaml", "replicas: 1\nimage: shop/api:1.0\n")
	write("charts/api/templates/deploy.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: {{ .Release.Name }}}\nspec:\n"+
		"  replicas: {{ .Values.replicas }}\n  template:\n    spec:\n      containers:\n      - name: api\n        image: {{ .Values.image }}\n")
	write("charts/api/templates/secret.yaml", "apiVersion: v1\nkind: Secret\nmetadata: {name: api}\nstringData:\n  password: {{ randAlphaNum 16 }}\n")
	write("clusters/prod/api.yaml", release("2"))
	git("init", "-q")
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "start")
	base := git("rev-parse", "HEAD")
	write("clusters/prod/api.yaml", release("4"))
	write("charts/api/values.yaml", "replicas: 1\nimage: shop/api:1.1\n")

	var out bytes.Buffer
	if err := Review([]string{"--dir", root, "--base", base, "--markdown"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	i := strings.Index(text, "`HelmRelease shop/api`")
	if i < 0 {
		t.Fatalf("no HelmRelease rendered:\n%s", text)
	}
	section := text[i:]
	if !strings.Contains(section, "2 → 4") || !strings.Contains(section, "shop/api:1.0 → shop/api:1.1") {
		t.Errorf("the release should render 4 replicas and the chart's new image:\n%s", section)
	}
	if strings.Contains(section, "| `Secret/api/") || !strings.Contains(section, "not compared: `Secret/api/stringData.password`") {
		t.Errorf("a password the chart makes at each render is named, not compared:\n%s", section)
	}
	// With a target namespace, Flux names the release shop-api, and so the
	// chart's objects named after the release.
	if !strings.Contains(section, "`Deployment/shop-api/spec.replicas` | 2 → 4") {
		t.Errorf("the release is named as Flux names it, shop-api:\n%s", section)
	}
	if strings.Contains(section, "helm.sh/chart") {
		t.Errorf("the chart's own label is not a change:\n%s", section)
	}
}

// A HelmRelease whose chart comes from a HelmRepository defined in the
// repository renders with the chart fetched from it; one that cannot be
// rendered here says why.
func TestReviewRendersAHelmReleaseFromItsHelmRepository(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	root, charts := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("HELM_CACHE_HOME", t.TempDir())
	t.Setenv("HELM_CONFIG_HOME", t.TempDir())
	t.Setenv("HELM_DATA_HOME", t.TempDir())
	write := func(dir, name, text string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(dir string, args ...string) string {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	src := t.TempDir()
	for _, v := range []string{"20.1.0", "20.2.0"} {
		mem := map[string]string{"20.1.0": "256Mi", "20.2.0": "384Mi"}[v]
		write(src, "redis/Chart.yaml", "apiVersion: v2\nname: redis\nversion: "+v+"\n")
		write(src, "redis/values.yaml", "replicas: 1\nmemory: "+mem+"\n")
		write(src, "redis/templates/sts.yaml", "apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: {{ .Release.Name }}-master}\nspec:\n"+
			"  replicas: {{ .Values.replicas }}\n  template:\n    spec:\n      containers:\n      - name: redis\n        resources: {limits: {memory: {{ .Values.memory }}}}\n")
		run(src, "helm", "package", "redis", "-d", charts)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(charts)))
	defer srv.Close()
	run(charts, "helm", "repo", "index", ".", "--url", srv.URL)

	release := func(version, replicas string) string {
		return "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata: {name: redis, namespace: shop-prod}\nspec:\n" +
			"  chart:\n    spec:\n      chart: redis\n      version: \"" + version + "\"\n      sourceRef: {kind: HelmRepository, name: charts, namespace: flux-system}\n" +
			"  values:\n    replicas: " + replicas + "\n"
	}
	write(root, "infra/sources.yaml", "apiVersion: source.toolkit.fluxcd.io/v1\nkind: HelmRepository\nmetadata: {name: charts, namespace: flux-system}\nspec:\n  url: "+srv.URL+"\n")
	write(root, "infra/redis.yaml", release("20.1.0", "1"))
	app := func(version string) string {
		return "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata: {name: sessions, namespace: argocd}\nspec:\n" +
			"  destination: {namespace: shop-prod}\n  source:\n    repoURL: " + srv.URL + "\n    chart: redis\n    targetRevision: " + version + "\n"
	}
	write(root, "argocd/sessions.yaml", app("20.1.0"))
	write(root, "infra/cache.yaml", "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata: {name: cache, namespace: shop-prod}\nspec:\n"+
		"  chart:\n    spec:\n      chart: memcached\n      sourceRef: {kind: HelmRepository, name: elsewhere}\n  values: {replicas: 1}\n")
	run(root, "git", "init", "-q")
	run(root, "git", "add", "-A")
	run(root, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "start")
	base := run(root, "git", "rev-parse", "HEAD")
	write(root, "infra/redis.yaml", release("20.2.0", "3"))
	write(root, "argocd/sessions.yaml", app("20.2.0"))
	write(root, "infra/cache.yaml", "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata: {name: cache, namespace: shop-prod}\nspec:\n"+
		"  chart:\n    spec:\n      chart: memcached\n      sourceRef: {kind: HelmRepository, name: elsewhere}\n  values: {replicas: 2}\n")

	var out bytes.Buffer
	if err := Review([]string{"--dir", root, "--base", base, "--markdown"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	i := strings.Index(text, "`HelmRelease shop-prod/redis`")
	if i < 0 {
		t.Fatalf("redis not rendered:\n%s", text)
	}
	redis := text[i:]
	if j := strings.Index(redis[1:], "`HelmRelease"); j > 0 {
		redis = redis[:j+1]
	}
	if !strings.Contains(redis, "1 → 3") || !strings.Contains(redis, "256Mi → 384Mi") {
		t.Errorf("redis should render 3 replicas and the new chart version's memory:\n%s", redis)
	}
	if i := strings.Index(text, "`Application argocd/sessions`"); i < 0 || !strings.Contains(text[i:], "StatefulSet/sessions-master/spec.template.spec.containers[redis].resources.limits.memory` | 256Mi → 384Mi") {
		t.Errorf("the Argo CD Application should render the chart's new version:\n%s", text)
	}
	if !strings.Contains(text, "`HelmRelease shop-prod/cache`: not rendered: its HelmRepository elsewhere is not defined in this repository") {
		t.Errorf("cache should say why it is not rendered:\n%s", text)
	}
}

func TestHelmTemplateArgsForAnOCIChart(t *testing.T) {
	got := strings.Join(helmTemplateArgs("/r", chartRelease{name: "redis", namespace: "shop", remote: "oci://registry.example.com/charts/redis", version: "20.1.0"}, "v.yaml"), " ")
	want := "template redis oci://registry.example.com/charts/redis --skip-tests --version 20.1.0 -f v.yaml --namespace shop"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestHelmTemplateArgsPrivateHTTPRepoCredentials(t *testing.T) {
	t.Setenv("CUB_MINI_HELM_USERNAME", "ci-bot")
	t.Setenv("CUB_MINI_HELM_PASSWORD", "tok_test_123")
	got := strings.Join(helmTemplateArgs("/r", chartRelease{name: "app", namespace: "prod", remote: "podinfo", repo: "https://charts.internal.example.com", version: "6.7.0"}, "v.yaml"), " ")
	want := "template app podinfo --repo https://charts.internal.example.com --username ci-bot --password tok_test_123 --skip-tests --version 6.7.0 -f v.yaml --namespace prod"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// An Argo CD Application whose source is a chart folder of the repository
// renders with its value files, its values and its parameters, in that order.
func TestReviewSaysWhatAnArgoCDHelmSourceRenders(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	root := t.TempDir()
	t.Setenv("CUB_CONFIG", t.TempDir())
	write := func(name, text string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	app := func(memory, replicas string) string {
		return "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata: {name: api-prod, namespace: argocd}\nspec:\n" +
			"  destination: {namespace: shop}\n  source:\n    repoURL: https://git.example.com/shop.git\n    path: charts/api\n" +
			"    helm:\n      releaseName: api\n      valueFiles: [values-prod.yaml]\n      valuesObject: {memory: " + memory + "}\n" +
			"      parameters:\n      - {name: replicas, value: \"" + replicas + "\"}\n"
	}
	write("charts/api/Chart.yaml", "apiVersion: v2\nname: api\nversion: 1.0.0\n")
	write("charts/api/values.yaml", "replicas: 1\nmemory: 128Mi\nimage: shop/api:1.0\n")
	write("charts/api/values-prod.yaml", "replicas: 2\nmemory: 256Mi\nimage: shop/api:1.0\n")
	write("charts/api/templates/deploy.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: {{ .Release.Name }}}\nspec:\n"+
		"  replicas: {{ .Values.replicas }}\n  template:\n    spec:\n      containers:\n      - name: api\n        image: {{ .Values.image }}\n"+
		"        resources: {limits: {memory: {{ .Values.memory }}}}\n")
	write("argocd/api-prod.yaml", app("256Mi", "3"))
	write("apps/web/kustomization.yaml", "resources: []\n")
	write("argocd/web.yaml", "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata: {name: web, namespace: argocd}\nspec:\n"+
		"  destination: {namespace: shop}\n  source: {repoURL: https://git.example.com/shop.git, path: apps/web}\n")
	git("init", "-q")
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "start")
	base := git("rev-parse", "HEAD")
	write("charts/api/values-prod.yaml", "replicas: 2\nmemory: 256Mi\nimage: shop/api:1.1\n")
	write("argocd/api-prod.yaml", app("512Mi", "6"))
	write("argocd/web.yaml", "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata: {name: web, namespace: argocd}\nspec:\n"+
		"  destination: {namespace: shop-web}\n  source: {repoURL: https://git.example.com/shop.git, path: apps/web}\n")

	var out bytes.Buffer
	if err := Review([]string{"--dir", root, "--base", base, "--markdown"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	i := strings.Index(text, "`Application argocd/api-prod`")
	if i < 0 {
		t.Fatalf("the Application is not rendered:\n%s", text)
	}
	section := text[i:]
	for _, want := range []string{"| `Deployment/api/spec.replicas` | 3 → 6 |", "shop/api:1.0 → shop/api:1.1", "256Mi → 512Mi"} {
		if !strings.Contains(section, want) {
			t.Errorf("want %q: parameters over values over value files:\n%s", want, section)
		}
	}
	if strings.Contains(text, "Application argocd/web") {
		t.Errorf("an Application whose path is no chart is not a Helm release:\n%s", text)
	}
}
