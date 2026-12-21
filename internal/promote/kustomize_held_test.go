package promote

import (
	"reflect"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const heldBase = `apiVersion: v1
kind: ConfigMap
metadata:
  name: api-config
data:
  LOG_LEVEL: info
  PORT: "8080"
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
spec:
  replicas: 2
  template:
    spec:
      containers:
      - name: api
        image: registry.k8s.io/pause:3.9
        ports:
        - containerPort: 8080
`

// What a path function carries is a field: a value changed, a value added in
// a map, the maps it needs with it, a fraction and a value of another type. Everything else an overlay does
// is named, each for what it is, and none of it is a field.
func TestWhatAnOverlayDoesIsAFieldOrIsNamed(t *testing.T) {
	for _, c := range []struct {
		name, was, now string
		fields         string
		not            []string
	}{
		{"a value changed, and one added in a new map", "  replicas: 2\n", "  replicas: 3\n  strategy:\n    rollingUpdate:\n      maxSurge: 1\n",
			"replicas=3, Deployment/api spec.strategy.rollingUpdate.maxSurge=1", nil},
		{"a fraction", "  replicas: 2\n", "  replicas: 2\n  progress: 0.5\n", "Deployment/api spec.progress=0.5", nil},
		{"a value whose type changes", "containerPort: 8080", "containerPort: \"8080\"", "Deployment/api spec.template.spec.containers.0.ports.0.containerPort=8080", nil},
		{"a list made longer", "        - containerPort: 8080\n", "        - containerPort: 8080\n        - containerPort: 9090\n", "(none: it is the base as it is)",
			[]string{"makes the list spec.template.spec.containers.0.ports of Deployment/api longer, 2 elements where the base has 1, so the copy keeps the elements the base has"}},
		{"a list made shorter", "        ports:\n        - containerPort: 8080\n", "        ports: []\n", "(none: it is the base as it is)",
			[]string{"makes the list spec.template.spec.containers.0.ports of Deployment/api shorter, 0 elements where the base has 1, so the copy keeps the elements the base has"}},
		{"a list added", "  replicas: 2\n", "  replicas: 2\n  finalizers:\n  - keep\n", `Deployment/api spec.finalizers=["keep"]`, nil},
		{"an empty map added", "  replicas: 2\n", "  replicas: 2\n  strategy: {}\n", "(none: it is the base as it is)",
			[]string{"adds spec.strategy to Deployment/api as an empty map, which the copy does not get"}},
		{"a field taken out", "  LOG_LEVEL: info\n", "", "(none: it is the base as it is)",
			[]string{"takes data.LOG_LEVEL out of ConfigMap/api-config, which stays as the base has it"}},
		{"a value set to null", "  replicas: 2\n", "  replicas: null\n", "(none: it is the base as it is)",
			[]string{"changes spec.replicas of Deployment/api from number to null, 2 to null, and the hub does not change a value's type, so the copy keeps the base's value"}},
		{"a map where the base has a value", "  replicas: 2\n", "  replicas:\n    count: 2\n", "(none: it is the base as it is)",
			[]string{"makes spec.replicas of Deployment/api a map, where the base has a value or a list, so the copy keeps what the base has"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			overlay := strings.Replace(heldBase, c.was, c.now, 1)
			if overlay == heldBase {
				t.Fatal("the case changes nothing")
			}
			fields, notCarried := overlayOwnFields(mustDocs(t, heldBase), mustDocs(t, overlay))
			k := &kustomizeApp{kinds: map[string]int{"ConfigMap": 1, "Deployment": 1}}
			if got := k.labels(fields); got != c.fields {
				t.Errorf("fields: %s, want %s", got, c.fields)
			}
			if !reflect.DeepEqual(notCarried, c.not) {
				t.Errorf("named:\n %q\nwant:\n %q", notCarried, c.not)
			}
		})
	}
}

// The fields an overlay renders as the base does are known, by the name a
// field has in the folder's note: a value the overlay stopped setting is
// among them, and one the overlay still sets is not.
func TestAnOverlaysUnchangedFieldsAreKnown(t *testing.T) {
	overlay := strings.Replace(heldBase, "replicas: 2", "replicas: 3", 1)
	_, same, _ := overlayDifferences(mustDocs(t, heldBase), mustDocs(t, overlay), nil, renaming{})
	if !same["ConfigMap/api-config/data.LOG_LEVEL"] || same["Deployment/api/spec.replicas"] {
		t.Errorf("unchanged: %v", same)
	}
}

// The read-back's comparison finds a resource only one side has, a value
// that differs, a type that differs and a list of another length, and names
// the first. A Secret is no part of a copy, and neither is an annotation the
// hub writes.
func TestCopyDifferenceNamesTheFirstDifference(t *testing.T) {
	held := func(text string) map[objRef]map[string]any {
		out := map[objRef]map[string]any{}
		for _, d := range mustDocs(t, text) {
			out[refOf(d)] = d
		}
		return out
	}
	secret := "---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: api-db\nstringData:\n  password: example\n"
	if d := copyDifference(mustDocs(t, heldBase+secret), held(heldBase)); d != "" {
		t.Errorf("a Secret left out of the hub is a difference: %s", d)
	}
	annotated := strings.Replace(heldBase, "  name: api\n", "  name: api\n  annotations:\n    confighub.com/origin: x\n", 1)
	if d := copyDifference(mustDocs(t, heldBase), held(annotated)); d != "" {
		t.Errorf("the hub's own annotation is a difference: %s", d)
	}
	for _, c := range []struct{ was, now, want string }{
		{"replicas: 2", "replicas: 3", "deployment api: spec.replicas is rendered as 2, and the copy has 3"},
		{"PORT: \"8080\"", "PORT: 8080", `configmap api-config: data.PORT is rendered as "8080", and the copy has 8080`},
		{"        - containerPort: 8080\n", "        - containerPort: 8080\n        - containerPort: 9090\n", "deployment api: spec.template.spec.containers.0.ports has 1 elements as rendered, and 2 in the copy"},
		{"  LOG_LEVEL: info\n", "", `configmap api-config: data.LOG_LEVEL is rendered as "info", and the copy has none`},
		{"  LOG_LEVEL: info\n", "  LOG_LEVEL: info\n  EXTRA: x\n", `configmap api-config: data.EXTRA is "x" in the copy, and is not rendered`},
		{"  name: api-config\n", "  name: api-settings\n", "configmap api-config is rendered, and the copy does not hold it"},
	} {
		copy := strings.Replace(heldBase, c.was, c.now, 1)
		if d := copyDifference(mustDocs(t, heldBase), held(copy)); d != c.want {
			t.Errorf("%s to %s:\n got %s\nwant %s", c.was, c.now, d, c.want)
		}
	}
	if d := copyDifference(mustDocs(t, heldBase), held(heldBase+"---\napiVersion: v1\nkind: Service\nmetadata:\n  name: api\n")); d != "the copy holds service api, which is not rendered" {
		t.Errorf("a resource only the copy holds: %s", d)
	}
}

// A value an overlay set when the repository last matched the hub, and
// renders as the base does now, goes back to the base's value: it is planned
// as that copy's change, and a change to the same field in the base is not
// also said to be kept. One the overlay no longer renders at all, which the
// base does not have, is named as staying, and kept in the note.
func TestAPlanReturnsWhatAnOverlayStoppedSetting(t *testing.T) {
	k := &kustomizeApp{base: "base", rendered: []byte(strings.Replace(shopBase, "LOG_LEVEL: info", "LOG_LEVEL: warn", 1)),
		own:       map[string]overlayOwn{"staging": {Dir: "overlays/staging", Fields: []ownField{{Path: namespaceField, Value: "shop-staging"}}}},
		unchanged: map[string]map[string]bool{"staging": {"ConfigMap/shop-config/data.LOG_LEVEL": true, "ConfigMap/shop-config/data.CHECKOUT_TIMEOUT": true}},
		kinds:     map[string]int{"ConfigMap": 1, "Deployment": 1}}
	stagingHeld := withNamespace(strings.Replace(strings.Replace(shopBase, "LOG_LEVEL: info", "LOG_LEVEL: debug", 1), "  LOG_LEVEL: debug\n", "  LOG_LEVEL: debug\n  TRACE: \"on\"\n", 1), "shop-staging")
	held := map[string]map[string]ownField{"base": heldAs(t, shopBase), "staging": heldAs(t, stagingHeld)}
	note := journal.AdoptedNote{Name: "shopk", Last: map[string]map[string]string{
		"base":    fieldText(heldAs(t, shopBase)),
		"staging": {"ConfigMap/shop-config/data.LOG_LEVEL": "debug", "ConfigMap/shop-config/data.TRACE": "on", namespaceField: "shop-staging"},
	}}
	plan, now := planKustomize("shopk", k, note, true, held, []string{"shopk-staging"})
	if len(plan.refused) > 0 {
		t.Fatalf("refused %v", plan.refused)
	}
	own := plan.own["staging"]
	if len(own) != 1 || !own[0].back || own[0].path != "ConfigMap/shop-config/data.LOG_LEVEL" || own[0].from != "debug" || own[0].to != "warn" || own[0].field.Value != "warn" {
		t.Errorf("staging's change: %+v", own)
	}
	if len(plan.keeps["shopk-staging"]) != 0 || len(plan.takes["shopk-staging"]) != 0 {
		t.Errorf("the field that goes back is also said to be kept or taken: keeps %v, takes %+v", plan.keeps, plan.takes)
	}
	if want := map[string]string{"ConfigMap/shop-config/data.TRACE": "on"}; !reflect.DeepEqual(plan.stays["staging"], want) {
		t.Errorf("stays %v, want %v", plan.stays["staging"], want)
	}
	if _, inNote := now["staging"]["ConfigMap/shop-config/data.LOG_LEVEL"]; inNote {
		t.Error("the value that went back is still written into the note as staging's own")
	}
	// Without a note of what the overlay last set, nothing is known to have
	// been taken out, and nothing is set back.
	plan, _ = planKustomize("shopk", k, journal.AdoptedNote{}, false, held, []string{"shopk-staging"})
	if len(plan.own["staging"]) != 0 || len(plan.stays["staging"]) != 0 {
		t.Errorf("without a note: own %+v, stays %v", plan.own["staging"], plan.stays)
	}
}

// A change to the base that no path function carries into what the hub holds
// is refused by name: a fraction, a value of another type, and a value in a
// list element the hub's base does not have. A value changed, and a key
// added in a map, are set.
func TestABaseChangeNoValueCarriesIsRefusedByName(t *testing.T) {
	k := &kustomizeApp{base: "base"}
	change := func(path string, v any) fieldChange {
		return fieldChange{field: ownField{Type: "apps/v1/Deployment", Kind: "Deployment", Name: "api", Path: path, Value: v}}
	}
	got := notSettable(k, "api", []fieldChange{
		change("spec.replicas", 3),
		change("spec.strategy.type", "Recreate"),
		change("spec.template.spec.containers.0.resources.limits.cpu", 0.5),
		change("spec.template.spec.containers.0.ports.0.containerPort", "8080"),
		change("spec.template.spec.containers.0.ports.1.containerPort", 9090),
		change("spec.template.spec.containers.1.name", "sidecar"),
		{field: ownField{Path: namespaceField, Value: "shop"}},
	}, mustDocs(t, heldBase))
	want := []string{
		`Deployment/api/spec.template.spec.containers.0.ports.0.containerPort (base changes it from number to text, 8080 to "8080", and the hub does not change a value's type)`,
		"Deployment/api/spec.template.spec.containers.0.ports.1.containerPort (base adds an element to the list spec.template.spec.containers.0.ports, and api-base holds fewer; a value does not add one)",
		"Deployment/api/spec.template.spec.containers.0.resources.limits.cpu (base sets it to the fraction 0.5, which cub's path functions would store as text; write it as text or as a whole number)",
		"Deployment/api/spec.template.spec.containers.1.name (base adds an element to the list spec.template.spec.containers, and api-base holds fewer; a value does not add one)",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("refused:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// What an upload set is read back: a value the hub holds as it was set has
// taken, and one it holds as another type, or not at all, has not.
func TestAnUploadReadsBackWhatItSet(t *testing.T) {
	k := &kustomizeApp{base: "base", rendered: []byte(heldBase)}
	set := []ownField{{Type: "apps/v1/Deployment", Kind: "Deployment", Name: "api", Path: "spec.replicas", Value: 2},
		{Type: "v1/ConfigMap", Kind: "ConfigMap", Name: "api-config", Path: "data.PORT", Value: "8080"}}
	if err := tookEffect(k, "api", "base", set, mustDocs(t, heldBase)); err != nil {
		t.Errorf("values the hub holds as they were set: %v", err)
	}
	asNumber := strings.Replace(heldBase, `PORT: "8080"`, "PORT: 8080", 1)
	err := tookEffect(k, "api", "base", set, mustDocs(t, asNumber))
	if err == nil || !strings.Contains(err.Error(), `upload stopped: ConfigMap/api-config/data.PORT was set to "8080" in api-base, and the hub holds 8080`) {
		t.Errorf("a value held as another type: %v", err)
	}
	gone := strings.Replace(heldBase, "  replicas: 2\n", "", 1)
	err = tookEffect(k, "api", "base", set, mustDocs(t, gone))
	if err == nil || !strings.Contains(err.Error(), "Deployment/api/spec.replicas was set to 2 in api-base, and the hub has no such field") {
		t.Errorf("a value the hub does not hold: %v", err)
	}
}

// When an upload has set all it sets, the base and each copy that takes
// changes at once are compared with what their folders render, and the
// first difference in each is said: an empty map no value carries, or a
// value of another type.
func TestAnUploadSaysWhereTheHubIsNotWhatTheRepositoryRenders(t *testing.T) {
	rendered := strings.Replace(strings.Replace(heldBase, "  replicas: 2\n", "  replicas: 2\n  strategy: {}\n", 1), `PORT: "8080"`, "PORT: 8080", 1)
	k := &kustomizeApp{base: "base", own: map[string]overlayOwn{"staging": {Dir: "overlays/staging"}},
		renders: map[string][]map[string]any{"base": mustDocs(t, rendered), "staging": mustDocs(t, heldBase)}}
	docs := map[string][]map[string]any{"base": mustDocs(t, heldBase), "staging": mustDocs(t, heldBase)}
	got := notAsRendered(k, "api", []string{"api-staging"}, docs)
	want := []string{`api-base is not what base renders: configmap api-config: data.PORT is rendered as 8080, and the copy has "8080".`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	docs["base"] = mustDocs(t, strings.Replace(heldBase, `PORT: "8080"`, "PORT: 8080", 1))
	got = notAsRendered(k, "api", []string{"api-staging"}, docs)
	want = []string{"api-base is not what base renders: deployment api: spec.strategy is rendered as {}, and the copy has none."}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
}
