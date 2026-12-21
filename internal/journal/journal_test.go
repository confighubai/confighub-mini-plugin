package journal

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDiffKubernetes(t *testing.T) {
	before := []byte(`apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  replicas: 2
  template:
    spec:
      containers:
      - name: api
        image: shop/api:1.4
        env:
        - {name: DB_PASSWORD, value: old}
---
apiVersion: v1
kind: Secret
metadata: {name: db}
stringData: {url: postgres://a}
`)
	after := []byte(`apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  replicas: 3
  template:
    spec:
      containers:
      - name: redis
        image: redis:7
      - name: api
        image: shop/api:1.4
        env:
        - {name: DB_PASSWORD, value: new}
---
apiVersion: v1
kind: Secret
metadata: {name: db}
stringData: {url: postgres://b}
`)
	got, ok := Diff("deploy/api.yaml", before, after)
	if !ok {
		t.Fatal("not read as values")
	}
	want := []Value{
		{Path: "Deployment/api/spec.replicas", Old: "2", New: "3"},
		{Path: "Deployment/api/spec.template.spec.containers[api].env[DB_PASSWORD].value", Hidden: true},
		{Path: "Deployment/api/spec.template.spec.containers[redis].image", New: "redis:7"},
		{Path: "Deployment/api/spec.template.spec.containers[redis].name", New: "redis"},
		{Path: "Secret/db/stringData.url", Hidden: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestDiffSettings(t *testing.T) {
	got, ok := Diff(".env", []byte("MODEL=small\nAPI_KEY=abc\n# note\nTIMEOUT=60\n"), []byte("MODEL=large\nAPI_KEY=def\nTIMEOUT=60\nCACHE=on\n"))
	want := []Value{{Path: "API_KEY", Hidden: true}, {Path: "CACHE", New: "on"}, {Path: "MODEL", Old: "small", New: "large"}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestKind(t *testing.T) {
	for path, want := range map[string]string{
		"charts/shop/values-prod.yaml": "Helm values", "CLAUDE.md": "Agent configuration", ".claude/settings.json": "Agent configuration",
		"package-lock.json": "", "main.go": "", "README.md": "", ".env.local": "Settings file", "infra/prod.tfvars": "Terraform variables",
		".github/workflows/ci.yml": "GitHub Actions workflow", "config/app.toml": "Settings file",
	} {
		if got := Kind(path, nil); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	if Kind("k8s/api.yaml", []byte("apiVersion: v1\nkind: Service\n")) != "Kubernetes" {
		t.Error("a Kubernetes file")
	}
	// Known config JSON files are tracked; plain app data JSON files and
	// top-level JSON arrays (e.g. stalls.json) are not.
	for _, cfgJSON := range []string{
		"app-config.json", "config.json", "settings.json", "vercel.json",
		"wrangler.json", "tsconfig.json", "vite.config.json", "features.json",
		"flags.json", "config/production.json",
	} {
		if got := Kind(cfgJSON, []byte(`{"cache": true}`)); got != "JSON" {
			t.Errorf("Kind(%q) = %q, want JSON", cfgJSON, got)
		}
	}
	stalls := []byte(`[{"name": "Green Acre Produce", "category": "produce"}]`)
	for path, data := range map[string][]byte{
		"stalls.json":        stalls,
		"data/stalls.json":   stalls,
		"config/stalls.json": stalls, // top-level JSON array is data, not config
		"users.json":         []byte(`{"alice": {"role": "buyer"}}`),
		"products.json":      []byte(`{"sku": "apple"}`),
	} {
		if got := Kind(path, data); got != "" {
			t.Errorf("Kind(%q) = %q, want empty (app data, not config)", path, got)
		}
	}
	// package.json with only boilerplate metadata is ignored; real config keys are kept.
	boilerplatePkg := []byte(`{"name":"greeter","version":"1.0.0","description":"demo","type":"module","main":"server.js","scripts":{"start":"node server.js"},"dependencies":{"express":"^4.18.2"}}`)
	if got := Kind("package.json", boilerplatePkg); got != "" {
		t.Errorf("Kind(package.json boilerplate) = %q, want empty", got)
	}
	if flat, ok := Flat("package.json", boilerplatePkg); !ok || len(flat) != 0 {
		t.Errorf("Flat(package.json boilerplate) = %v, %v; want empty map, true", flat, ok)
	}
	configPkg := []byte(`{"name":"greeter","version":"1.0.0","scripts":{"start":"node server.js"},"config":{"cacheSeconds":30}}`)
	if got := Kind("package.json", configPkg); got != "JSON" {
		t.Errorf("Kind(package.json with config) = %q, want JSON", got)
	}
	flat, ok := Flat("package.json", configPkg)
	if !ok || flat["config.cacheSeconds"] != "30" || len(flat) != 1 {
		t.Errorf("Flat(package.json with config) = %v, %v; want only config.cacheSeconds=30", flat, ok)
	}
}

func TestScrub(t *testing.T) {
	got := scrub("Moved DATABASE_PASSWORD=hunter2 to a Secret; token ghp_abcdefghijklmnopqrstuvwx1234 and api_key: \"s3cr3t\" rotated", nil)
	for _, leaked := range []string{"hunter2", "ghp_abc", "s3cr3t"} {
		if strings.Contains(got, leaked) {
			t.Errorf("%q left in %q", leaked, got)
		}
	}
	if !strings.Contains(got, "DATABASE_PASSWORD=(credential)") {
		t.Errorf("the name should stay: %q", got)
	}
}

func TestCommands(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	got := Commands(`cd k8s && kubectl -n shop get deploy api -o yaml 2>&1 | grep image; KUBECONFIG=x kubectl --context prod scale deploy/api --replicas=3 && helm template x ./chart && go test ./... && kubectl --help`)
	want := []Command{
		{Tool: "kubectl", Command: "kubectl -n shop get deploy api -o yaml", Target: "namespace shop"},
		{Tool: "kubectl", Command: "kubectl --context prod scale deploy/api --replicas=3", Target: "prod", Changes: true, Values: []Value{{Path: "Deployment/api/spec.replicas", New: "3"}}},
		{Tool: "helm", Command: "helm template x ./chart"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestReasonNames(t *testing.T) {
	cs := []changed{{"api.yaml", "Deployment/api/spec.template.spec.containers[api].resources.limits.memory"},
		{"api.yaml", "Deployment/api/spec.template.spec.containers[api].resources.requests.memory"}, {".env", "CACHE"}}
	got := readReasons("memory: guess\n- `Deployment/api/containers[api].resources.limits.memory`: room for the peak\nCACHE — the sale", cs)
	if got[cs[1]] != "" {
		t.Errorf("an ambiguous short name was used: %v", got)
	}
	if got[cs[0]] != "room for the peak" {
		t.Errorf("a shortened name was not read: %v", got)
	}
	if got[cs[2]] != "the sale" {
		t.Errorf("CACHE: %v", got)
	}
	got = readReasons("api.yaml Deployment/api/spec.template.spec.containers[api].resources.limits.memory: room for the peak", cs)
	if got[cs[0]] != "room for the peak" || got[cs[1]] != "" {
		t.Errorf("full name: %v", got)
	}
}

func TestFitsPath(t *testing.T) {
	mem := "Deployment/api/spec.template.spec.containers[api].resources.limits.memory"
	env := "Deployment/api/spec.template.spec.containers[worker].env[WORKER_CONCURRENCY].value"
	for _, c := range []struct {
		name, path string
		want       bool
	}{
		{"Deployment/api/containers/api/resources.limits.memory", mem, true},
		{"containers[api].resources.limits.memory", mem, true},
		{"limits.memory", mem, true},
		{"memory", mem, true},
		{"Deployment/web/resources.limits.memory", mem, false},
		{"requests.memory", mem, false},
		{"WORKER_CONCURRENCY", env, true},
		{"CONCURRENCY", env, false},
		{"replicas", "Deployment/api/spec.replicas", true},
		{"LOG_LEVEL", "LOG_LEVEL", true},
	} {
		if got := fitsPath(c.name, c.path); got != c.want {
			t.Errorf("fitsPath(%q, %q) = %v", c.name, c.path, got)
		}
	}
}

func TestScriptCommands(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "scripts", "hotfix.sh"), []byte("#!/bin/sh\n# kubectl delete everything (a comment)\nkubectl -n shop set env deployment/api LOG_LEVEL=debug\nkubectl -n shop scale deployment/api --replicas=5\n"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "api.yaml"), []byte("# kubectl scale in a comment\nreplicas: 2\n"), 0o644)
	got := ScriptCommands("./scripts/hotfix.sh && sed -i 's/2/3/' api.yaml", root, root)
	if len(got) != 2 || got[0].Via != "./scripts/hotfix.sh" || !got[1].Changes || !strings.Contains(got[1].Command, "--replicas=5") {
		t.Errorf("got %+v", got)
	}
}

func TestCommandShapes(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	for line, want := range map[string]string{
		`bash -c "kubectl -n shop scale deploy/api --replicas=3"`:            "kubectl -n shop scale deploy/api --replicas=3",
		`env KUBECONFIG=/tmp/k kubectl -n shop scale deploy/api --replicas=3`: "kubectl -n shop scale deploy/api --replicas=3",
		`echo deploy/api | xargs -n 1 kubectl -n shop rollout restart`:        "kubectl -n shop rollout restart",
		`timeout 30 kubectl -n shop delete pod api-0`:                         "kubectl -n shop delete pod api-0",
		`sh -c 'helm upgrade shop ./chart'`:                                   "helm upgrade shop ./chart",
	} {
		var found []string
		for _, c := range Commands(line) {
			if c.Changes {
				found = append(found, c.Command)
			}
		}
		if len(found) != 1 || found[0] != want {
			t.Errorf("%s: got %q", line, found)
		}
	}
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "Makefile"), []byte("build:\n\tgo build ./...\nscale:\n\t@kubectl -n shop scale deploy/api --replicas=4\n"), 0o644)
	got := MakeCommands("make scale", root, root)
	if len(got) != 1 || got[0].Via != "make scale" || !got[0].Changes {
		t.Errorf("make: %+v", got)
	}
}
