package journal

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each field set on the cluster by someone other than the GitOps tool and
// Kubernetes is listed, with who, and whether Git sets it otherwise or not at
// all; the GitOps tool's own fields and an unchanged value are not.
func TestDriftListsWhatGitDoesNotSay(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	manifest := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api, namespace: shop}\nspec:\n  replicas: 2\n  template:\n    spec:\n      containers:\n      - name: api\n        image: shop/api:1.0\n"
	if err := os.WriteFile(filepath.Join(dir, "api.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	live := `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"api","namespace":"shop","managedFields":[
 {"manager":"argocd-controller","operation":"Apply","time":"2026-10-25T07:00:00Z","fieldsV1":{"f:spec":{"f:replicas":{},"f:template":{"f:spec":{"f:containers":{"k:{\"name\":\"api\"}":{".":{},"f:name":{},"f:image":{}}}}}}}},
 {"manager":"kubectl","operation":"Update","subresource":"scale","time":"2026-10-25T08:00:00Z","fieldsV1":{"f:spec":{"f:replicas":{}}}},
 {"manager":"kubectl-edit","operation":"Update","time":"2026-10-25T08:05:00Z","fieldsV1":{"f:spec":{"f:template":{"f:spec":{"f:containers":{"k:{\"name\":\"api\"}":{"f:env":{".":{},"k:{\"name\":\"LOG_LEVEL\"}":{".":{},"f:name":{},"f:value":{}}}}}}}}}},
 {"manager":"horizontal-pod-autoscaler-controller","operation":"Update","time":"2026-10-25T08:10:00Z","fieldsV1":{"f:metadata":{"f:annotations":{"f:autoscaling/last-scale":{}}}}},
 {"manager":"kube-controller-manager","operation":"Update","subresource":"status","time":"2026-10-25T08:00:00Z","fieldsV1":{"f:status":{"f:replicas":{}}}}]},
 "spec":{"replicas":4,"template":{"spec":{"containers":[{"name":"api","image":"shop/api:1.0","env":[{"name":"LOG_LEVEL","value":"debug"}]}]}}}}`
	// The live object's own annotations, for the controller's field.
	live = strings.Replace(live, `"namespace":"shop","managedFields"`, `"namespace":"shop","annotations":{"autoscaling/last-scale":"4"},"managedFields"`, 1)
	if err := os.WriteFile(filepath.Join(bin, "live.json"), []byte(live), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte("#!/bin/sh\ncat \""+filepath.Join(bin, "live.json")+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	var out bytes.Buffer
	if err := Drift([]string{"--dir", dir}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"Deployment shop/api spec.replicas: 4, differs, Git says 2",
		"set by hand, kubectl (Update)",
		"spec.template.spec.containers[name=api].env[name=LOG_LEVEL].value: \"debug\", not in Git",
		"set by hand, kubectl-edit",
		"metadata.annotations.autoscaling/last-scale: \"4\", not in Git",
		"set by a controller, HPA",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("want %q in:\n%s", want, text)
		}
	}
	for _, not := range []string{"image", "status.replicas", "argocd-controller"} {
		if strings.Contains(text, not) {
			t.Errorf("%q should not be listed:\n%s", not, text)
		}
	}
}
