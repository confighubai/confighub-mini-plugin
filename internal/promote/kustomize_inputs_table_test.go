package promote

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A Kustomize input is one kustomization field or feature, in the smallest
// repository that uses it. Adopt has to do one of two things with each: hold
// copies that are what kustomize renders, or refuse by name and leave nothing
// in the hub. Want names which; Refusal is what a refusal has to say.
type kustomizeInput struct {
	Name, Field, Where string
	Files              map[string]string
	Want, Refusal      string
	// Copies is each copy with the folder it is of, where they are not the
	// plain app's: base, overlays/staging and overlays/prod.
	Copies [][2]string
	// OnlyOnHub says the refusal comes from the hub, part way through: a
	// stand-in for the hub would not refuse it.
	OnlyOnHub bool
}

// The plain app every input starts from: a base, a staging overlay and a prod
// overlay, each overlay setting only its namespace.
func plainKustomizeApp() map[string]string {
	return map[string]string{
		"base/kustomization.yaml": "resources: [deployment.yaml, service.yaml, configmap.yaml]\n",
		"base/deployment.yaml": `apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  replicas: 2
  selector: {matchLabels: {app: api}}
  template:
    metadata: {labels: {app: api}}
    spec:
      containers:
      - name: api
        image: registry.k8s.io/pause:3.9
        envFrom: [{configMapRef: {name: api-config}}]
`,
		"base/service.yaml":                   "apiVersion: v1\nkind: Service\nmetadata: {name: api}\nspec:\n  selector: {app: api}\n  ports: [{port: 80, targetPort: 8080}]\n",
		"base/configmap.yaml":                 "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-config}\ndata: {LOG_LEVEL: info}\n",
		"overlays/staging/kustomization.yaml": "namespace: shop-staging\nresources: [../../base]\n",
		"overlays/prod/kustomization.yaml":    "namespace: shop\nresources: [../../base]\n",
	}
}

const prodKustomization = "overlays/prod/kustomization.yaml"

func kustomizeInputs() []kustomizeInput {
	prod := func(name, field, more string, want, refusal string, extra ...string) kustomizeInput {
		files := plainKustomizeApp()
		files[prodKustomization] += more
		for i := 0; i+1 < len(extra); i += 2 {
			files[extra[i]] = extra[i+1]
		}
		return kustomizeInput{Name: name, Field: field, Where: "the prod overlay", Files: files, Want: want, Refusal: refusal}
	}
	patch := func(name, what, body, want, refusal string) kustomizeInput {
		return prod(name, "patches ("+what+")", "patches:\n- path: patch.yaml\n", want, refusal, "overlays/prod/patch.yaml", body)
	}
	deployment := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api}\n"
	inputs := []kustomizeInput{
		prod("namespace", "namespace", "", "carried", ""),
		prod("namePrefix", "namePrefix", "namePrefix: production-\n", "carried", ""),
		prod("nameSuffix", "nameSuffix", "nameSuffix: -production\n", "carried", ""),
		prod("commonLabels", "commonLabels", "commonLabels: {tier: prod}\n", "carried", ""),
		prod("labels", "labels", "labels:\n- pairs: {app.kubernetes.io/part-of: shop}\n  includeSelectors: false\n", "carried", ""),
		prod("commonAnnotations", "commonAnnotations", "commonAnnotations: {example.com/owner: team-a}\n", "carried", ""),
		prod("images", "images", "images:\n- name: registry.k8s.io/pause\n  newTag: \"3.10\"\n", "carried", ""),
		prod("replicas", "replicas", "replicas:\n- name: api\n  count: 5\n", "carried", ""),
		patch("patch-value", "a strategic merge patch that changes values", deployment+"spec:\n  replicas: 3\n---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-config}\ndata: {LOG_LEVEL: warn}\n", "carried", ""),
		prod("patch-inline-json", "patches (an inline JSON patch that replaces a value)", "patches:\n- target: {kind: ConfigMap, name: api-config}\n  patch: |-\n    - {op: replace, path: /data/LOG_LEVEL, value: warn}\n", "carried", ""),
		patch("patch-new-key", "a patch that adds a key to a ConfigMap", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-config}\ndata: {FEATURE_NEW_CHECKOUT: \"true\", example.com/mode: fast}\n", "carried", ""),
		patch("patch-text-values", "a patch that sets text of several lines, empty text and text that reads as a flag", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-config}\ndata:\n  NOTES: |\n    first: line\n    # second line\n  EMPTY: \"\"\n  FLAG: --verbose\n  QUOTED: 'it''s \"quoted\"'\n", "carried", ""),
		patch("patch-number-types", "a patch that sets whole numbers and true or false", deployment+"spec:\n  minReadySeconds: 10\n  template:\n    spec:\n      hostNetwork: true\n      terminationGracePeriodSeconds: 45\n", "carried", ""),
		patch("patch-fraction", "a patch that sets a fraction, cpu: 0.5", deployment+"spec:\n  template:\n    spec:\n      containers:\n      - name: api\n        resources: {limits: {cpu: 0.5}}\n", "carried", ""),
		patch("patch-value-type", "a patch that changes only a value's type, the number 8080 to the text \"8080\"", "apiVersion: v1\nkind: Service\nmetadata: {name: api}\nspec:\n  ports:\n  - port: 80\n    targetPort: \"8080\"\n", "carried", ""),
		prod("patch-list-of-values", "patches (a JSON patch that changes an element of a list of plain values, a container's args)", "patches:\n- target: {kind: Deployment, name: api}\n  patch: |-\n    - {op: replace, path: /spec/template/spec/containers/0/args/0, value: \"-text=production\"}\n", "carried", "",
			"base/deployment.yaml", plainKustomizeApp()["base/deployment.yaml"]+"        args: [\"-text=base\", --verbose]\n"),
		patch("patch-adds-list", "a patch that adds a list the base does not have, environment variables", deployment+"spec:\n  template:\n    spec:\n      containers:\n      - name: api\n        env:\n        - {name: MODE, value: production}\n        - {name: REGION, value: eu}\n", "carried", ""),
		patch("patch-adds-container", "a patch that makes a list longer, a second container", deployment+"spec:\n  template:\n    spec:\n      containers:\n      - name: sidecar\n        image: registry.k8s.io/pause:3.10\n", "refused", "makes the list spec.template.spec.containers of Deployment/api longer"),
		patch("patch-empty-map", "a patch that adds an empty map, securityContext: {}", deployment+"spec:\n  template:\n    spec:\n      securityContext: {}\n", "refused", "adds spec.template.spec.securityContext to Deployment/api as an empty map"),
		prod("patch-removes-field", "patches (a JSON patch that removes a field)", "patches:\n- target: {kind: ConfigMap, name: api-config}\n  patch: |-\n    - {op: remove, path: /data/LOG_LEVEL}\n", "refused", "takes data.LOG_LEVEL out of ConfigMap/api-config"),
		patch("patch-null-removes-field", "a strategic merge patch that sets a field to null, which removes it", deployment+"spec:\n  replicas: null\n", "refused", "takes spec.replicas out of Deployment/api"),
		patch("patch-deletes-resource", "a patch with $patch: delete, which leaves a resource out", "apiVersion: v1\nkind: Service\nmetadata: {name: api}\n$patch: delete\n", "refused", "leaves out Service/api"),
		prod("patchesStrategicMerge", "patchesStrategicMerge", "patchesStrategicMerge:\n- patch.yaml\n", "carried", "", "overlays/prod/patch.yaml", deployment+"spec:\n  replicas: 3\n"),
		prod("patchesJson6902", "patchesJson6902", "patchesJson6902:\n- target: {version: v1, kind: ConfigMap, name: api-config}\n  patch: |-\n    - {op: replace, path: /data/LOG_LEVEL, value: warn}\n", "carried", ""),
		prod("resource-added", "resources (a file only the overlay has)", "", "carried", "", prodKustomization, "namespace: shop\nresources: [../../base, extra.yaml]\n",
			"overlays/prod/extra.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: production-only}\ndata: {FEATURE: enabled}\n"),
		prod("components", "components (one that sets a label)", "components: [../../components/labels]\n", "carried", "",
			"components/labels/kustomization.yaml", "apiVersion: kustomize.config.k8s.io/v1alpha1\nkind: Component\nlabels:\n- pairs: {tier: prod}\n"),
		prod("component-adds-resource", "components (one that adds a resource)", "components: [../../components/pdb]\n", "carried", "",
			"components/pdb/kustomization.yaml", "apiVersion: kustomize.config.k8s.io/v1alpha1\nkind: Component\nresources: [pdb.yaml]\n",
			"components/pdb/pdb.yaml", "apiVersion: policy/v1\nkind: PodDisruptionBudget\nmetadata: {name: api}\nspec:\n  minAvailable: 1\n  selector: {matchLabels: {app: api}}\n"),
		prod("configMapGenerator-overlay-only", "configMapGenerator (a ConfigMap only the overlay generates)", "configMapGenerator:\n- name: prod-flags\n  literals: [CANARY=off]\n", "carried", ""),
		prod("replacements", "replacements", "replacements:\n- source: {kind: ConfigMap, name: api-config, fieldPath: data.LOG_LEVEL}\n  targets:\n  - select: {kind: Deployment, name: api}\n    fieldPaths: [spec.template.metadata.labels.log-level]\n    options: {create: true}\n", "carried", ""),
		prod("buildMetadata", "buildMetadata", "buildMetadata: [originAnnotations, managedByLabel]\n", "carried", ""),
		prod("helmCharts", "helmCharts", "helmCharts: [{name: unknown, repo: https://example.invalid/charts, version: \"1\"}]\n", "refused", "helmCharts"),
		prod("generators", "generators", "generators: [generator.yaml]\n", "refused", "generators", "overlays/prod/generator.yaml", "apiVersion: example.invalid/v1\nkind: Made\nmetadata: {name: made}\n"),
		prod("transformers", "transformers (a plugin)", "transformers: [transformer.yaml]\n", "refused", "transformers", "overlays/prod/transformer.yaml", "apiVersion: example.invalid/v1\nkind: Prefixer\nmetadata: {name: prefix}\nprefix: production-\n"),
		prod("transformers-builtin", "transformers (Kustomize's own, a LabelTransformer)", "transformers: [labels.yaml]\n", "carried", "", "overlays/prod/labels.yaml", "apiVersion: builtin\nkind: LabelTransformer\nmetadata: {name: labels}\nlabels: {environment: production}\nfieldSpecs:\n- {path: metadata/labels, create: true}\n"),
		prod("validators", "validators", "validators: [validator.yaml]\n", "refused", "validators", "overlays/prod/validator.yaml", "apiVersion: example.invalid/v1\nkind: Checked\nmetadata: {name: checked}\n"),
		prod("remote-base", "resources (a base named by a URL)", "", "refused", "remote or invalid Kustomize input", prodKustomization, "resources: [https://example.invalid/base]\n"),
	}
	// Inputs that change the base, or the staging overlay.
	generated := plainKustomizeApp()
	delete(generated, "base/configmap.yaml")
	generated["base/kustomization.yaml"] = "resources: [deployment.yaml, service.yaml]\nconfigMapGenerator:\n- name: api-config\n  literals: [LOG_LEVEL=info]\n"
	inputs = append(inputs, kustomizeInput{Name: "configMapGenerator-base", Field: "configMapGenerator", Where: "the base", Files: generated, Want: "carried"})
	merged := map[string]string{}
	for p, v := range generated {
		merged[p] = v
	}
	merged["overlays/staging/kustomization.yaml"] += "configMapGenerator:\n- name: api-config\n  behavior: merge\n  literals: [LOG_LEVEL=debug]\n"
	inputs = append(inputs, kustomizeInput{Name: "configMapGenerator-merge", Field: "configMapGenerator (behavior: merge)", Where: "the staging overlay", Files: merged, Want: "carried"})
	fixed := map[string]string{}
	for p, v := range merged {
		fixed[p] = v
	}
	fixed[prodKustomization] += "generatorOptions: {disableNameSuffixHash: true}\nconfigMapGenerator:\n- name: api-config\n  behavior: merge\n  literals: [LOG_LEVEL=warn]\n"
	inputs = append(inputs, kustomizeInput{Name: "generatorOptions", Field: "generatorOptions (disableNameSuffixHash, in one overlay only)", Where: "the prod overlay", Files: fixed, Want: "carried"})
	secret := plainKustomizeApp()
	secret["base/kustomization.yaml"] += "secretGenerator:\n- name: api-db\n  literals: [password=example]\n"
	secret["base/deployment.yaml"] = strings.Replace(secret["base/deployment.yaml"], "envFrom: [{configMapRef: {name: api-config}}]", "envFrom: [{configMapRef: {name: api-config}}, {secretRef: {name: api-db}}]", 1)
	inputs = append(inputs, kustomizeInput{Name: "secretGenerator-base", Field: "secretGenerator", Where: "the base", Files: secret, Want: "carried"})
	scoped := plainKustomizeApp()
	scoped["base/kustomization.yaml"] = "resources: [deployment.yaml, service.yaml, configmap.yaml, rbac.yaml]\n"
	scoped["base/rbac.yaml"] = "apiVersion: v1\nkind: ServiceAccount\nmetadata: {name: api}\n---\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: {name: api-reader}\nrules:\n- {apiGroups: [\"\"], resources: [configmaps], verbs: [get]}\n---\n" +
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRoleBinding\nmetadata: {name: api-reader}\nroleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: api-reader}\nsubjects:\n- {kind: ServiceAccount, name: api, namespace: default}\n"
	// An overlay named for production that builds on something else, and a
	// folder of kustomizations none of which builds on another.
	apart := plainKustomizeApp()
	apart[prodKustomization] = "namespace: shop\nresources: [../../other]\n"
	apart["other/kustomization.yaml"] = "resources: [configmap.yaml]\n"
	apart["other/configmap.yaml"] = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: other}\ndata: {A: b}\n"
	inputs = append(inputs, kustomizeInput{Name: "overlay-on-another-base", Field: "resources (the prod overlay builds on another folder than the base)", Where: "the prod overlay", Files: apart, Want: "refused", Refusal: "overlays/prod is named for live and does not build on base"})
	two := map[string]string{}
	for _, env := range []string{"staging", "production"} {
		two[env+"/kustomization.yaml"] = "namespace: shop-" + env + "\nresources: [configmap.yaml]\n"
		two[env+"/configmap.yaml"] = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-config}\ndata: {LOG_LEVEL: info}\n"
	}
	inputs = append(inputs, kustomizeInput{Name: "kustomizations-with-no-base", Field: "two kustomizations, staging and production, with no base between them", Where: "the folder", Files: two, Want: "refused", Refusal: "none builds on another",
		Copies: [][2]string{{"base", "production"}, {"staging", "staging"}, {"live", "production"}}})
	// Not a kustomization field: a ConfigMap key that YAML 1.1 reads as null,
	// which the overlay adds. The hub writes it without quotes, and cub's
	// --resource then finds no resource in the Unit, so the next value set on
	// one fails, part way through an adoption.
	odd := plainKustomizeApp()
	odd[prodKustomization] += "replicas:\n- name: api\n  count: 5\npatches:\n- path: patch.yaml\n"
	odd["overlays/prod/patch.yaml"] = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-config}\ndata: {\"NULL\": none}\n"
	inputs = append(inputs, kustomizeInput{Name: "configmap-key-read-as-null", Field: "patches (a patch that adds the ConfigMap key NULL, which YAML 1.1 reads as null, beside another value)", Where: "the prod overlay", Files: odd, Want: "refused", Refusal: "What it had made in the hub was removed", OnlyOnHub: true})
	inputs = append(inputs, kustomizeInput{Name: "namespace-cluster-scoped", Field: "namespace (with resources that have no namespace, and a binding that names one)", Where: "both overlays", Files: scoped, Want: "carried"})
	return inputs
}

// strictDifference is the first difference between what kustomize renders and
// what a copy holds, Secrets left out as adopt leaves them out; or nothing.
// It is written apart from the product's own comparison, so that the test
// does not take the product's word.
func strictDifference(rendered, held []map[string]any) string {
	index := func(docs []map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, d := range docs {
			if d["kind"] == "Secret" {
				continue
			}
			_, id := identity(d)
			out[id] = d
		}
		return out
	}
	r, h := index(rendered), index(held)
	var ids []string
	for id := range r {
		ids = append(ids, id)
	}
	for id := range h {
		if _, ok := r[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var walk func(path string, a, b any) string
	walk = func(path string, a, b any) string {
		am, aok := a.(map[string]any)
		bm, bok := b.(map[string]any)
		if aok && bok {
			var keys []string
			for k := range am {
				keys = append(keys, k)
			}
			for k := range bm {
				if _, ok := am[k]; !ok {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			for _, k := range keys {
				av, ain := am[k]
				bv, bin := bm[k]
				switch {
				case !bin:
					return fmt.Sprintf("%s.%s is rendered, and the copy has none", path, k)
				case !ain:
					return fmt.Sprintf("%s.%s is in the copy, and not rendered", path, k)
				}
				if d := walk(path+"."+k, av, bv); d != "" {
					return d
				}
			}
			return ""
		}
		al, aok := a.([]any)
		bl, bok := b.([]any)
		if aok && bok {
			if len(al) != len(bl) {
				return fmt.Sprintf("%s has %d elements as rendered, and %d in the copy", path, len(al), len(bl))
			}
			for i := range al {
				if d := walk(fmt.Sprintf("%s.%d", path, i), al[i], bl[i]); d != "" {
					return d
				}
			}
			return ""
		}
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		if string(x) != string(y) {
			return fmt.Sprintf("%s is %s as rendered, and %s in the copy", path, x, y)
		}
		return ""
	}
	for _, id := range ids {
		switch {
		case h[id] == nil:
			return id + " is rendered, and the copy does not hold it"
		case r[id] == nil:
			return id + " is in the copy, and is not rendered"
		}
		if d := walk("", r[id], h[id]); d != "" {
			return id + " " + strings.TrimPrefix(d, ".")
		}
	}
	return ""
}

// writeInput writes an input's files into dir.
func writeInput(t *testing.T, dir string, in kustomizeInput) {
	t.Helper()
	for path, text := range in.Files {
		p := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
