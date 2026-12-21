package promote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// The orders service as a team keeps it: a base, a staging overlay and a prod
// overlay that Argo CD syncs.
var kustomizeFixture = map[string]string{
	"README.md":               "# orders\n\nArgo CD syncs production from `overlays/prod`.\n",
	"base/kustomization.yaml": "resources:\n  - deployment.yaml\n  - service.yaml\n  - configmap.yaml\n",
	"base/deployment.yaml": "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: orders\nspec:\n  replicas: 1\n  selector:\n    matchLabels:\n      app: orders\n" +
		"  template:\n    metadata:\n      labels:\n        app: orders\n    spec:\n      containers:\n        - name: orders\n          image: ghcr.io/example/orders:1.4.2\n" +
		"          envFrom:\n            - configMapRef:\n                name: orders-config\n",
	"base/service.yaml":                   "apiVersion: v1\nkind: Service\nmetadata:\n  name: orders\nspec:\n  selector:\n    app: orders\n  ports:\n    - port: 80\n      targetPort: 8080\n",
	"base/configmap.yaml":                 "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: orders-config\ndata:\n  LOG_LEVEL: info\n  RATE_LIMIT_PER_MINUTE: \"60\"\n  FEATURE_NEW_CHECKOUT: \"false\"\n",
	"overlays/staging/kustomization.yaml": "namespace: orders-staging\nresources:\n  - ../../base\npatches:\n  - path: configmap.yaml\n",
	"overlays/staging/configmap.yaml":     "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: orders-config\ndata:\n  LOG_LEVEL: debug\n  FEATURE_NEW_CHECKOUT: \"true\"\n",
	"overlays/prod/kustomization.yaml":    "namespace: orders\nresources:\n  - ../../base\npatches:\n  - path: deployment.yaml\n  - path: configmap.yaml\n",
	"overlays/prod/deployment.yaml":       "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: orders\nspec:\n  replicas: 3\n",
	"overlays/prod/configmap.yaml":        "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: orders-config\ndata:\n  RATE_LIMIT_PER_MINUTE: \"600\"\n",
	"argocd/orders.yaml": "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata:\n  name: orders\n  namespace: argocd\nspec:\n  project: default\n" +
		"  source:\n    repoURL: https://github.com/example/orders-config.git\n    targetRevision: main\n    path: overlays/prod\n" +
		"  destination:\n    server: https://kubernetes.default.svc\n    namespace: orders\n",
}

func writeKustomizeFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for path, text := range files {
		p := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func mustDocs(t *testing.T, text string) []map[string]any {
	t.Helper()
	docs, err := documents([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

// What each overlay changes in the rendered base is that copy's own, field
// by field: a ConfigMap key, the replicas, and the namespace set on
// everything as one field.
func TestOverlayOwnIsWhatItChangesFieldByField(t *testing.T) {
	base := mustDocs(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: orders-config
data:
  LOG_LEVEL: info
  RATE_LIMIT_PER_MINUTE: "60"
---
apiVersion: v1
kind: Service
metadata:
  name: orders
spec:
  ports:
  - port: 80
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: orders
spec:
  replicas: 1
  template:
    spec:
      containers:
      - name: orders
        image: ghcr.io/example/orders:1.4.2
`)
	prod := mustDocs(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: orders-config
  namespace: orders
data:
  LOG_LEVEL: info
  RATE_LIMIT_PER_MINUTE: "600"
---
apiVersion: v1
kind: Service
metadata:
  name: orders
  namespace: orders
spec:
  ports:
  - port: 80
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: orders
  namespace: orders
spec:
  replicas: 3
  template:
    spec:
      containers:
      - name: orders
        image: ghcr.io/example/orders:1.5.0
`)
	fields, notCarried := overlayOwnFields(base, prod)
	if len(notCarried) != 0 {
		t.Errorf("not carried: %q", notCarried)
	}
	k := &kustomizeApp{kinds: map[string]int{"ConfigMap": 1, "Service": 1, "Deployment": 1}}
	if got, want := k.labels(fields), "RATE_LIMIT_PER_MINUTE=600, replicas=3, image=ghcr.io/example/orders:1.5.0, namespace=orders"; got != want {
		t.Errorf("own fields:\n got %s\nwant %s", got, want)
	}
	var cmds []string
	for _, f := range fields {
		resource, args := fieldArgs(f)
		cmds = append(cmds, resource+": "+strings.Join(args, " "))
	}
	want := []string{
		"ConfigMap/orders-config: set-string-path v1/ConfigMap data.RATE_LIMIT_PER_MINUTE 600",
		"Deployment/orders: set-int-path apps/v1/Deployment spec.replicas 3",
		"Deployment/orders: set-string-path apps/v1/Deployment spec.template.spec.containers.0.image ghcr.io/example/orders:1.5.0",
		": set-namespace orders",
	}
	if strings.Join(cmds, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(cmds, "\n"), strings.Join(want, "\n"))
	}
}

// A namespace set on some resources only is each one's own field, and what
// an overlay adds, leaves out or takes out is named, not carried.
func TestOverlayChangesAValueCannotCarryAreNamed(t *testing.T) {
	base := mustDocs(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: a
data:
  X: "1"
  Y: "2"
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: b
data:
  X: "1"
`)
	overlay := mustDocs(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: a
  namespace: team
data:
  X: "1"
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: c
data:
  X: "1"
`)
	fields, notCarried := overlayOwnFields(base, overlay)
	k := &kustomizeApp{kinds: map[string]int{"ConfigMap": 2}}
	if got, want := k.labels(fields), "ConfigMap/a metadata.namespace=team, adds ConfigMap/c"; got != want {
		t.Errorf("own fields: %s, want %s", got, want)
	}
	want := []string{"leaves out ConfigMap/b, which the copy keeps", "takes data.Y out of ConfigMap/a, which stays as the base has it"}
	if strings.Join(notCarried, "\n") != strings.Join(want, "\n") {
		t.Errorf("not carried:\n%s\nwant:\n%s", strings.Join(notCarried, "\n"), strings.Join(want, "\n"))
	}
}

// The overlay named staging is the staging copy, and prod, production or
// live is the live copy; with no name for production, the overlay an Argo CD
// Application deploys is; any other is left as it is.
func TestOverlaysAreCopiesByNameOrByWhatArgoCDDeploys(t *testing.T) {
	base, built, others := kustomizeBase([]journal.KustomizeOverlay{
		{Dir: "overlays/dev", Bases: []string{"base"}},
		{Dir: "overlays/production", Bases: []string{"base"}},
		{Dir: "overlays/staging", Bases: []string{"base"}},
	})
	if base != "base" || built["staging"] != "overlays/staging" || built["live"] != "overlays/production" || strings.Join(others, ",") != "overlays/dev" {
		t.Errorf("by name: base %s, built %v, others %v", base, built, others)
	}
	base, built, others = kustomizeBase([]journal.KustomizeOverlay{
		{Dir: "envs/eu", Bases: []string{"app"}, ByArgo: true},
		{Dir: "envs/stage", Bases: []string{"app"}},
		{Dir: "envs/us", Bases: []string{"app"}, ByArgo: true},
	})
	if base != "app" || built["staging"] != "envs/stage" || built["live"] != "envs/eu" || strings.Join(others, ",") != "envs/us" {
		t.Errorf("by Argo CD: base %s, built %v, others %v", base, built, others)
	}
	base, built, others = kustomizeBase([]journal.KustomizeOverlay{{Dir: "deploy"}})
	if base != "deploy" || len(built) != 0 || len(others) != 0 {
		t.Errorf("one kustomization: base %s, built %v, others %v", base, built, others)
	}
}

// The repository the harness writes, rendered: the base is the app, staging's
// and prod's differences are each copy's own, and the person's files are
// read, not changed.
func TestReadKustomizeRendersTheBaseAndEachOverlay(t *testing.T) {
	if _, err := exec.LookPath("kubectl"); err != nil {
		if _, err := exec.LookPath("kustomize"); err != nil {
			t.Skip("needs kubectl or kustomize")
		}
	}
	dir := writeKustomizeFixture(t, kustomizeFixture)
	k, err := readKustomize(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if k == nil {
		t.Fatal("not read as a Kustomize repository")
	}
	if k.base != "base" || strings.Join(k.resources, ", ") != "ConfigMap/orders-config, Service/orders, Deployment/orders" {
		t.Errorf("base %s holding %v", k.base, k.resources)
	}
	if got, want := k.labels(k.own["staging"].Fields), "FEATURE_NEW_CHECKOUT=true, LOG_LEVEL=debug, namespace=orders-staging"; got != want || k.own["staging"].Dir != "overlays/staging" {
		t.Errorf("staging from %s: %s, want %s", k.own["staging"].Dir, got, want)
	}
	if got, want := k.labels(k.own["live"].Fields), "RATE_LIMIT_PER_MINUTE=600, replicas=3, namespace=orders"; got != want || k.own["live"].Dir != "overlays/prod" {
		t.Errorf("live from %s: %s, want %s", k.own["live"].Dir, got, want)
	}
	if len(k.others) != 0 || len(k.notCarried) != 0 || len(k.secrets) != 0 {
		t.Errorf("others %v, not carried %v, secrets %v", k.others, k.notCarried, k.secrets)
	}
	if !strings.Contains(string(k.rendered), "image: ghcr.io/example/orders:1.4.2") {
		t.Errorf("the rendered base lacks the image:\n%s", k.rendered)
	}
	for path, text := range kustomizeFixture {
		if b, _ := os.ReadFile(filepath.Join(dir, path)); string(b) != text {
			t.Errorf("%s was changed", path)
		}
	}
	// A Secret in the base stays out of the hub, by name.
	withSecret := map[string]string{}
	for p, t := range kustomizeFixture {
		withSecret[p] = t
	}
	withSecret["base/kustomization.yaml"] += "  - secret.yaml\n"
	withSecret["base/secret.yaml"] = "apiVersion: v1\nkind: Secret\nmetadata:\n  name: orders-db\nstringData:\n  password: hunter2\n"
	k, err = readKustomize(writeKustomizeFixture(t, withSecret), false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(k.secrets, ",") != "Secret/orders-db" || strings.Contains(string(k.rendered), "hunter2") || strings.Contains(string(k.rendered), "kind: Secret") {
		t.Errorf("secrets %v; rendered:\n%s", k.secrets, k.rendered)
	}
}

// A folder with no kustomization is not a Kustomize repository; a settings
// file beside a lone kustomization is the app.
func TestAFolderWithoutOverlaysIsNotAdoptedAsKustomize(t *testing.T) {
	dir := writeKustomizeFixture(t, map[string]string{".env": "PORT=3000\n"})
	if k, err := readKustomize(dir, true); k != nil || err != nil {
		t.Errorf("read as Kustomize: %v, %v", k, err)
	}
	dir = writeKustomizeFixture(t, map[string]string{".env": "PORT=3000\n", "deploy/kustomization.yaml": "resources:\n  - d.yaml\n", "deploy/d.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"})
	if k, err := readKustomize(dir, true); k != nil || err != nil {
		t.Errorf("a settings file beside a lone kustomization read as Kustomize: %v, %v", k, err)
	}
}
