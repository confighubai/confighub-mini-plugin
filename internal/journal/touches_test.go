package journal

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A pull request that raises production's replicas: the review says what the
// change touches, and holds it where an autoscaler, a disruption budget or a
// quota in the repository says it will not work.
func TestReviewSaysWhatAChangeTouches(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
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
	git := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git("init", "-q", "-b", "main")
	write("base/deployment.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: payments\nspec:\n  replicas: 2\n  selector: {matchLabels: {app: payments}}\n  template:\n    metadata: {labels: {app: payments, tier: api}}\n    spec:\n      containers:\n        - name: payments\n          image: shop/payments:1.0\n          resources: {requests: {cpu: 500m, memory: 256Mi}}\n")
	write("base/hpa.yaml", "apiVersion: autoscaling/v2\nkind: HorizontalPodAutoscaler\nmetadata:\n  name: payments\nspec:\n  scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: payments}\n  minReplicas: 2\n  maxReplicas: 4\n")
	write("base/pdb.yaml", "apiVersion: policy/v1\nkind: PodDisruptionBudget\nmetadata:\n  name: payments\nspec:\n  minAvailable: 2\n  selector: {matchLabels: {app: payments}}\n")
	write("base/other-pdb.yaml", "apiVersion: policy/v1\nkind: PodDisruptionBudget\nmetadata:\n  name: search\nspec:\n  minAvailable: 9\n  selector: {matchLabels: {app: search}}\n")
	write("base/kustomization.yaml", "resources: [deployment.yaml, hpa.yaml, pdb.yaml, other-pdb.yaml]\n")
	write("overlays/prod/kustomization.yaml", "namespace: shop\nresources: [../../base]\npatches: [{path: replicas.yaml}]\n")
	write("overlays/prod/replicas.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: payments\nspec:\n  replicas: 2\n")
	write("namespaces/quota.yaml", "apiVersion: v1\nkind: ResourceQuota\nmetadata:\n  name: shop\n  namespace: shop\nspec:\n  hard: {requests.cpu: \"2\", requests.memory: 4Gi}\n")
	write(".github/CODEOWNERS", "* @platform\n/overlays/prod/ @payments @platform\n")
	git("add", "-A")
	git("commit", "-qm", "payments")
	git("checkout", "-qb", "upscale")
	write("overlays/prod/replicas.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: payments\nspec:\n  replicas: 6\n")

	var out bytes.Buffer
	if err := Review([]string{"--dir", root}, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if os.Getenv("SHOW_TOUCHES") != "" {
		t.Log(got)
	}
	for _, want := range []string{
		"What this change touches",
		"Deployment/payments in overlays/prod/replicas.yaml: spec.replicas 2 → 6",
		"HOLD. 6 replicas will not hold: HorizontalPodAutoscaler payments keeps payments between 2 and 4",
		"applies: PodDisruptionBudget payments (base/pdb.yaml) keeps 2 of its pods running",
		"HOLD. 6 replicas of payments ask for 3 requests.cpu, and ResourceQuota shop allows 2 in namespace shop",
		"applies: ResourceQuota shop (namespaces/quota.yaml) allows 4Gi requests.memory in namespace shop; 6 replicas ask for 1.5Gi",
		"owners: @payments, @platform (CODEOWNERS)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "PodDisruptionBudget search") {
		t.Errorf("a disruption budget for other pods is named:\n%s", got)
	}

	// Down to one replica: the disruption budget can let no pod go.
	write("overlays/prod/replicas.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: payments\nspec:\n  replicas: 1\n")
	out.Reset()
	if err := Review([]string{"--dir", root, "--markdown"}, &out); err != nil {
		t.Fatal(err)
	}
	got = out.String()
	for _, want := range []string{"#### What this change touches", "> **HOLD.** with 1 replicas and PodDisruptionBudget payments keeping 2 running, no pod can be evicted", "> **HOLD.** 1 replicas will not hold"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "requests.cpu, and ResourceQuota") {
		t.Errorf("one replica held for the quota:\n%s", got)
	}

	// Each pod asking for more CPU, at the replicas it has: the quota holds it.
	write("overlays/prod/replicas.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: payments\nspec:\n  replicas: 2\n")
	write("base/deployment.yaml", strings.Replace(mustRead(t, filepath.Join(root, "base/deployment.yaml")), "cpu: 500m", "cpu: 1500m", 1))
	out.Reset()
	if err := Review([]string{"--dir", root}, &out); err != nil {
		t.Fatal(err)
	}
	if got = out.String(); !strings.Contains(got, "HOLD. 2 replicas of payments ask for 3 requests.cpu") {
		t.Errorf("a raised CPU request not held for the quota:\n%s", got)
	}
}

func mustRead(t *testing.T, path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCodeOwnersPatterns(t *testing.T) {
	for _, c := range []struct {
		pattern, file string
		match         bool
	}{
		{"*", "a/b.yaml", true},
		{"*.yaml", "deep/x/b.yaml", true},
		{"/overlays/prod/", "overlays/prod/r.yaml", true},
		{"/overlays/prod/", "x/overlays/prod/r.yaml", false},
		{"overlays/prod", "overlays/prod/r.yaml", true},
		{"prod/", "overlays/prod/r.yaml", true},
		{"docs/**/*.md", "docs/a/b/c.md", true},
		{"/base/*.yaml", "base/x/y.yaml", false},
	} {
		if got := ownersMatch(c.pattern, c.file); got != c.match {
			t.Errorf("%s on %s: %v", c.pattern, c.file, got)
		}
	}
}
