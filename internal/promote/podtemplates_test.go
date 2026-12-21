package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

const shopFiles = `apiVersion: v1
kind: ConfigMap
metadata: {name: web-config, namespace: shop}
data: {greeting: hello}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec:
  template:
    metadata:
      labels: {app: web}
    spec:
      containers: [{name: web, image: nginx, envFrom: [{configMapRef: {name: web-config}}]}]
---
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: db, namespace: shop}
spec:
  template:
    metadata:
      annotations:
        team: shop
        hash.confighub.com/own: kept
    spec:
      volumes: [{name: c, configMap: {name: web-config}}]
`

// The hash Links cub variant upload makes for web and db, as cub link list
// prints them.
const hashLinks = `[{"Link":{"Slug":"web-to-web-config-configmap-hash-1","UpdateType":"TransformPaths","FromUnitID":"u-web","ToUnitID":"u-cm","SpaceID":"s","ToSpaceID":"s",
 "DownstreamPaths":[{"Path":"spec.template.metadata.annotations.hash~1confighub~1com/web-config","Resource":{"ResourceName":"shop/web","ResourceType":"apps/v1/Deployment"}}]}},
 {"Link":{"Slug":"db-to-web-config-configmap-hash-2","UpdateType":"TransformPaths","FromUnitID":"u-db","ToUnitID":"u-cm","SpaceID":"s","ToSpaceID":"s",
 "DownstreamPaths":[{"Path":"spec.template.metadata.annotations.hash~1confighub~1com/web-config","Resource":{"ResourceName":"shop/db","ResourceType":"apps/v1/StatefulSet"}}]}}]`

const shopUnits = `[{"Unit":{"Slug":"web","UnitID":"u-web","ProvidedPaths":[{"Path":"metadata.name","ResourceType":"apps/v1/Deployment","ResourceName":"shop/web"}]}},
 {"Unit":{"Slug":"db","UnitID":"u-db","ProvidedPaths":[{"Path":"metadata.name","ResourceType":"apps/v1/StatefulSet","ResourceName":"shop/db"}]}},
 {"Unit":{"Slug":"web-config-configmap","UnitID":"u-cm","ProvidedPaths":[{"Path":"metadata.name","ResourceType":"v1/ConfigMap","ResourceName":"shop/web-config"}]}}]`

// uploadHub is a fake cub for a hub where cub variant upload has just given
// web and db a hash annotation each, filled by its Link. spaceAnnotations is
// what the base Space carries.
func uploadHub(t *testing.T, spaceAnnotations string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	cub := filepath.Join(dir, "cub")
	log := filepath.Join(dir, "calls")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"variant upload"*) printf 'Space shop-base (Create)\n  Create    web\n  Create    db\n' ;;
  *"link list --space shop-base --where UpdateType = 'TransformPaths'"*) echo '` + hashLinks + `' ;;
  *"space get shop-base"*) echo '{"Space":{"Slug":"shop-base","Annotations":` + spaceAnnotations + `}}' ;;
  *"unit list --space shop-base"*) echo '` + shopUnits + `' ;;
  *"unit data --space shop-base web"*) printf 'apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: shop}\nspec:\n  template:\n    metadata:\n      labels: {app: web}\n      annotations: {hash.confighub.com/web-config: 3c6ac18a67}\n' ;;
  *"unit data --space shop-base db"*) printf 'apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: db, namespace: shop}\nspec:\n  template:\n    metadata:\n      annotations: {team: shop, hash.confighub.com/own: kept, hash.confighub.com/web-config: 3c6ac18a67}\n' ;;
  *) echo '[]' ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", dir)
	t.Setenv("CUB_CONTEXT", "hub")
	return cub, log
}

func shopFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "shop")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "shop.yaml"), []byte(shopFiles), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Taking an app in leaves its pod templates as the files have them: the
// Links that write the hash go first, then each annotation the files do not
// have, or the whole map when the files' pod template has none, is taken out
// with delete-path, and the person is told in one line what that means.
func TestUploadKeepsPodTemplatesAsTheFilesHaveThem(t *testing.T) {
	cub, log := uploadHub(t, `{}`)
	out := capture(t, func() {
		if err := Upload(cub, []string{shopFolder(t), "--variant", "acme"}); err != nil {
			t.Fatal(err)
		}
	})
	got := calls(t, log)
	for _, want := range []string{
		"link delete web-to-web-config-configmap-hash-1 --space shop-base",
		"link delete db-to-web-config-configmap-hash-2 --space shop-base",
		"function set --space shop-base --unit web --change-desc " + keptReason + " -- delete-path apps/v1/Deployment spec.template.metadata.annotations\n",
		"function set --space shop-base --unit db --change-desc " + keptReason + " -- delete-path apps/v1/StatefulSet spec.template.metadata.annotations.hash~1confighub~1com/web-config\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "hash~1confighub~1com/own") {
		t.Errorf("an annotation the files have was taken out:\n%s", got)
	}
	// The copy is made from the base once its pod templates are the files'.
	if strings.Index(got, "delete-path") > strings.Index(got, "variant create acme") {
		t.Errorf("the copy was made before the pod templates were kept:\n%s", got)
	}
	if strings.Index(got, "link delete") > strings.Index(got, "delete-path") {
		t.Errorf("an annotation was taken out before its Link, which would write it again:\n%s", got)
	}
	if !strings.Contains(out, "Pod templates kept as your files have them (Deployment/web, StatefulSet/db)") || !strings.Contains(out, "--roll-on-configmap") {
		t.Errorf("the person is not told:\n%s", out)
	}
}

// A Space whose person chose --roll-on-configmap keeps ConfigHub's
// annotations at a later upload, and nothing is said.
func TestAChosenRollIsKept(t *testing.T) {
	cub, log := uploadHub(t, `{"confighub-mini.roll-on-configmap":"true"}`)
	out := capture(t, func() {
		if err := Upload(cub, []string{shopFolder(t), "--variant", "acme"}); err != nil {
			t.Fatal(err)
		}
	})
	if got := calls(t, log); strings.Contains(got, "delete-path") || strings.Contains(got, "link delete") {
		t.Errorf("the annotations were taken out:\n%s", got)
	}
	if strings.Contains(out, "Pod templates kept") {
		t.Errorf("said they were kept:\n%s", out)
	}
}

// A dry run and an oci:// reference, which has no files of the person's to
// keep to, are left as cub variant upload makes them.
func TestADryRunTakesNothingOut(t *testing.T) {
	cub, log := uploadHub(t, `{}`)
	capture(t, func() {
		if err := Upload(cub, []string{shopFolder(t), "--variant", "acme", "--dry-run"}); err != nil {
			t.Fatal(err)
		}
	})
	if got := calls(t, log); strings.Contains(got, "link list") || strings.Contains(got, "delete-path") {
		t.Errorf("a dry run wrote:\n%s", got)
	}
}

// --roll-on-configmap gives the annotations back, as cub variant upload makes
// them: the choice is recorded on the Space, set-configmap-hash-annotations
// adds each annotation holding a placeholder, and its Link, made again where
// cub mini deleted it, fills it.
func TestRollOnConfigMapGivesTheAnnotationsBack(t *testing.T) {
	dir := t.TempDir()
	cub := filepath.Join(dir, "cub")
	log := filepath.Join(dir, "calls")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *"unit list --space shop-base"*) echo '` + shopUnits + `' ;;
  *"link list --space shop-base"*) echo '[{"Link":{"Slug":"web-to-cm","UpdateType":"NeedsProvides","FromUnitID":"u-web","ToUnitID":"u-cm","SpaceID":"s","ToSpaceID":"s"}},{"Link":{"Slug":"db-to-cm","UpdateType":"NeedsProvides","FromUnitID":"u-db","ToUnitID":"u-cm","SpaceID":"s","ToSpaceID":"s"}},{"Link":{"Slug":"db-to-cm-hash-9","UpdateType":"TransformPaths","FromUnitID":"u-db","ToUnitID":"u-cm","SpaceID":"s","ToSpaceID":"s"}}]' ;;
  *"unit data --space shop-base web"*) printf 'kind: Deployment\nmetadata: {name: web}\nspec:\n  template:\n    metadata:\n      annotations: {hash.confighub.com/web-config: confighubplaceholderweb_config}\n' ;;
  *"unit data --space shop-base db"*) printf 'kind: StatefulSet\nmetadata: {name: db}\nspec:\n  template:\n    metadata:\n      annotations: {team: shop, hash.confighub.com/web-config: confighubplaceholderweb_config}\n' ;;
  *) echo '[]' ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: dir, Context: "hub"}
	rolled, err := rollOnConfigMap(c, "shop-base", "roll")
	if err != nil {
		t.Fatal(err)
	}
	got := calls(t, log)
	for _, want := range []string{
		"space update --patch shop-base --annotation confighub-mini.roll-on-configmap=true",
		"function set --space shop-base --unit web --change-desc roll -- set-configmap-hash-annotations web-config",
		"link create --space shop-base web-to-web-config-configmap-hash web web-config-configmap --update-type TransformPaths --filename ",
		"unit update --space shop-base web --patch --resolve Link:web-to-web-config-configmap-hash",
		// db's Link was left by a later upload: it is resolved, not made again.
		"unit update --space shop-base db --patch --resolve Link:db-to-cm-hash-9",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Count(got, "link create") != 1 {
		t.Errorf("a Link made twice:\n%s", got)
	}
	if strings.Join(rolled, " ") != "StatefulSet/db Deployment/web" {
		t.Errorf("rolled %v", rolled)
	}
}

// Only the hash annotations the files lack are taken out, matched to the
// files' resource by kind, name and namespace; a CronJob's pod template is in
// its job template.
func TestExtraHashPaths(t *testing.T) {
	source := sourceDocs(nil)
	source["CronJob/clean"] = []sourceDoc{{"jobs", map[string]any{"spec": map[string]any{"jobTemplate": map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{}}}}}}}}
	data := []byte("apiVersion: batch/v1\nkind: CronJob\nmetadata: {name: clean, namespace: jobs}\nspec:\n  jobTemplate:\n    spec:\n      template:\n        metadata:\n          annotations: {hash.confighub.com/clean.cfg: abc}\n")
	writes := []hashWrite{{Link: "l", UnitID: "u", Type: "batch/v1/CronJob", Name: "jobs/clean", Path: "spec.jobTemplate.spec.template.metadata.annotations.hash~1confighub~1com/clean~1cfg"}}
	paths, names := extraHashPaths(data, writes, source)
	// The files' pod template has metadata but no annotations: the map goes.
	if len(paths) != 1 || paths[0].Path != "spec.jobTemplate.spec.template.metadata.annotations" || paths[0].Type != "batch/v1/CronJob" || strings.Join(names, ",") != "CronJob/clean" {
		t.Errorf("got %+v %v", paths, names)
	}
	source["CronJob/clean"][0].doc["spec"].(map[string]any)["jobTemplate"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["metadata"] = map[string]any{"annotations": map[string]any{}}
	paths, _ = extraHashPaths(data, writes, source)
	// An empty map in the files stays a map, so only the key goes.
	if len(paths) != 1 || paths[0].Path != "spec.jobTemplate.spec.template.metadata.annotations.hash~1confighub~1com/clean~1cfg" {
		t.Errorf("got %+v", paths)
	}
	// A chart's "annotations: null" is set back to null, not taken out.
	source["CronJob/clean"][0].doc["spec"].(map[string]any)["jobTemplate"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["metadata"] = map[string]any{"annotations": nil}
	paths, _ = extraHashPaths(data, writes, source)
	if len(paths) != 1 || !paths[0].Null || paths[0].Path != "spec.jobTemplate.spec.template.metadata.annotations" {
		t.Errorf("got %+v", paths)
	}
	// Once taken out, there is nothing more to do.
	if paths, _ := extraHashPaths([]byte("kind: CronJob\nmetadata: {name: clean}\nspec: {}\n"), writes, source); len(paths) != 0 {
		t.Errorf("got %+v", paths)
	}
}

// A pod template whose files have no metadata at all gets none back: the
// metadata the annotation made is taken out with it, and metadata the files
// hold as null is set back to null. Each map is left as the files have it, so
// the object is the same as the files but for what was approved.
func TestExtraHashPathsLeaveNoEmptyMaps(t *testing.T) {
	data := []byte("kind: Deployment\nmetadata: {name: web, namespace: shop}\nspec:\n  template:\n    metadata:\n      annotations: {hash.confighub.com/web-config: abc}\n    spec: {containers: []}\n")
	writes := []hashWrite{{Link: "l", UnitID: "u", Type: "apps/v1/Deployment", Name: "shop/web", Path: "spec.template.metadata.annotations.hash~1confighub~1com/web-config"}}
	for _, c := range []struct {
		files, path string
		null        bool
	}{
		{"spec: {template: {spec: {containers: []}}}", "spec.template.metadata", false},
		{"spec: {template: {metadata: null, spec: {containers: []}}}", "spec.template.metadata", true},
		{"spec: {template: {metadata: {}, spec: {containers: []}}}", "spec.template.metadata.annotations", false},
		{"spec: {template: {metadata: {annotations: null}, spec: {containers: []}}}", "spec.template.metadata.annotations", true},
	} {
		docs, err := documents([]byte("kind: Deployment\nmetadata: {name: web, namespace: shop}\n" + c.files + "\n"))
		if err != nil {
			t.Fatal(err)
		}
		source := map[string][]sourceDoc{"Deployment/web": {{"shop", docs[0]}}}
		paths, _ := extraHashPaths(data, writes, source)
		if len(paths) != 1 || paths[0].Path != c.path || paths[0].Null != c.null || paths[0].Value != "" {
			t.Errorf("files %s: got %+v, want %s (null %v)", c.files, paths, c.path, c.null)
		}
	}
	// Metadata with labels as well keeps them: only the annotations go.
	labelled := []byte("kind: Deployment\nmetadata: {name: web, namespace: shop}\nspec:\n  template:\n    metadata:\n      labels: {app: web}\n      annotations: {hash.confighub.com/web-config: abc}\n")
	docs, _ := documents([]byte("kind: Deployment\nmetadata: {name: web, namespace: shop}\nspec: {template: {spec: {}}}\n"))
	paths, _ := extraHashPaths(labelled, writes, map[string][]sourceDoc{"Deployment/web": {{"shop", docs[0]}}})
	if len(paths) != 1 || paths[0].Path != "spec.template.metadata.annotations" {
		t.Errorf("got %+v", paths)
	}
}

// A hash the files hold, as a hub's earlier write-back left it, keeps the
// files' value even where the Link wrote a new one before it was deleted.
func TestExtraHashPathsKeepTheFilesValue(t *testing.T) {
	data := []byte("kind: Deployment\nmetadata: {name: web, namespace: shop}\nspec:\n  template:\n    metadata:\n      annotations: {team: shop, hash.confighub.com/web-config: new}\n")
	writes := []hashWrite{{Link: "l", UnitID: "u", Type: "apps/v1/Deployment", Name: "shop/web", Path: "spec.template.metadata.annotations.hash~1confighub~1com/web-config"}}
	docs, _ := documents([]byte("kind: Deployment\nmetadata: {name: web, namespace: shop}\nspec: {template: {metadata: {annotations: {team: shop, hash.confighub.com/web-config: \"0123\"}}}}\n"))
	source := map[string][]sourceDoc{"Deployment/web": {{"shop", docs[0]}}}
	paths, names := extraHashPaths(data, writes, source)
	if len(paths) != 1 || paths[0].Path != "spec.template.metadata.annotations.hash~1confighub~1com/web-config" || paths[0].Value != `"0123"` || strings.Join(names, ",") != "Deployment/web" {
		t.Errorf("got %+v %v", paths, names)
	}
	// The same value is left alone.
	same := []byte(strings.Replace(string(data), "new", `"0123"`, 1))
	if paths, _ := extraHashPaths(same, writes, source); len(paths) != 0 {
		t.Errorf("got %+v", paths)
	}
}
