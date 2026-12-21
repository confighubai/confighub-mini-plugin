package promote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// fake writes a program that answers each call whose arguments contain a
// pattern with that pattern's answer, and logs every call. An answer starting
// "!" is printed to stderr with exit status 1.
func fake(t *testing.T, name string, answers map[string]string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, name+".log")
	var keys []string
	for k := range answers {
		keys = append(keys, k)
	}
	// The longest pattern first, so that a narrower one wins.
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	var b strings.Builder
	fmt.Fprintf(&b, "#!/bin/sh\necho \"$*\" >> %q\ncase \"$*\" in\n", log)
	for i, k := range keys {
		f := filepath.Join(dir, fmt.Sprintf("answer-%d", i))
		a := answers[k]
		code := 0
		if strings.HasPrefix(a, "!") {
			a, code = a[1:], 1
		}
		if err := os.WriteFile(f, []byte(a), 0o644); err != nil {
			t.Fatal(err)
		}
		if code == 0 {
			fmt.Fprintf(&b, "  *%q*) cat %q;;\n", k, f)
		} else {
			fmt.Fprintf(&b, "  *%q*) cat %q >&2; exit 1;;\n", k, f)
		}
	}
	b.WriteString("  *) echo \"no answer for: $*\" >&2; exit 1;;\nesac\n")
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(b.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	return p, log
}

func jsonString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const webYAML = `apiVersion: v1
kind: Namespace
metadata:
  name: acme
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: acme
spec:
  replicas: 2
  selector:
    matchLabels: {app: web}
  template:
    metadata:
      labels: {app: web}
    spec:
      containers:
        - name: web
          image: nginx:1.27.3-alpine
          ports: [{containerPort: 80}]
`

// The live Deployment has what Kubernetes fills in besides what the hub sets.
var liveWeb = map[string]any{"metadata": map[string]any{"name": "web", "namespace": "acme", "uid": "af8b7e91-1111"},
	"spec": map[string]any{"replicas": 2, "selector": map[string]any{"matchLabels": map[string]any{"app": "web"}},
		"template": map[string]any{"metadata": map[string]any{"labels": map[string]any{"app": "web"}},
			"spec": map[string]any{"restartPolicy": "Always", "containers": []any{map[string]any{"name": "web", "image": "nginx:1.27.3-alpine", "imagePullPolicy": "IfNotPresent",
				"ports": []any{map[string]any{"containerPort": 80, "protocol": "TCP"}}}}}}}}

func gitApp(name string, resources ...string) map[string]any {
	var rs []any
	for _, r := range resources {
		p := strings.Split(r, "/")
		rs = append(rs, map[string]any{"group": p[0], "kind": p[1], "namespace": p[2], "name": p[3]})
	}
	return map[string]any{"metadata": map[string]any{"name": name, "namespace": "argocd"},
		"spec":   map[string]any{"source": map[string]any{"repoURL": "git://host.docker.internal:19419/acme.git", "path": "web", "targetRevision": "main"}, "destination": map[string]any{"namespace": "acme"}},
		"status": map[string]any{"resources": rs, "sync": map[string]any{"status": "Synced", "revision": "d8a880c0d8a880c0d8a880c0d8a880c0d8a880c0"}}}
}

var webResources = []string{"/Namespace//acme", "apps/Deployment/acme/web"}

var rootApp = map[string]any{"metadata": map[string]any{"name": "dh-argo-apps", "namespace": "argocd"},
	"spec": map[string]any{"source": map[string]any{"repoURL": "oci://host.docker.internal:25475/space/dh-argo-apps", "path": ".", "targetRevision": "latest"}}}

// setUp gives a fake hub holding web-acme, kept for Git, and a fake cluster
// whose Argo CD runs the Applications given.
func setUp(t *testing.T, apps []map[string]any, kustomizations string, hubYAML string, signedIn ...map[string]string) (cub, cubLog, kubectl, kubeLog string) {
	t.Helper()
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	hub := map[string]string{
		"space get web-acme":             jsonString(t, map[string]any{"Space": map[string]any{"Slug": "web-acme", "Labels": map[string]any{"Variant": "acme"}}}),
		"unit list --space web-acme":     `[{"Unit":{"Slug":"web"}}]`,
		"unit data --space web-acme web": hubYAML,
		"target list --space *":          `[{"Space":{"Slug":"dh"},"Target":{"Slug":"target","TargetID":"t1","Annotations":{"confighub.com/apps-space":"dh-argo-apps","confighub.com/cluster-controller":"argo"}}}]`,
		"serviceaccount list":            `[{"ServiceAccount":{"Slug":"shop-agent","UserID":"b2c6130a-f32c"}}]`,
		"context get":                    `{"coordinate":{"user":"admin@local.confighub.dev"}}`,
	}
	for _, m := range signedIn {
		for k, v := range m {
			hub[k] = v
		}
	}
	cub, cubLog = fake(t, "cub", hub)
	answers := map[string]string{
		"get applications.argoproj.io -A":               jsonString(t, map[string]any{"items": append(apps, rootApp)}),
		"get application web-from-git":                  `{"status":{"sync":{"status":"Synced","revision":"sha256:release"},"health":{"status":"Healthy"}}}`,
		"patch application web-from-git":                "",
		"annotate --overwrite application web-from-git": "",
		"get deployment.apps web -n acme":               jsonString(t, liveWeb),
		"get replicasets.apps -n acme":                  `{"items":[{"metadata":{"name":"web-854cf6f87f","ownerReferences":[{"uid":"af8b7e91-1111"}]},"status":{"replicas":2}}]}`,
		"get pods -n acme -l app=web":                   `{"items":[{"metadata":{"name":"web-854cf6f87f-a","uid":"p1"},"status":{"phase":"Running"}},{"metadata":{"name":"web-854cf6f87f-b","uid":"p2"},"status":{"phase":"Running"}}]}`,
	}
	if kustomizations == "" {
		answers["get kustomizations.kustomize.toolkit.fluxcd.io -A"] = `!error: the server doesn't have a resource type "kustomizations"`
	} else {
		answers["get kustomizations.kustomize.toolkit.fluxcd.io -A"] = kustomizations
		answers["get gitrepositories.source.toolkit.fluxcd.io -A"] = `{"items":[{"metadata":{"name":"shop","namespace":"flux-system"},"spec":{"url":"http://host.docker.internal:19467/shop.git","ref":{"branch":"main"}}}]}`
		answers["get ocirepositories.source.toolkit.fluxcd.io -A"] = `{"items":[]}`
	}
	kubectl, kubeLog = fake(t, "kubectl", answers)
	return
}

func TestDeployFromHubChecksOnceWhenNoReporterIsConfigured(t *testing.T) {
	cub, cubLog, kubectl, _ := setUp(t, []map[string]any{gitApp("web-from-git", webResources...)}, "", webYAML, map[string]string{
		"space update --patch web-acme":  "",
		"release publish web-acme":       `{"Release":{"ReleaseID":"release","ReleaseNum":1,"ManifestDigest":"sha256:release"}}`,
		"release list --space web-acme":  `[{"Release":{"ReleaseNum":1}}]`,
		"release get 1 --space web-acme": `{"Release":{"ReleaseNum":1}}`,
	})
	var out bytes.Buffer
	err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, []string{"web", "--variant", "acme", "--kube-context", "kind-dh"})
	if err != nil {
		t.Fatal(err)
	}
	if calls := strings.Count(logOf(t, cubLog), "release get 1 --space web-acme"); calls != 1 {
		t.Fatalf("queried the release %d times, want one check", calls)
	}
	if !strings.Contains(out.String(), "Synced and Healthy") || !strings.Contains(out.String(), "Nothing has reported it to the hub yet.") {
		t.Fatalf("expected controller confirmation and advisory status, got:\n%s", &out)
	}
}

func logOf(t *testing.T, p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// The one Application that deploys the copy from Git is found by what it
// deploys, and a dry run says what would change and changes nothing.
func TestDeployFromHubFindsTheOneApplicationThatDeploysTheCopy(t *testing.T) {
	cub, cubLog, kubectl, kubeLog := setUp(t, []map[string]any{gitApp("web-from-git", webResources...), gitApp("other", "apps/Deployment/acme/db")}, "", webYAML)
	var out bytes.Buffer
	err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, []string{"web", "--variant", "acme", "--kube-context", "kind-dh", "--dry-run"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{
		"deployed today by Argo CD Application argocd/web-from-git from git://host.docker.internal:19419/acme.git, path web, at main",
		"the hub's copy holds the same",
		"point Application argocd/web-from-git at oci://host.docker.internal:25475/space/web-acme (latest)",
		"Nothing was changed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if l := logOf(t, kubeLog); strings.Contains(l, "patch") || strings.Contains(l, "apply") {
		t.Errorf("a dry run changed the cluster:\n%s", l)
	}
	if l := logOf(t, cubLog); strings.Contains(l, "update") || strings.Contains(l, "publish") {
		t.Errorf("a dry run changed the hub:\n%s", l)
	}
}

func TestDeployFromHubRefusesWhenNothingOrSeveralDeployTheCopy(t *testing.T) {
	for name, c := range map[string]struct {
		apps []map[string]any
		want string
	}{
		"none":    {[]map[string]any{gitApp("other", "apps/Deployment/acme/db")}, "no Argo CD Application or Flux Kustomization on this cluster deploys web-acme (deployment acme/web, namespace acme)"},
		"several": {[]map[string]any{gitApp("web-from-git", webResources...), gitApp("web-again", "apps/Deployment/acme/web")}, "2 controllers deploy web-acme's objects"},
	} {
		t.Run(name, func(t *testing.T) {
			cub, _, kubectl, kubeLog := setUp(t, c.apps, "", webYAML)
			var out bytes.Buffer
			err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, []string{"web", "--variant", "acme", "--kube-context", "kind-dh"})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if name == "several" && (!strings.Contains(err.Error(), "argocd/web-from-git") || !strings.Contains(err.Error(), "argocd/web-again")) {
				t.Errorf("it does not say what it found: %v", err)
			}
			if l := logOf(t, kubeLog); strings.Contains(l, "patch") {
				t.Errorf("the cluster was changed:\n%s", l)
			}
		})
	}
}

// A copy whose objects or pod templates differ from what Git deploys would add,
// leave behind or restart something at the switch, so it is refused.
func TestDeployFromHubRefusesACopyThatDiffersFromWhatRuns(t *testing.T) {
	for name, c := range map[string]struct {
		hub, want string
	}{
		"an object more": {webYAML + "---\napiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: acme}\n", "service acme/web is in the hub's copy, and not deployed from Git"},
		"a hash annotation": {strings.Replace(webYAML, "labels: {app: web}\n    spec:", "labels: {app: web}\n      annotations: {hash.confighub.com/settings: abc}\n    spec:", 1),
			"spec.template.metadata.annotations is {\"hash.confighub.com/settings\":\"abc\"} in the hub, and not set on the cluster"},
		"another image": {strings.Replace(webYAML, "1.27.3", "1.27.2", 1), `spec.template.spec.containers.web.image is "nginx:1.27.2-alpine" in the hub, "nginx:1.27.3-alpine" on the cluster`},
	} {
		t.Run(name, func(t *testing.T) {
			cub, _, kubectl, kubeLog := setUp(t, []map[string]any{gitApp("web-from-git", webResources...)}, "", c.hub)
			var out bytes.Buffer
			err := deployFromHub(cub, kube{Kubectl: kubectl}, &out, []string{"web", "--variant", "acme", "--kube-context", "kind-dh"})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if l := logOf(t, kubeLog); strings.Contains(l, "patch") {
				t.Errorf("the cluster was changed:\n%s", l)
			}
		})
	}
}

// An Application that another Application deploys would get its source set
// back, so it is not repointed.
func TestDeployFromHubRefusesAnApplicationAnotherOneDeploys(t *testing.T) {
	app := gitApp("web-from-git", webResources...)
	app["metadata"].(map[string]any)["annotations"] = map[string]any{"argocd.argoproj.io/tracking-id": "apps:argoproj.io/Application:argocd/web-from-git"}
	cub, _, kubectl, _ := setUp(t, []map[string]any{app}, "", webYAML)
	err := deployFromHub(cub, kube{Kubectl: kubectl}, &bytes.Buffer{}, []string{"web", "--variant", "acme", "--kube-context", "kind-dh"})
	if err == nil || !strings.Contains(err.Error(), "is itself deployed by apps:") {
		t.Fatalf("err = %v", err)
	}
}

// An agent's key is refused before anything changes, by the hub's own name
// for it; a dry run, which changes nothing, is not.
func TestDeployFromHubRefusesAnAgentsKey(t *testing.T) {
	agent := map[string]string{"context get": `{"coordinate":{"user":"b2c6130a-f32c@serviceaccount.confighub.dev"}}`}
	cub, cubLog, kubectl, kubeLog := setUp(t, []map[string]any{gitApp("web-from-git", webResources...)}, "", webYAML, agent)
	err := deployFromHub(cub, kube{Kubectl: kubectl}, &bytes.Buffer{}, []string{"web", "--variant", "acme", "--kube-context", "kind-dh"})
	if err == nil || !strings.Contains(err.Error(), "signed in to the hub as shop-agent") || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Fatalf("err = %v", err)
	}
	if l := logOf(t, kubeLog); strings.Contains(l, "patch") || strings.Contains(l, "apply") {
		t.Errorf("an agent's key changed the cluster:\n%s", l)
	}
	if l := logOf(t, cubLog); strings.Contains(l, "update") || strings.Contains(l, "publish") {
		t.Errorf("an agent's key changed the hub:\n%s", l)
	}
	if err := deployFromHub(cub, kube{Kubectl: kubectl}, &bytes.Buffer{}, []string{"web", "--variant", "acme", "--kube-context", "kind-dh", "--dry-run"}); err != nil {
		t.Errorf("a dry run was refused: %v", err)
	}
}

func TestAPersonIsNotRefused(t *testing.T) {
	cub, _, _, _ := setUp(t, nil, "", webYAML)
	if err := aPerson(hubOf(cub), "deploy-from-hub"); err != nil {
		t.Error(err)
	}
	// A service account the hub does not list is still known by its name.
	other, _, _, _ := setUp(t, nil, "", webYAML, map[string]string{"context get": `{"coordinate":{"user":"0f0f@serviceaccount.confighub.dev"}}`})
	if err := aPerson(hubOf(other), "back-to-git"); err == nil || !strings.Contains(err.Error(), "0f0f@serviceaccount.confighub.dev") {
		t.Errorf("err = %v", err)
	}
}

// Under Flux, the Kustomization is found by its inventory, and its Git source
// by its GitRepository.
func TestFluxKustomizationIsFoundByItsInventory(t *testing.T) {
	ks := `{"items":[{"metadata":{"name":"shop","namespace":"flux-system"},"spec":{"path":"./api","prune":true,"sourceRef":{"kind":"GitRepository","name":"shop"}},
	  "status":{"lastAppliedRevision":"main@sha1:abc123","inventory":{"entries":[{"id":"shop_api_apps_Deployment","v":"v1"},{"id":"shop_api__Service","v":"v1"}]}}}]}`
	_, _, kubectl, _ := setUp(t, nil, ks, webYAML)
	all, err := readDeployers(kube{Kubectl: kubectl, Context: "kind-dh"}, "flux")
	if err != nil {
		t.Fatal(err)
	}
	found := deploying(all, []objRef{{"apps", "Deployment", "shop", "api"}, {"", "Service", "shop", "api"}})
	d, err := chooseGit(found, "api-live", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.Controller != "flux" || d.Name != "shop" || d.GitURL != "http://host.docker.internal:19467/shop.git" || d.GitPath != "api" || d.Branch != "main" || d.Revision != "abc123" || d.SourceRef != "flux-system/shop" {
		t.Errorf("found %+v", d)
	}
	if only, more := objectDiff(d.Objects, []objRef{{"apps", "Deployment", "shop", "api"}, {"", "Service", "shop", "api"}}); len(only)+len(more) > 0 {
		t.Errorf("objects differ: %v %v", only, more)
	}
}

// The OCI address of the hub names the Space, with any tag left off.
func TestSpaceInURL(t *testing.T) {
	for u, want := range map[string]string{
		"oci://host.docker.internal:25475/space/web-acme":       "web-acme",
		"oci://oci.hub.confighub.com:443/space/api-live:latest": "api-live",
		"oci://h:1/space/x@sha256:abc":                          "x",
		"git://host.docker.internal:19419/acme.git":             "",
		"https://example.com/space/not-oci":                     "",
	} {
		if got := spaceInURL(u); got != want {
			t.Errorf("%s: %q, want %q", u, got, want)
		}
	}
}

func TestUnchangedNamesANewPod(t *testing.T) {
	before := []workload{{Kind: "Deployment", Namespace: "acme", Name: "web", UID: "u1", Sets: []string{"web-1"}, Pods: []string{"web-1-a p1"}}}
	if ok, lines := unchanged(before, before); !ok || !strings.Contains(lines[0], "nothing restarted") {
		t.Errorf("%v %v", ok, lines)
	}
	after := []workload{{Kind: "Deployment", Namespace: "acme", Name: "web", UID: "u1", Sets: []string{"web-2"}, Pods: []string{"web-2-a p9"}}}
	if ok, lines := unchanged(before, after); ok || !strings.Contains(lines[0], "its pods changed") {
		t.Errorf("%v %v", ok, lines)
	}
}

func git1(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// back-to-git writes only into a checkout of the repository the controller
// deployed from, and not over what people committed there since.
func TestBackToGitRefusesAnotherCheckoutOrCommitsSince(t *testing.T) {
	remote := filepath.Join(t.TempDir(), "acme.git")
	repo := t.TempDir()
	git1(t, repo, "init", "-q", "-b", "main")
	// commitFolder commits as whoever the checkout's Git says; a CI runner has
	// no global identity.
	git1(t, repo, "config", "user.name", "t")
	git1(t, repo, "config", "user.email", "t@example.com")
	if err := os.MkdirAll(filepath.Join(repo, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "web", "web.yaml"), []byte(webYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	git1(t, repo, "add", ".")
	git1(t, repo, "commit", "-qm", "web")
	first := git1(t, repo, "rev-parse", "HEAD")
	git1(t, repo, "init", "-q", "--bare", remote)
	git1(t, repo, "remote", "add", "origin", remote)
	rec := deployRecord{Controller: "argocd", Namespace: "argocd", Name: "web-from-git", GitURL: "git://host.docker.internal:19419/acme.git", GitPath: "web", Branch: "main", Revision: first}
	if r, err := sameRepository(repo, rec); err != nil || r != "origin" {
		t.Fatalf("the checkout was refused: %q %v", r, err)
	}
	other := rec
	other.GitURL = "git://host.docker.internal:19419/shop.git"
	if _, err := sameRepository(repo, other); err == nil || !strings.Contains(err.Error(), "no remote of") {
		t.Errorf("another repository's checkout: %v", err)
	}
	unknown := rec
	unknown.Revision = "0123456789012345678901234567890123456789"
	if _, err := sameRepository(repo, unknown); err == nil || !strings.Contains(err.Error(), "does not have commit 0123456") {
		t.Errorf("a checkout without the commit: %v", err)
	}
	if err := noCommitsSince(repo, rec, "web-acme"); err != nil {
		t.Fatal(err)
	}
	// Its own commit is not someone's change; a person's is.
	if err := os.WriteFile(filepath.Join(repo, "web", "CHANGES.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, made, err := commitFolder(repo, "web", "web", "web-acme"); err != nil || !made {
		t.Fatalf("commit: %v %v", made, err)
	}
	if err := noCommitsSince(repo, rec, "web-acme"); err != nil {
		t.Errorf("its own commit was taken for someone's: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "web", "web.yaml"), []byte(strings.Replace(webYAML, "replicas: 2", "replicas: 5", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	git1(t, repo, "commit", "-qam", "Five replicas for the sale")
	if err := noCommitsSince(repo, rec, "web-acme"); err == nil || !strings.Contains(err.Error(), "Five replicas for the sale") {
		t.Errorf("a person's commit since: %v", err)
	}
	head := git1(t, repo, "rev-parse", "HEAD")
	if pushed(repo, "origin", "main", head) {
		t.Error("pushed before the push")
	}
	git1(t, repo, "push", "-q", "origin", "main")
	if !pushed(repo, "origin", "main", head) || !pushed(repo, "origin", "main", first) {
		t.Error("not pushed after the push")
	}
}

func TestWaitForStopsAtTheDeadline(t *testing.T) {
	old := pollEvery
	pollEvery = time.Millisecond
	defer func() { pollEvery = old }()
	n := 0
	err := waitFor(20*time.Millisecond, func() (bool, string) { n++; return false, fmt.Sprint("try ", n) })
	if err == nil || !strings.Contains(err.Error(), "try") {
		t.Errorf("%v", err)
	}
}

// The copy's files take the folder's place; a file of what the hub does not
// hold, such as a Secret, stays, and one that holds both is refused.
func TestReplaceFolderKeepsWhatTheHubDoesNotHold(t *testing.T) {
	out, folder := t.TempDir(), t.TempDir()
	write := func(dir, name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	files := []string{write(out, "web.yaml", strings.SplitN(webYAML, "---\n", 2)[1]), write(out, "namespace.yaml", strings.SplitN(webYAML, "---\n", 2)[0])}
	write(folder, "all.yaml", webYAML)
	write(folder, "secret.yaml", "apiVersion: v1\nkind: Secret\nmetadata: {name: web-tls, namespace: acme}\n")
	written, removed, err := replaceFolder(folder, files, []byte("# changes\n"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(written, ",") != "web.yaml,namespace.yaml" || strings.Join(removed, ",") != "all.yaml" {
		t.Errorf("written %v, removed %v", written, removed)
	}
	if _, err := os.Stat(filepath.Join(folder, "secret.yaml")); err != nil {
		t.Errorf("the Secret's file was removed: %v", err)
	}
	write(folder, "mixed.yaml", strings.SplitN(webYAML, "---\n", 2)[0]+"---\napiVersion: v1\nkind: Secret\nmetadata: {name: x, namespace: acme}\n")
	if _, _, err := replaceFolder(folder, files, nil); err == nil || !strings.Contains(err.Error(), "mixed.yaml holds objects the copy writes and objects the hub does not hold") {
		t.Errorf("mixed: %v", err)
	}
}

// status reads only the hub: a copy deploy-from-hub moved, one the hub
// delivers itself, one handed back, and one kept for Git; argobot and the
// base are not copies.
func TestStatusSaysWhereEachCopyDeploysFrom(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "hub")
	moved := jsonString(t, deployRecord{Controller: "argocd", KubeContext: "kind-dh", Namespace: "argocd", Name: "web-from-git", GitURL: "git://g/acme.git", GitPath: "web", At: "2026-11-08T22:58:54Z", PutBack: "cub mini back-to-git web --variant acme --repo DIR"})
	back := jsonString(t, backRecord{At: "2026-11-08T23:01:15Z", Commit: "d4fcd5c8cf", GitURL: "git://g/shop.git", GitPath: "api", Object: "flux-system/Kustomization/shop", Context: "kind-dh"})
	space := func(slug, comp, variant, target string, ann map[string]any) map[string]any {
		return map[string]any{"Space": map[string]any{"Slug": slug, "ComponentID": comp, "ReleaseTargetID": target, "Labels": map[string]any{"Variant": variant}, "Annotations": ann}}
	}
	cub, _ := fake(t, "cub", map[string]string{
		"space list": jsonString(t, []any{
			space("web-acme", "c-web", "acme", "t1", map[string]any{deployedKey: moved}),
			space("web-staging", "c-web", "staging", "t1", nil),
			space("web-base", "c-web", "base", "", nil),
			space("api-live", "c-api", "live", "", map[string]any{backKey: back}),
			space("api-try", "c-api", "try", "", nil),
			space("argobot-dh", "c-argobot", "dh", "t1", nil),
		}),
		"target list --space *": `[{"Space":{"Slug":"dh"},"Target":{"Slug":"target","TargetID":"t1"}}]`,
		"component list":        `[{"Component":{"Slug":"web","ComponentID":"c-web"}},{"Component":{"Slug":"api","ComponentID":"c-api"}},{"Component":{"Slug":"argobot","ComponentID":"c-argobot"}}]`,
	})
	ds, err := deliveries(hubOf(cub), "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range ds {
		got[d.Space] = d.From + ": " + d.Detail
	}
	for space, want := range map[string]string{
		"web-acme":    "the hub: argocd/Application/web-from-git on kind-dh",
		"web-staging": "the hub: delivered to dh/target",
		"api-live":    "Git: flux-system/Kustomization/shop on kind-dh, from commit d4fcd5c",
		"api-try":     "not the hub",
	} {
		if !strings.HasPrefix(got[space], want) {
			t.Errorf("%s: %q, want %q", space, got[space], want)
		}
	}
	if len(got) != 4 {
		t.Errorf("copies %v", got)
	}
	if mayStop(hubOf(cub), &bytes.Buffer{}) {
		t.Error("the hub may be stopped while it is the source of web-acme and web-staging")
	}
}

func hubOf(cub string) cubclient.Client {
	return cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: os.Getenv("CUB_CONTEXT")}
}

// A person who runs the switch on a copy behind an approval is told the three
// commands that get it done, with their own names filled in.
func TestSwitchOrderStepsNameTheCopyAndItsWorkflow(t *testing.T) {
	steps := switchOrderSteps(roundTripFlags{app: "orders", variant: "live", repo: "/src/orders", kubeContext: "kind-dev"}, "orders-live", "orders-live-approval")
	for _, want := range []string{
		"cub changeorder create switch-to-hub --space orders-live --in-scope-space orders-live --change-workflow workflows/orders-live-approval",
		"cub variant approve orders-live --change-order orders-live/switch-to-hub --note",
		"cub mini deploy-from-hub orders --variant live --repo /src/orders --kube-context kind-dev --change-order orders-live/switch-to-hub",
	} {
		if !strings.Contains(steps, want) {
			t.Errorf("the steps do not have %q:\n%s", want, steps)
		}
	}
}

// Argo CD renders a folder that holds a kustomization.yaml with Kustomize
// whether or not the Application says so. What it reports it rendered with is
// what decides that the overlay has to be verified against a checkout.
func TestArgoApplicationThatRendersWithKustomizeNeedsTheCheckout(t *testing.T) {
	app := map[string]any{
		"metadata": map[string]any{"namespace": "argocd", "name": "orders"},
		"spec": map[string]any{"source": map[string]any{"repoURL": "http://git.example/orders.git", "path": "overlays/prod", "targetRevision": "main"},
			"destination": map[string]any{"namespace": "orders"}},
		"status": map[string]any{"sourceType": "Kustomize", "sync": map[string]any{"revision": "abc"}},
	}
	if d := argoDeployer(app); !contains(d.Unsupported, "source.kustomize") {
		t.Fatalf("an Application Argo CD renders with Kustomize was read as plain files: %+v", d.Unsupported)
	}
	app["status"].(map[string]any)["sourceType"] = "Directory"
	if d := argoDeployer(app); len(d.Unsupported) != 0 {
		t.Fatalf("a folder of plain files was read as something else: %+v", d.Unsupported)
	}
}

// Run by an agent or a script, back-to-git without --push does not wait for a
// push nobody will make: it stops at once, says the commit is made and
// nothing on the cluster changed, and gives the one line that pushes and
// moves delivery back. A person at a terminal is still waited for.
func TestBackToGitWithoutPushStopsAtOnceWithTheLine(t *testing.T) {
	remote := filepath.Join(t.TempDir(), "acme.git")
	repo := t.TempDir()
	git1(t, repo, "init", "-q", "-b", "main")
	git1(t, repo, "config", "user.name", "t")
	git1(t, repo, "config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(repo, "web.yaml"), []byte(webYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	git1(t, repo, "add", ".")
	git1(t, repo, "commit", "-qm", "web")
	git1(t, repo, "init", "-q", "--bare", remote)
	git1(t, repo, "remote", "add", "origin", remote)
	commit := git1(t, repo, "rev-parse", "HEAD")
	f := roundTripFlags{app: "web", variant: "live", repo: repo, kubeContext: "kind-x", wait: 3 * time.Second}
	rec := deployRecord{GitURL: "git://g/acme.git", Branch: "main"}
	var out strings.Builder
	start := time.Now()
	err := awaitPush(&out, f, rec, repo, "origin", "main", commit, false)
	if took := time.Since(start); took > time.Second {
		t.Errorf("waited %s for a push nobody will make", took)
	}
	want := "cub mini back-to-git web --variant live --repo " + repo + " --kube-context kind-x --push"
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "Nothing on the cluster was changed") {
		t.Errorf("not told the line at once: %v\n%s", err, out.String())
	}
	f.push = true
	if err := awaitPush(&out, f, rec, repo, "origin", "main", commit, false); err != nil {
		t.Errorf("with --push: %v", err)
	}
}

// back-to-git without the app's name, or the copy's, takes them from the one
// copy that deploys from the hub, as the hub records it; with several, it
// names them and the line for each.
func TestBackToGitFindsTheAppItIsAbout(t *testing.T) {
	dir := t.TempDir()
	cub := filepath.Join(dir, "cub")
	list := filepath.Join(dir, "spaces.json")
	if err := os.WriteFile(cub, []byte("#!/bin/sh\ncat "+list+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: dir, Context: "hub"}
	moved := func(slug, variant string) string {
		return `{"Space":{"Slug":"` + slug + `","Labels":{"Variant":"` + variant + `"},"Annotations":{"` + deployedKey + `":"{}"}}}`
	}
	plain := `{"Space":{"Slug":"orders-base","Labels":{"Variant":"base"}}}`
	write := func(rows ...string) {
		if err := os.WriteFile(list, []byte("["+strings.Join(rows, ",")+"]"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(plain, moved("orders-live", "live"))
	for _, args := range [][]string{{"--variant", "live", "--repo", "."}, {"--repo", "."}, {"orders", "--repo", "."}} {
		f, err := parseRoundTrip("back-to-git", args)
		if err == nil {
			err = findMoved(c, &f)
		}
		if err != nil || f.app != "orders" || f.variant != "live" {
			t.Errorf("%v: %q %q %v", args, f.app, f.variant, err)
		}
	}
	write(plain, moved("orders-live", "live"), moved("web-live", "live"))
	f, err := parseRoundTrip("back-to-git", []string{"--variant", "live", "--repo", "."})
	if err == nil {
		err = findMoved(c, &f)
	}
	if err == nil || !strings.Contains(err.Error(), "cub mini back-to-git orders --variant live") || !strings.Contains(err.Error(), "cub mini back-to-git web --variant live") {
		t.Errorf("two apps: %v", err)
	}
}
