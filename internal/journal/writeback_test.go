package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const folderAPI = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: shop
spec:
  replicas: 3   # three for the sale
  selector:
    matchLabels: {app: api}
  template:
    metadata:
      labels: {app: api}
    spec:
      containers:
      - name: api
        image: "ghcr.io/example/shop-api:1.8.2"
        resources:
          limits: {memory: 512Mi}
`

// As the hub has it after taking the vendor's next version: the reasons as
// comments, and the new image.
const hubAPI = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: shop
spec:
  replicas: 3 # the sale
  selector:
    matchLabels: {app: api}
  template:
    metadata:
      labels: {app: api}
    spec:
      containers:
      - name: api
        image: ghcr.io/example/shop-api:1.9.0
        resources:
          limits: {memory: 512Mi, # the sale peak
}
`

func TestPatchChangesOnlyTheValue(t *testing.T) {
	out, changes, rewritten, err := Patch("k8s/api.yaml", []byte(folderAPI), []byte(hubAPI))
	if err != nil || rewritten {
		t.Fatalf("err %v, rewritten %v", err, rewritten)
	}
	want := strings.Replace(folderAPI, `"ghcr.io/example/shop-api:1.8.2"`, `"ghcr.io/example/shop-api:1.9.0"`, 1)
	if string(out) != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	if len(changes) != 1 || changes[0].New != "ghcr.io/example/shop-api:1.9.0" {
		t.Errorf("changes %+v", changes)
	}
}

func TestPatchSettings(t *testing.T) {
	folder := "# Settings for the shop api\nLOG_LEVEL=warn\nDATABASE_PASSWORD=hunter2\nCACHE=on\nOLD_FLAG=1\n"
	hub := "LOG_LEVEL=warn\nDATABASE_PASSWORD=hunter2\nCACHE=on\nconfigHub.configName=shop-env\nTIMEOUT=30\n"
	out, changes, _, err := Patch(".env", []byte(folder), []byte(hub))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "# Settings for the shop api\nLOG_LEVEL=warn\nDATABASE_PASSWORD=hunter2\nCACHE=on\nTIMEOUT=30\n" {
		t.Errorf("got %q", out)
	}
	if len(changes) != 2 {
		t.Errorf("changes %+v", changes)
	}
}

func TestPatchAddsAContainer(t *testing.T) {
	hub := strings.Replace(hubAPI, "        resources:\n          limits: {memory: 512Mi, # the sale peak\n}\n",
		"        resources:\n          limits: {memory: 512Mi}\n      - name: redis\n        image: redis:7 # a cache for the sale\n", 1)
	out, _, rewritten, err := Patch("k8s/api.yaml", []byte(folderAPI), []byte(hub))
	if err != nil || !rewritten {
		t.Fatalf("err %v, rewritten %v", err, rewritten)
	}
	got := string(out)
	for _, want := range []string{"name: redis", "image: redis:7", "# three for the sale", `image: "ghcr.io/example/shop-api:1.9.0"`} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "a cache for the sale") {
		t.Errorf("the hub's reason came into the file:\n%s", got)
	}
}

// A label key holds dots and a slash; its value is named with the key in
// quotes, and found again when the file is rebuilt or written back.
func TestLabelKeys(t *testing.T) {
	folder := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\n  labels:\n    app.kubernetes.io/version: \"1.4.0\"\nspec:\n  replicas: 2\n"
	hub := strings.Replace(folder, `"1.4.0"`, `"1.5.0"`, 1)
	values, _ := Diff("api.yaml", []byte(folder), []byte(hub))
	if len(values) != 1 || values[0].Path != `Deployment/api/metadata.labels."app.kubernetes.io/version"` {
		t.Fatalf("values %+v", values)
	}
	out, _, rewritten, err := Patch("api.yaml", []byte(folder), []byte(hub))
	if err != nil || rewritten || string(out) != hub {
		t.Errorf("patch: err %v rewritten %v\n%s", err, rewritten, out)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "api.yaml")
	_ = os.WriteFile(path, []byte(hub), 0o644)
	before, err := Before(KeepFile{File: "api.yaml", Path: path, Kind: "Kubernetes", Values: values})
	if err != nil || !strings.Contains(string(before), "1.4.0") {
		t.Errorf("before: %v\n%s", err, before)
	}
	if !fitsPath("app.kubernetes.io/version", values[0].Path) {
		t.Error("the label is not found by its own key")
	}
}
