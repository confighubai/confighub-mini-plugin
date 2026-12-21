package promote

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const shopBase = `apiVersion: v1
kind: ConfigMap
metadata:
  name: shop-config
data:
  CHECKOUT_TIMEOUT: 30s
  LOG_LEVEL: info
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: shop
spec:
  replicas: 1
`

// withNamespace puts each resource in a namespace, as an overlay does.
func withNamespace(text, ns string) string {
	return strings.ReplaceAll(text, "metadata:\n", "metadata:\n  namespace: "+ns+"\n")
}

// heldAs is what a copy holds: the base's resources, with its own fields.
func heldAs(t *testing.T, text string) map[string]ownField {
	t.Helper()
	return manifestFields(mustDocs(t, text))
}

// A namespace every resource has is one field, as adopt keeps an overlay's;
// the hub's own annotations are no field of the app's.
func TestManifestFieldsNameTheSharedNamespaceOnce(t *testing.T) {
	f := heldAs(t, strings.ReplaceAll(withNamespace(shopBase, "shop-staging"), "metadata:\n", "metadata:\n  annotations:\n    confighub.com/origin: x\n"))
	if f[namespaceField].Value != "shop-staging" {
		t.Errorf("namespace %v", f[namespaceField])
	}
	for k := range f {
		if strings.Contains(k, "metadata.namespace") || strings.Contains(k, "confighub") {
			t.Errorf("field %s", k)
		}
	}
	if got := f["Deployment/shop/spec.replicas"]; got.Type != "apps/v1/Deployment" || got.Path != "spec.replicas" || got.Value != 1 {
		t.Errorf("replicas %+v", got)
	}
}

// An upload of a Kustomize app sets what the base now renders differently in
// the base, which staging takes at once unless staging's own value stands;
// what an overlay now sets differently is that copy's own. With the note of
// what the repository last rendered, a field another upload changed since is
// left as the hub has it.
func TestAKustomizeUploadProposesTheBaseAndEachOverlaysOwn(t *testing.T) {
	k := &kustomizeApp{base: "base", rendered: []byte(strings.Replace(shopBase, "CHECKOUT_TIMEOUT: 30s", "CHECKOUT_TIMEOUT: 45s", 1)),
		own: map[string]overlayOwn{
			"staging": {Dir: "overlays/staging", Fields: []ownField{{Type: "v1/ConfigMap", Kind: "ConfigMap", Name: "shop-config", Path: "data.LOG_LEVEL", Value: "warn"}, {Path: namespaceField, Value: "shop-staging"}}},
			"live":    {Dir: "overlays/prod", Fields: []ownField{{Type: "apps/v1/Deployment", Kind: "Deployment", Name: "shop", Path: "spec.replicas", Value: 4}, {Path: namespaceField, Value: "shop"}}},
		}, kinds: map[string]int{"ConfigMap": 1, "Deployment": 1}}
	held := map[string]map[string]ownField{
		"base":    heldAs(t, shopBase),
		"staging": heldAs(t, withNamespace(strings.Replace(shopBase, "LOG_LEVEL: info", "LOG_LEVEL: debug", 1), "shop-staging")),
		"live":    heldAs(t, withNamespace(strings.Replace(shopBase, "replicas: 1", "replicas: 3", 1), "shop")),
	}
	plan, _ := planKustomize("shopk", k, journal.AdoptedNote{}, false, held, []string{"shopk-staging"})
	if len(plan.refused) > 0 {
		t.Fatalf("refused %v", plan.refused)
	}
	if len(plan.base) != 1 || plan.base[0].path != "ConfigMap/shop-config/data.CHECKOUT_TIMEOUT" || plan.base[0].to != "45s" || plan.base[0].from != "30s" {
		t.Errorf("base %+v", plan.base)
	}
	if got := plan.takes["shopk-staging"]; len(got) != 1 || got[0].field.Value != "45s" {
		t.Errorf("staging takes %+v", got)
	}
	if len(plan.own["staging"]) != 1 || plan.own["staging"][0].field.Value != "warn" {
		t.Errorf("staging's own %+v", plan.own["staging"])
	}
	if len(plan.own["live"]) != 1 || plan.own["live"][0].field.Value != 4 {
		t.Errorf("live's own %+v", plan.own["live"])
	}
	if got := proposalLine("app", plan.base[0].proposed); got != "app: ConfigMap/shop-config/data.CHECKOUT_TIMEOUT 30s → 45s" {
		t.Errorf("line %q", got)
	}

	// Staging's own value stands against a change to the base of the same field.
	k.rendered = []byte(strings.Replace(shopBase, "LOG_LEVEL: info", "LOG_LEVEL: error", 1))
	plan, _ = planKustomize("shopk", k, journal.AdoptedNote{}, false, held, []string{"shopk-staging"})
	if len(plan.takes["shopk-staging"]) != 0 || len(plan.keeps["shopk-staging"]) != 1 || !strings.Contains(plan.keeps["shopk-staging"][0], "keeps LOG_LEVEL = debug, its own") {
		t.Errorf("takes %+v, keeps %v", plan.takes, plan.keeps)
	}

	// With the note, a field the repository did not change is not proposed,
	// even where the hub holds another value by now.
	note := journal.AdoptedNote{Name: "shopk", Last: map[string]map[string]string{"base": fieldText(heldAs(t, shopBase))}}
	held["base"] = heldAs(t, strings.Replace(shopBase, "CHECKOUT_TIMEOUT: 30s", "CHECKOUT_TIMEOUT: 90s", 1))
	k.rendered = []byte(shopBase)
	plan, _ = planKustomize("shopk", k, note, true, held, []string{"shopk-staging"})
	if len(plan.base) != 0 {
		t.Errorf("proposed what the repository did not change: %+v", plan.base)
	}
}

// What a value cannot carry is refused by name and nothing is changed: a
// resource the base gains or loses, or a field taken out of one.
func TestAKustomizeUploadRefusesAResourceTheBaseGainsOrLoses(t *testing.T) {
	k := &kustomizeApp{base: "base", rendered: []byte(shopBase + "---\napiVersion: v1\nkind: Service\nmetadata:\n  name: shop\n"), own: map[string]overlayOwn{}}
	held := map[string]map[string]ownField{"base": heldAs(t, shopBase)}
	plan, _ := planKustomize("shopk", k, journal.AdoptedNote{}, false, held, nil)
	if want := []string{"Service/shop (a resource shopk-base does not have; base adds it)"}; !reflect.DeepEqual(plan.refused, want) {
		t.Errorf("refused %v", plan.refused)
	}
	k.rendered = []byte(strings.Replace(shopBase, "  LOG_LEVEL: info\n", "", 1))
	note := journal.AdoptedNote{Name: "shopk", Last: map[string]map[string]string{"base": fieldText(heldAs(t, shopBase))}}
	plan, _ = planKustomize("shopk", k, note, true, held, nil)
	if want := []string{"ConfigMap/shop-config/data.LOG_LEVEL (taken out of base; shopk-base still has it)"}; !reflect.DeepEqual(plan.refused, want) {
		t.Errorf("refused %v", plan.refused)
	}
}

// A dry run of an upload of the Kustomize repository adopt took renders it,
// reads the hub, and says what it would set and propose; it asks the hub for
// nothing but reads and leaves the note as it was. A resource an overlay adds
// is named as not carried, and the rest goes on.
func TestADryRunOfAKustomizeUploadRendersAndChangesNothing(t *testing.T) {
	if _, err := exec.LookPath("kubectl"); err != nil {
		if _, err := exec.LookPath("kustomize"); err != nil {
			t.Skip("needs kubectl or kustomize")
		}
	}
	files := map[string]string{}
	for p, text := range kustomizeFixture {
		files[p] = text
	}
	files["base/configmap.yaml"] = strings.Replace(files["base/configmap.yaml"], "LOG_LEVEL: info", "LOG_LEVEL: warn", 1)
	files["overlays/prod/kustomization.yaml"] = strings.Replace(files["overlays/prod/kustomization.yaml"], "  - ../../base\n", "  - ../../base\n  - pdb.yaml\n", 1)
	files["overlays/prod/pdb.yaml"] = "apiVersion: policy/v1\nkind: PodDisruptionBudget\nmetadata:\n  name: orders\nspec:\n  minAvailable: 2\n"
	dir := writeKustomizeFixture(t, files)
	if err := os.WriteFile(filepath.Join(dir, journal.AdoptedFile), []byte("orders\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// What the hub holds: the fixture's base as adopt took it, and each copy
	// with its overlay's own.
	k, err := readKustomize(writeKustomizeFixture(t, kustomizeFixture), false)
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "cub.log")
	data := map[string]string{"orders-base": string(k.rendered)}
	for copy, ns := range map[string]string{"staging": "orders-staging", "live": "orders"} {
		docs, _ := documents(k.rendered)
		for _, d := range docs {
			d["metadata"].(map[string]any)["namespace"] = ns
			if copy == "staging" && d["kind"] == "ConfigMap" {
				d["data"].(map[string]any)["LOG_LEVEL"] = "debug"
			}
			if copy == "live" && d["kind"] == "Deployment" {
				d["spec"].(map[string]any)["replicas"] = 3
			}
		}
		data["orders-"+copy] = string(marshalDocs(docs))
	}
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$*\" in\n"
	for space, text := range data {
		f := filepath.Join(t.TempDir(), space+".yaml")
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		script += "  *\"unit data app --space " + space + "\"*) cat " + f + " ;;\n"
	}
	script += `  *"unit list --space orders-"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"Kubernetes/YAML"}}]' ;;
  *"space get orders-live"*) echo '{"Space":{"Slug":"orders-live","ComponentID":"c1"}}' ;;
  *"space get orders-staging"*) echo '{"Space":{"Slug":"orders-staging","ComponentID":"c1"}}' ;;
  *"component get c1"*) echo '{"Component":{"Slug":"orders","AllowedChangeWorkflowIDs":["w1"]}}' ;;
  *"changeworkflow get --space workflows w1"*) echo '{"ChangeWorkflow":{"Slug":"orders-live-approval","Stages":[{"Name":"live","Prerequisites":[{"Kind":"approval"}]}]}}' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	cub := filepath.Join(t.TempDir(), "cub")
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "hub"}
	var perr error
	out := capture(t, func() {
		perr = proposeKustomize(cub, c, "orders", dir, []string{"orders-live", "orders-staging"}, "Quieter logs", true, "")
	})
	if perr != nil {
		t.Fatalf("%v\n%s", perr, out)
	}
	for _, want := range []string{
		"Not carried: overlays/prod adds PodDisruptionBudget/orders, which stays in the repository.",
		"Would set in orders-base, with the reason, and propose:\n  app: ConfigMap/orders-config/data.LOG_LEVEL info → warn\n",
		"orders-staging keeps LOG_LEVEL = debug, its own.",
		"orders-live takes it only once approved",
		"Nothing has been changed.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "namespace (a resource") || strings.Contains(out, "patches") {
		t.Errorf("the kustomization's own fields were read as values:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, journal.AdoptedFile)); string(b) != "orders\n" {
		t.Errorf("the note was written:\n%s", b)
	}
	calls, _ := os.ReadFile(log)
	for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		args := strings.TrimPrefix(call, "--context hub ")
		if !strings.HasPrefix(args, "unit list ") && !strings.HasPrefix(args, "unit data ") && !strings.HasPrefix(args, "space get ") && !strings.HasPrefix(args, "component get ") && !strings.HasPrefix(args, "changeworkflow get ") {
			t.Errorf("the dry run sent the hub more than a read: cub %s", args)
		}
	}
}

// What a promotion would change in a copy that holds manifests is said field
// by field, and a field the copy keeps as its own is named as kept, not as a
// change, since the promotion keeps it.
func TestWaitingSaysManifestChangesFieldByField(t *testing.T) {
	live := heldAs(t, withNamespace(strings.Replace(shopBase, "replicas: 1", "replicas: 3", 1), "shop"))
	base := heldAs(t, strings.Replace(shopBase, "CHECKOUT_TIMEOUT: 30s", "CHECKOUT_TIMEOUT: 45s", 1))
	got := fieldChanges("app", live, base, map[string]bool{"Deployment/shop/spec.replicas": true, namespaceField: true})
	want := []string{
		"app: ConfigMap/shop-config/data.CHECKOUT_TIMEOUT 30s → 45s",
		"app: Deployment/shop/spec.replicas 3 stays, kept as this copy's own",
		"app: namespace shop stays, kept as this copy's own",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	// The line matches what the upload proposed, so it is not shown twice.
	w := waitingOrder{proposes: []string{"app: ConfigMap/shop-config/data.CHECKOUT_TIMEOUT 30s → 45s"}, changes: [][]string{got}}
	if also := w.alsoCarried(0); len(also) != 2 {
		t.Errorf("also carried %q", also)
	}
}
