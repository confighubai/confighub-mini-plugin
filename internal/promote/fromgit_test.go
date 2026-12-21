package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLeavesUseThePathsCubsFunctionsTake(t *testing.T) {
	docs, err := documents([]byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: shop
  labels:
    app.kubernetes.io/name: api
spec:
  replicas: 2
  template:
    spec:
      containers:
      - name: api
        env:
        - name: LOG_LEVEL
          value: info
`))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	leaves(docs[0], "", got)
	for path, want := range map[string]any{
		"spec.replicas": 2,
		"metadata.labels.app~1kubernetes~1io/name":    "api",
		"spec.template.spec.containers.0.env.0.value": "info",
		"spec.template.spec.containers.0.name":        "api",
	} {
		if got[path] != want {
			t.Errorf("%s = %v, want %v", path, got[path], want)
		}
	}
	if typ, id := identity(docs[0]); typ != "apps/v1/Deployment" || id != "apps/v1/Deployment shop/api" {
		t.Errorf("identity = %q, %q", typ, id)
	}
}

func TestObjectsInLeavesSecretsOut(t *testing.T) {
	objs, err := objectsIn([]byte(`apiVersion: v1
kind: Secret
metadata: {name: webhook, namespace: es}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: settings}
data: {a: "1"}
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 1 {
		t.Fatalf("objects = %v, want the ConfigMap alone", objs)
	}
	if _, ok := objs["v1/ConfigMap settings"]; !ok {
		t.Fatalf("objects = %v", objs)
	}
}

func TestEachValueIsCreditedToTheCommitThatChangedIt(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		out, err := git(dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	write := func(replicas, level string) {
		doc := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api, namespace: shop}\nspec:\n  replicas: " + replicas +
			"\n  template:\n    spec:\n      containers:\n      - name: api\n        env:\n        - {name: LOG_LEVEL, value: " + level + "}\n"
		if err := os.WriteFile(filepath.Join(dir, "api.yaml"), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	commit := func(who, why string) string {
		run("add", "-A")
		run("-c", "user.name="+who, "-c", "user.email=x@example.com", "commit", "-qm", why)
		return run("rev-parse", "--short", "HEAD")
	}
	write("2", "info")
	since := commit("Dan", "From the hub")
	write("3", "info")
	launch := commit("Sam", "3 replicas for the launch")
	write("3", "debug")
	commit("Priya", "debug logs")

	h := fileHistory(dir, since, "api.yaml")
	id := "apps/v1/Deployment shop/api"
	if by := h.changed(id, "spec.replicas", 2); by[0] != launch || by[2] != "3 replicas for the launch" {
		t.Errorf("replicas credited to %v, want %s", by, launch)
	}
	if by := h.changed(id, "spec.template.spec.containers.0.env.0.value", "info"); by[1] != "Priya" {
		t.Errorf("LOG_LEVEL credited to %v, want Priya's commit", by)
	}
}
