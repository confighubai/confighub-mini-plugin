package promote

import (
	"path/filepath"
	"strings"
	"testing"
)

// A transformer of Kustomize's own, a LabelTransformer configured in a file
// of the checkout, renders from nothing but the checkout: adopt reads what it
// does as values. One that reads a file, or a plugin, is still refused.
func TestAdoptTakesKustomizesOwnTransformers(t *testing.T) {
	needsRenderer(t)
	for _, c := range []struct{ name, config, refusal string }{
		{"a LabelTransformer", "apiVersion: builtin\nkind: LabelTransformer\nmetadata: {name: labels}\nlabels: {environment: production}\nfieldSpecs:\n- {path: metadata/labels, create: true}\n", ""},
		{"a plugin", "apiVersion: example.invalid/v1\nkind: Labeller\nmetadata: {name: labels}\n", "Kustomize transformers is outside this round trip: overlays/prod/kustomization.yaml sets it"},
		{"a built-in patch read from a file", "apiVersion: builtin\nkind: PatchTransformer\nmetadata: {name: patch}\npath: patch.yaml\n", "Kustomize transformers is outside this round trip"},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := plainKustomizeApp()
			files[prodKustomization] += "transformers: [labels.yaml]\n"
			files["overlays/prod/labels.yaml"] = c.config
			files["overlays/prod/patch.yaml"] = "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\nspec: {replicas: 3}\n"
			dir := filepath.Join(t.TempDir(), "api")
			writeInput(t, dir, kustomizeInput{Files: files})
			copies := map[string]string{"base": rendered(t, filepath.Join(dir, "base")), "staging": rendered(t, filepath.Join(dir, "overlays/staging"))}
			if c.refusal == "" {
				copies["live"] = rendered(t, filepath.Join(dir, "overlays/prod"))
			}
			cub, log := hubStandIn(t, "api", copies)
			var err error
			said := capture(t, func() { err = Adopt(cub, []string{dir, "--name", "api"}) })
			if c.refusal == "" {
				if err != nil {
					t.Fatalf("refused: %v\n%s", err, said)
				}
				if calls := strings.Join(hubWrites(t, log), "\n"); !strings.Contains(calls, "--space api-live --toolchain Kubernetes/YAML --protect --change-desc api's live, from overlays/prod --resource Deployment/api -- set-string-path apps/v1/Deployment metadata.labels.environment production") {
					t.Errorf("the label is not live's own:\n%s", calls)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.refusal) {
				t.Fatalf("want the refusal %q, got %v\n%s", c.refusal, err, said)
			}
			if w := hubWrites(t, log); len(w) > 0 {
				t.Errorf("refused after the hub was changed: %q", w)
			}
		})
	}
}
