package promote

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadSaysWhichSecretsItLeftOut(t *testing.T) {
	out := `Dry run: nothing was written.
Space grafana-base (Create)
  linked    a -> b (selector)
  Create    rel-grafana

Note: 1 Secret(s) were NOT uploaded. Apply them out-of-band:
  - rel-grafana (vendor)

Something else
`
	got := strings.Join(uploadAccount(out), "\n")
	for _, want := range []string{"Space grafana-base", "Create    rel-grafana", "1 Secret(s) were NOT uploaded", "- rel-grafana (vendor)"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	for _, not := range []string{"linked", "Something else", "Dry run"} {
		if strings.Contains(got, not) {
			t.Errorf("%q should not be shown:\n%s", not, got)
		}
	}
}

func TestAFullHubIsSaidPlainly(t *testing.T) {
	err := hubError(errors.New("Failed: HTTP 403 for req abc: exceeded maximum quota for entity type Link"))
	if !strings.Contains(err.Error(), "this hub holds as many Links as it can") || strings.Contains(err.Error(), "quota") {
		t.Errorf("got %q", err)
	}
}

func TestAKeptListElementIsFoundInTheMutations(t *testing.T) {
	got := keptElements(`Locally overridden (preserved during merges):
Resource: apps/v1/Deployment vendor/rel-metrics-server
  ~ [Update] spec.template.spec.containers.?name=metrics-server.args.?~h=19137b37,~i=--metric-resolution,~p=d7aa,~n=^,~l=5  (#2)
  ~ [Update] spec.replicas  (#3)

Eligible for upstream merges:
Resource: apps/v1/Deployment vendor/rel-metrics-server
  ~ [Update] spec.template.spec.containers.?name=x.args.?~h=1,~i=--not-kept  (#1)
`)
	if len(got) != 1 || got[0].resource != "apps/v1/Deployment rel-metrics-server" || got[0].id != "--metric-resolution" ||
		!strings.HasPrefix(got[0].path, "spec.template.spec.containers.?name=metrics-server.args.") {
		t.Errorf("got %+v", got)
	}
}

// A gated Component's files are asked for value by value: each value is named
// by its resource, and the files are those of the folders named, leaving out
// hidden folders such as .git.
func TestProposeFilesHelpers(t *testing.T) {
	for path, want := range map[string]string{"Deployment/api/spec.replicas": "Deployment/api/", "LOG_LEVEL": "", "Service/web/spec.ports[0].port": "Service/web/"} {
		if got := resourceOf(path); got != want {
			t.Errorf("resourceOf(%q) = %q, want %q", path, got, want)
		}
	}
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "k8s", ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "k8s", "app.yaml"), []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec:\n  replicas: 2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "k8s", ".git", "HEAD"), []byte("ref\n"), 0o644)
	files, err := filesIn([]string{filepath.Join(dir, "k8s")})
	if err != nil || len(files) != 1 || filepath.Base(files[0]) != "app.yaml" {
		t.Errorf("filesIn = %v, %v", files, err)
	}
	if !fileHasResource(files, "Deployment/api/") || fileHasResource(files, "Service/web/") {
		t.Error("fileHasResource")
	}
}
