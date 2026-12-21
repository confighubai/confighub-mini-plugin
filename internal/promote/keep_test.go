package promote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAtPath(t *testing.T) {
	docs, err := documents([]byte(`apiVersion: apps/v1
kind: Deployment
spec:
  template:
    spec:
      containers:
      - name: sidecar
        image: a
      - name: app
        image: b
        resources:
          limits:
            memory: 1Gi
`))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]any{
		"spec.template.spec.containers.1.image":                           "b",
		"spec.template.spec.containers.?name=app.resources.limits.memory": "1Gi",
		"spec.template.spec.containers.?name=none.image":                  nil,
		"spec.template.spec.containers.7.image":                           nil,
		"spec.replicas":                                                   nil,
	} {
		if got := atPath(docs[0], path); got != want {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
}

func TestAsPaths(t *testing.T) {
	for _, c := range []struct {
		function string
		args     []string
		want     []string
	}{
		{"replicas", []string{"4"}, []string{"spec.replicas=4"}},
		{"set-container-image", []string{"web", "nginx:1.27.3-alpine"}, []string{"spec.template.spec.containers.?name=web.image=nginx:1.27.3-alpine"}},
		{"env", []string{"web", "A=1", "B=x=y"}, []string{"spec.template.spec.containers.?name=web.env.?name=A.value=1", "spec.template.spec.containers.?name=web.env.?name=B.value=x=y"}},
		{"set-string-path", []string{"*", "a.b", "c"}, []string{"a.b=c"}},
		{"env", []string{"web", "NOEQUALS"}, nil},
		{"set-annotation", []string{"k", "v"}, nil},
	} {
		var got []string
		for _, p := range asPaths(c.function, c.args) {
			got = append(got, p.path+"="+p.value)
		}
		if len(got) != len(c.want) {
			t.Errorf("%s %v: got %v, want %v", c.function, c.args, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s %v: got %v, want %v", c.function, c.args, got, c.want)
			}
		}
	}
}

func TestAnEnvFileIsReadAsOneResource(t *testing.T) {
	doc := envDocument([]byte("PORT=8080\n# a note\nLOG_LEVEL=debug\nURL=http://x/?a=b\nconfigHub.configName=app\n"))
	for path, want := range map[string]any{"LOG_LEVEL": "debug", "URL": "http://x/?a=b", "PORT": "8080", "REPLICAS": nil, "# a note": nil} {
		if got := atPath(doc, path); got != want {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
	if hub, _ := doc["configHub"].(map[string]any); hub == nil || hub["configName"] != "app" {
		t.Errorf("configHub.configName: got %v", doc["configHub"])
	}
}

func TestASettingsFileIsReadAsAnAppWouldReadIt(t *testing.T) {
	got := envValues("# a note\nexport PORT=3000\nLOG_LEVEL = debug\nNAME=\"notes app\"\nconfigHub.configName=app\nnot a setting\nURL=http://x/?a=b\n")
	want := map[string]string{"PORT": "3000", "LOG_LEVEL": "debug", "NAME": "notes app", "URL": "http://x/?a=b"}
	if len(got) != len(want) {
		t.Errorf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
	for k, secret := range map[string]bool{"DATABASE_PASSWORD": true, "API_TOKEN": true, "SESSION_SECRET": true, "OPENAI_API_KEY": true, "DATABASE_PASSWORD_FILE": false, "TOKENS_PER_MINUTE": false} {
		if secretSetting(k, "") != secret {
			t.Errorf("%s: secret is %v", k, !secret)
		}
	}
}

func TestSettingsAreFoundWhereAppsKeepThem(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".env", "PORT=4000\n")
	write("docker-compose.yml", "services:\n  web:\n    environment:\n      - LOG_LEVEL=warn\n      - PORT=5000\n  db:\n    environment:\n      POSTGRES_DB: notes\n      REDIS_URL: ${REDIS_URL:-redis://localhost:6379}\n")
	write("src/server.js", "const port = process.env.PORT || 3000;\nconst name = process.env.APP_NAME ?? 'notes';\nconst key = process.env['STRIPE_SECRET_KEY'];\n")
	write("worker.py", "import os\nRETRIES = int(os.environ.get('RETRIES', 3))\nURL = os.getenv(\"WEBHOOK_URL\")\nclass Settings(BaseSettings):\n    database_url: str = \"sqlite:///app.db\"\n    debug: bool = False\n\nx = 1\n")
	write("main.go", "package main\nimport \"os\"\nvar region = os.Getenv(\"REGION\")\ntype C struct {\n\tTimeout string `env:\"TIMEOUT\" envDefault:\"5s\"`\n}\n")
	write("node_modules/x/index.js", "process.env.NOT_THE_APPS\n")
	got := map[string]setting{}
	for _, s := range findSettings(dir) {
		got[s.Key] = s
	}
	for k, want := range map[string]string{"PORT": "4000", "LOG_LEVEL": "warn", "POSTGRES_DB": "notes", "REDIS_URL": "redis://localhost:6379",
		"APP_NAME": "notes", "RETRIES": "3", "DATABASE_URL": "sqlite:///app.db", "DEBUG": "False", "TIMEOUT": "5s"} {
		if s, ok := got[k]; !ok || s.Value != want || s.NoValue {
			t.Errorf("%s: got %+v, want %q", k, got[k], want)
		}
	}
	for _, k := range []string{"WEBHOOK_URL", "REGION", "STRIPE_SECRET_KEY"} {
		if s, ok := got[k]; !ok || !s.NoValue {
			t.Errorf("%s: got %+v, want it found with no value", k, s)
		}
	}
	if _, ok := got["NOT_THE_APPS"]; ok {
		t.Error("a setting read by a dependency in node_modules was taken as the app's")
	}
	if len(got) != 12 {
		t.Errorf("found %d settings: %v", len(got), got)
	}
	if !secretSetting("DATABASE_URL", "postgres://app:hunter2@db:5432/notes") || secretSetting("DATABASE_URL", "postgres://db:5432/notes") {
		t.Error("a URL with a password in it is a secret, and one without is not")
	}
}

// TestFindSettingsInApps writes what findSettings finds in each app under
// ADOPT_APPS, for examples/adopt/eval-settings to grade. It does nothing otherwise.
func TestFindSettingsInApps(t *testing.T) {
	root := os.Getenv("ADOPT_APPS")
	if root == "" {
		t.Skip("ADOPT_APPS names no folder of apps")
	}
	dirs, _ := filepath.Glob(filepath.Join(root, "*", "app"))
	for _, d := range dirs {
		var out []map[string]any
		for _, s := range findSettings(d) {
			out = append(out, map[string]any{"key": s.Key, "value": s.Value, "no_value": s.NoValue, "from": s.From, "secret": secretSetting(s.Key, s.Value)})
		}
		b, _ := json.Marshal(out)
		if err := os.WriteFile(filepath.Join(filepath.Dir(d), "found.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSettingsReadThroughTheAppsOwnHelpers(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"main.go":       "addr := flag.String(\"addr\", envOr(\"LISTEN_ADDR\", \":8080\"), \"listen\")\nprefix := env(\"KEY_PREFIX\", \"lb:\")\n",
		"src/config.js": "const env = process.env;\nmodule.exports = { redis: env.REDIS_URL || 'redis://localhost:6379', user: env.SMTP_USER };\nconst { PORT = 3000, HOST } = process.env;\n",
		"app.py":        "from openai import AsyncOpenAI\nclient = AsyncOpenAI()\n",
		"main_test.go":  "os.Setenv(\"ONLY_IN_TESTS\", \"1\")\nx := getenv(\"ALSO_ONLY_IN_TESTS\", \"1\")\n",
		"test_app.py":   "os.environ.setdefault(\"OPENAI_API_KEY\", \"test-key\")\n",
		"src/mailer.js": "export function make(env = process.env) {\n  return env.SMTP_PASS && env.SMTP_PORT || '587';\n}\n",
	}
	for name, text := range files {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]setting{}
	for _, s := range findSettings(dir) {
		got[s.Key] = s
	}
	for k, want := range map[string]string{"LISTEN_ADDR": ":8080", "KEY_PREFIX": "lb:", "REDIS_URL": "redis://localhost:6379", "PORT": "3000"} {
		if got[k].Value != want || got[k].NoValue {
			t.Errorf("%s: got %+v, want %q", k, got[k], want)
		}
	}
	if got["SMTP_PORT"].Value != "587" {
		t.Errorf("SMTP_PORT, read through a parameter that defaults to process.env: %+v", got["SMTP_PORT"])
	}
	for _, k := range []string{"SMTP_USER", "HOST", "OPENAI_API_KEY", "SMTP_PASS"} {
		if s, ok := got[k]; !ok || !s.NoValue {
			t.Errorf("%s: got %+v, want it found with no value", k, s)
		}
	}
	for _, k := range []string{"ONLY_IN_TESTS", "ALSO_ONLY_IN_TESTS"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s is set only in a test, and was taken as the app's", k)
		}
	}
	if len(got) != 9 {
		t.Errorf("found %d: %v", len(got), got)
	}
	if !secretSetting("SMTP_PASS", "") {
		t.Error("SMTP_PASS is a secret")
	}
}
