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

func TestKeepableAppConfigFormats(t *testing.T) {
	yes := []KeepFile{
		{File: "deploy.yaml", Kind: "Kubernetes"},
		{File: ".env", Kind: "Settings file"},
		{File: "app.properties", Kind: "Settings file"},
		{File: "config/phoneline.yaml", Kind: "YAML"},
		{File: "values.yaml", Kind: "Helm values"},
		{File: "docker-compose.yml", Kind: "Compose"},
		{File: "pyproject.toml", Kind: "Settings file"},
		{File: "app.ini", Kind: "Settings file"},
		{File: "config.json", Kind: "JSON"},
		{File: "wrangler.jsonc", Kind: "JSON"},
	}
	for _, f := range yes {
		if ok, why := Keepable(f); !ok {
			t.Errorf("Keepable(%+v) = false (%s), want true", f, why)
		}
	}
	no := []KeepFile{
		{File: "main.tf", Kind: "Terraform"},
		{File: "Dockerfile", Kind: "Dockerfile"},
		{File: "AGENTS.md", Kind: "Agent configuration"},
	}
	for _, f := range no {
		if ok, _ := Keepable(f); ok {
			t.Errorf("Keepable(%+v) = true, want false", f)
		}
	}
}

func TestBeforeAndSetArgsAppConfigYAML(t *testing.T) {
	dir := t.TempDir()
	// Jesper's phoneline.yaml pattern: AppConfig/YAML with configHub metadata block.
	before := "# phoneline config\nconfigHub:\n  configName: phoneline\n  configSchema: Phoneline\nforwarding:\n  enabled: false\n  ringSeconds: 20\nvoicemail:\n  maxSeconds: 120\n"
	after := "# phoneline config\nconfigHub:\n  configName: phoneline\n  configSchema: Phoneline\nforwarding:\n  enabled: true\n  ringSeconds: 30\n  fallback: voicemail\nvoicemail:\n  maxSeconds: 120\n"
	path := filepath.Join(dir, "phoneline.yaml")
	if err := os.WriteFile(path, []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
	values, ok := Diff("config/phoneline.yaml", []byte(before), []byte(after))
	if !ok {
		t.Fatal("Diff(phoneline.yaml) failed")
	}
	f := KeepFile{File: "config/phoneline.yaml", Path: path, Kind: Kind("config/phoneline.yaml", []byte(after)), Values: values}
	if ok, why := Keepable(f); !ok {
		t.Fatalf("Keepable: %s", why)
	}
	gotBefore, err := Before(f)
	if err != nil {
		t.Fatalf("Before: %v", err)
	}
	if again, _ := Diff("config/phoneline.yaml", []byte(before), gotBefore); len(again) != 0 {
		t.Errorf("Before(phoneline.yaml) differs in %+v\n%s", again, gotBefore)
	}
	if !strings.Contains(string(gotBefore), "configSchema: Phoneline") {
		t.Errorf("Before dropped configHub metadata:\n%s", gotBefore)
	}

	gotArgs := map[string][]string{}
	for _, v := range values {
		a, why := SetArgs(f, v)
		if why != "" {
			t.Fatalf("SetArgs(%s): %s", v.Path, why)
		}
		gotArgs[v.Path] = a
	}
	want := map[string][]string{
		"forwarding.enabled":     {"set-bool-path", "Phoneline", "forwarding.enabled", "true"},
		"forwarding.ringSeconds": {"set-int-path", "Phoneline", "forwarding.ringSeconds", "30"},
		"forwarding.fallback":    {"set-string-path", "Phoneline", "forwarding.fallback", "voicemail"},
	}
	if !reflect.DeepEqual(gotArgs, want) {
		t.Errorf("got  %v\nwant %v", gotArgs, want)
	}

	// SetArgsTo overrides the value for an earlier step while preserving schema & type.
	if a, why := SetArgsTo(f, Value{Path: "forwarding.ringSeconds", Old: "20", New: "25"}); why != "" || !reflect.DeepEqual(a, []string{"set-int-path", "Phoneline", "forwarding.ringSeconds", "25"}) {
		t.Errorf("SetArgsTo(ringSeconds=25) = %v %q", a, why)
	}
}

func TestBeforeAndSetArgsAppConfigTOML(t *testing.T) {
	dir := t.TempDir()
	before := "[database]\nmax_conns = 50 # RDS connection ceiling\nhost = \"db.internal\"\nssl = true\n\n[worker]\nzip_code = \"01234\"\n"
	after := "[database]\nmax_conns = 80 # RDS connection ceiling\nhost = \"db-new.internal\"\nssl = false\nretries = 3\n\n[worker]\nzip_code = \"02138\"\n"
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
	values, ok := Diff("config.toml", []byte(before), []byte(after))
	if !ok {
		t.Fatal("Diff(config.toml) failed")
	}
	f := KeepFile{File: "config.toml", Path: path, Kind: Kind("config.toml", []byte(after)), Values: values}
	gotBefore, err := Before(f)
	if err != nil {
		t.Fatalf("Before(toml): %v", err)
	}
	if again, _ := Diff("config.toml", []byte(before), gotBefore); len(again) != 0 {
		t.Errorf("Before(toml) differs in %+v\n%s", again, gotBefore)
	}
	if !strings.Contains(string(gotBefore), `host = "db.internal"`) {
		t.Errorf("TOML string quoting lost:\n%s", gotBefore)
	}
	if !strings.Contains(string(gotBefore), "max_conns = 50 # RDS connection ceiling") {
		t.Errorf("TOML inline comment lost:\n%s", gotBefore)
	}
	if strings.Contains(string(gotBefore), "retries") {
		t.Errorf("newly added TOML key should be removed from Before:\n%s", gotBefore)
	}

	gotArgs := map[string][]string{}
	for _, v := range values {
		a, why := SetArgs(f, v)
		if why != "" {
			t.Fatalf("SetArgs(%s): %s", v.Path, why)
		}
		gotArgs[v.Path] = a
	}
	want := map[string][]string{
		"database.max_conns": {"set-int-path", "NoSchema", "database.max_conns", "80"},
		"database.host":      {"set-string-path", "NoSchema", "database.host", "db-new.internal"},
		"database.ssl":       {"set-bool-path", "NoSchema", "database.ssl", "false"},
		"database.retries":   {"set-int-path", "NoSchema", "database.retries", "3"},
		// Quoted numeric string in TOML must stay a string!
		"worker.zip_code": {"set-string-path", "NoSchema", "worker.zip_code", "02138"},
	}
	if !reflect.DeepEqual(gotArgs, want) {
		t.Errorf("got  %v\nwant %v", gotArgs, want)
	}
}

func TestBeforeAndSetArgsAppConfigJSONCAndINI(t *testing.T) {
	dir := t.TempDir()
	beforeJSONC := "{\n  // Cloudflare worker config\n  \"name\": \"shop-worker\",\n  \"vars\": {\n    \"RATE_LIMIT\": \"600\",\n    \"MAX_RETRIES\": 3,\n    \"STRICT\": true,\n  },\n}\n"
	afterJSONC := "{\n  // Cloudflare worker config\n  \"name\": \"shop-worker\",\n  \"vars\": {\n    \"RATE_LIMIT\": \"100\",\n    \"MAX_RETRIES\": 5,\n    \"STRICT\": false,\n    \"NEW_FLAG\": \"on\",\n  },\n}\n"
	jpath := filepath.Join(dir, "wrangler.jsonc")
	if err := os.WriteFile(jpath, []byte(afterJSONC), 0o600); err != nil {
		t.Fatal(err)
	}
	jvals, ok := Diff("wrangler.jsonc", []byte(beforeJSONC), []byte(afterJSONC))
	if !ok {
		t.Fatal("Diff(wrangler.jsonc) failed")
	}
	jf := KeepFile{File: "wrangler.jsonc", Path: jpath, Kind: Kind("wrangler.jsonc", []byte(afterJSONC)), Values: jvals}
	gotJSON, err := Before(jf)
	if err != nil {
		t.Fatalf("Before(jsonc): %v", err)
	}
	// Must be strict valid JSON (no // comments, no trailing commas) matching beforeJSONC.
	if strings.Contains(string(gotJSON), "//") {
		t.Errorf("Before(jsonc) still contains comments:\n%s", gotJSON)
	}
	if again, ok := Diff("wrangler.json", []byte(stripJSONC([]byte(beforeJSONC))), gotJSON); !ok || len(again) != 0 {
		t.Errorf("Before(jsonc) differs ok=%v in %+v\n%s", ok, again, gotJSON)
	}
	gotArgs := map[string][]string{}
	for _, v := range jvals {
		a, why := SetArgs(jf, v)
		if why != "" {
			t.Fatalf("SetArgs(%s): %s", v.Path, why)
		}
		gotArgs[v.Path] = a
	}
	wantJSON := map[string][]string{
		"vars.RATE_LIMIT":  {"set-string-path", "NoSchema", "vars.RATE_LIMIT", "100"},
		"vars.MAX_RETRIES": {"set-int-path", "NoSchema", "vars.MAX_RETRIES", "5"},
		"vars.STRICT":      {"set-bool-path", "NoSchema", "vars.STRICT", "false"},
		"vars.NEW_FLAG":    {"set-string-path", "NoSchema", "vars.NEW_FLAG", "on"},
	}
	if !reflect.DeepEqual(gotArgs, wantJSON) {
		t.Errorf("jsonc got  %v\nwant %v", gotArgs, wantJSON)
	}

	// INI file with [sections]
	beforeINI := "[server]\nport = 8080\nmode = prod\n"
	afterINI := "[server]\nport = 9090\nmode = staging\n"
	ipath := filepath.Join(dir, "app.ini")
	if err := os.WriteFile(ipath, []byte(afterINI), 0o600); err != nil {
		t.Fatal(err)
	}
	ivals, ok := Diff("app.ini", []byte(beforeINI), []byte(afterINI))
	if !ok {
		t.Fatal("Diff(app.ini) failed")
	}
	inf := KeepFile{File: "app.ini", Path: ipath, Kind: Kind("app.ini", []byte(afterINI)), Values: ivals}
	gotINI, err := Before(inf)
	if err != nil {
		t.Fatalf("Before(ini): %v", err)
	}
	if again, _ := Diff("app.ini", []byte(beforeINI), gotINI); len(again) != 0 {
		t.Errorf("Before(ini) differs in %+v\n%s", again, gotINI)
	}
	if a, why := SetArgs(inf, ivals[0]); why != "" || len(a) != 1 || !strings.Contains(a[0], "=") {
		t.Errorf("SetArgs(ini) = %v %q", a, why)
	}
}
