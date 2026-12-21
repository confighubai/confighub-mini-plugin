package journal

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBeforeAndSetArgs(t *testing.T) {
	dir := t.TempDir()
	before := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\nspec:\n  replicas: 2\n  template:\n    spec:\n      containers:\n      - name: api\n        image: shop/api:1.8\n        resources:\n          limits:\n            memory: 256Mi\n"
	after := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\nspec:\n  replicas: 3\n  paused: false\n  template:\n    spec:\n      containers:\n      - name: api\n        image: shop/api:1.8\n        resources:\n          limits:\n            memory: 512Mi\n      - name: redis\n        image: redis:7\n"
	path := filepath.Join(dir, "api.yaml")
	if err := os.WriteFile(path, []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
	values, _ := Diff("api.yaml", []byte(before), []byte(after))
	f := KeepFile{File: "api.yaml", Path: path, Kind: "Kubernetes", Values: values}
	got, err := Before(f)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := Diff("api.yaml", []byte(before), got); len(again) != 0 {
		t.Errorf("not the file as it was; differs in %+v\n%s", again, got)
	}
	args := map[string][]string{}
	for _, v := range values {
		a, why := SetArgs(f, v)
		if why == "" {
			args[v.Path] = a
		}
	}
	want := map[string][]string{
		"Deployment/api/spec.replicas": {"set-int-path", "apps/v1/Deployment", "spec.replicas", "3"},
		"Deployment/api/spec.paused":   {"set-bool-path", "apps/v1/Deployment", "spec.paused", "false"},
		"Deployment/api/spec.template.spec.containers[api].resources.limits.memory": {"set-string-path", "apps/v1/Deployment", "spec.template.spec.containers.?name=api.resources.limits.memory", "512Mi"},
		"Deployment/api/spec.template.spec.containers[redis].image":                 {"set-string-path", "apps/v1/Deployment", "spec.template.spec.containers.?name=redis.image", "redis:7"},
		"Deployment/api/spec.template.spec.containers[redis].name":                  {"set-string-path", "apps/v1/Deployment", "spec.template.spec.containers.?name=redis.name", "redis"},
	}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("got  %v\nwant %v", args, want)
	}

	env := filepath.Join(dir, ".env")
	_ = os.WriteFile(env, []byte("LOG_LEVEL=info\nDATABASE_PASSWORD=hunter2\nCACHE=on\n"), 0o600)
	ev, _ := Diff(".env", []byte("LOG_LEVEL=warn\nDATABASE_PASSWORD=old\n"), []byte("LOG_LEVEL=info\nDATABASE_PASSWORD=hunter2\nCACHE=on\n"))
	ef := KeepFile{File: ".env", Path: env, Kind: "Settings file", Values: ev}
	b, _ := Before(ef)
	if string(b) != "LOG_LEVEL=warn\nDATABASE_PASSWORD=hunter2\n" {
		t.Errorf("env before: %q", b)
	}
	for _, v := range ev {
		a, why := SetArgs(ef, v)
		switch v.Path {
		case "DATABASE_PASSWORD":
			if why == "" || strings.Contains(strings.Join(a, " "), "hunter2") {
				t.Errorf("a credential would be set: %v", a)
			}
		case "LOG_LEVEL":
			if !reflect.DeepEqual(a, []string{"LOG_LEVEL=info"}) {
				t.Errorf("LOG_LEVEL: %v %s", a, why)
			}
		}
	}
}

// In a file with two objects of one kind, a value is set on the one it is in.
func TestSetArgsNameTheResourceWhenAFileHoldsSeveral(t *testing.T) {
	dep := func(name, ns string, replicas string) string {
		meta := "  name: " + name + "\n"
		if ns != "" {
			meta += "  namespace: " + ns + "\n"
		}
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n" + meta + "spec:\n  replicas: " + replicas + "\n"
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "all.yaml")
	both := dep("api", "", "11") + "---\n" + dep("web", "shop", "12") + "---\napiVersion: v1\nkind: Service\nmetadata:\n  name: api\n"
	if err := os.WriteFile(path, []byte(both), 0o600); err != nil {
		t.Fatal(err)
	}
	f := KeepFile{File: "all.yaml", Path: path, Kind: "Kubernetes"}
	for value, want := range map[string][]string{
		"Deployment/api/spec.replicas": {"--resource", "Deployment/api", "set-int-path", "apps/v1/Deployment", "spec.replicas", "11"},
		"Deployment/web/spec.replicas": {"--resource", "Deployment/shop/web", "set-int-path", "apps/v1/Deployment", "spec.replicas", "12"},
	} {
		got, why := SetArgs(f, Value{Path: value, New: "x"})
		if why != "" || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q %s, want %q", value, got, why, want)
		}
	}
	one := filepath.Join(dir, "api.yaml")
	_ = os.WriteFile(one, []byte(dep("api", "", "2")), 0o600)
	if got, _ := SetArgs(KeepFile{File: "api.yaml", Path: one, Kind: "Kubernetes"}, Value{Path: "Deployment/api/spec.replicas", New: "3"}); got[0] != "set-int-path" {
		t.Errorf("one Deployment: %q", got)
	}
}
