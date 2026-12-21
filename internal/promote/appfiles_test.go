package promote

import (
	"os"
	"path/filepath"
	"testing"
)

func writeApp(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func baseValues(a appFiles) map[string]string {
	out := map[string]string{}
	for _, s := range a.base {
		out[s.Key] = s.Value
	}
	return out
}

func same(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// Noor's Terraform folder: common.tfvars read by both environments, and
// staging.tfvars and prod.tfvars beside it. The shared file is the base, and
// each environment's own file is that copy's own values: staging's copy has
// staging.tfvars's, live's has prod.tfvars's.
func TestATerraformFolderAdoptsEachEnvironmentsFileAsThatCopysOwn(t *testing.T) {
	noor := map[string]string{
		"README.md": "# api infrastructure\n\nBoth environments read common.tfvars first, then their own file:\n\n" +
			"    terraform apply -var-file=common.tfvars -var-file=staging.tfvars\n    terraform apply -var-file=common.tfvars -var-file=prod.tfvars\n",
		"common.tfvars":  "cpu = 512\nmemory_mb = 2048\nlog_retention_days = 14\n",
		"staging.tfvars": "env = \"staging\"\ndesired_count = 1\n",
		"prod.tfvars":    "env = \"prod\"\ndesired_count = 3\n",
		"variables.tf":   "variable \"env\" {}\nvariable \"cpu\" {}\nvariable \"memory_mb\" {}\nvariable \"desired_count\" {}\nvariable \"log_retention_days\" {}\n",
	}
	check := func(name string, files map[string]string) {
		t.Helper()
		got := readAppFiles(writeApp(t, files))
		if got.format != "tfvars" {
			t.Errorf("%s: format %q, want tfvars", name, got.format)
		}
		if want := env("cpu=512", "memory_mb=2048", "log_retention_days=14"); !same(baseValues(got), want) {
			t.Errorf("%s: base %v, want %v", name, baseValues(got), want)
		}
		for _, s := range got.base {
			if s.From != "common.tfvars" {
				t.Errorf("%s: %s read from %s, want common.tfvars", name, s.Key, s.From)
			}
		}
		if f := got.own["staging"]; f.File != "staging.tfvars" || !same(f.Values, env("env=staging", "desired_count=1")) {
			t.Errorf("%s: staging's own %+v", name, f)
		}
		if f := got.own["live"]; f.File != "prod.tfvars" || !same(f.Values, env("env=prod", "desired_count=3")) {
			t.Errorf("%s: live's own %+v", name, f)
		}
		if len(got.others) != 0 {
			t.Errorf("%s: left as it is: %v", name, got.others)
		}
	}
	check("as the README says", noor)
	withoutREADME := map[string]string{}
	for k, v := range noor {
		if k != "README.md" {
			withoutREADME[k] = v
		}
	}
	check("by the file names", withoutREADME)

	// What each copy has as its own is all its file sets, whatever it
	// equals: a value written for an environment is that environment's.
	got := readAppFiles(writeApp(t, noor))
	base := baseValues(got)
	base["PORT"] = "8080"
	got.own["staging"].Values["cpu"] = "512"
	own, secrets := copiesOwn(base, got.own)
	if !same(own["staging"], env("env=staging", "desired_count=1", "cpu=512")) || !same(own["live"], env("env=prod", "desired_count=3")) || len(secrets) != 0 {
		t.Errorf("own %v, secrets %v", own, secrets)
	}

	// An environment adopt makes no copy for is left as it is, and named.
	noor["dev.tfvars"] = "env = \"dev\"\ndesired_count = 1\n"
	noor["README.md"] += "    terraform apply -var-file=common.tfvars -var-file=dev.tfvars\n"
	got = readAppFiles(writeApp(t, noor))
	if len(got.others) != 1 || got.others[0] != "dev.tfvars" || len(got.own) != 2 {
		t.Errorf("with dev.tfvars: others %v, own %v", got.others, got.own)
	}

	// A folder with one terraform.tfvars and no environment beside it is the
	// base alone, as an app with only .env is.
	got = readAppFiles(writeApp(t, map[string]string{"terraform.tfvars": "cpu = 256\n", "main.tf": ""}))
	if !same(baseValues(got), env("cpu=256")) || len(got.own) != 0 {
		t.Errorf("one var file: base %v, own %v", baseValues(got), got.own)
	}
}

// An env app that keeps .env.staging and .env.production beside .env adopts
// with .env as the base and each environment's file as that copy's own; one
// with only .env adopts as before, with nothing of its own per copy.
func TestAnEnvAppsOwnStagingFileIsStagingsOwn(t *testing.T) {
	ana := map[string]string{
		".env":            "SUPABASE_URL=http://localhost:54321\nMAX_UPLOAD_MB=10\nSIGNUPS_OPEN=true\n",
		".env.staging":    "MAX_UPLOAD_MB=500\nSIGNUPS_OPEN=true\n",
		".env.production": "MAX_UPLOAD_MB=10\nSIGNUPS_OPEN=false\nSUPABASE_SERVICE_KEY=sb-77aa88bb\n",
		"server.js":       "const limit = process.env.MAX_UPLOAD_MB || 10;\n",
	}
	got := readAppFiles(writeApp(t, ana))
	if got.format != "env" {
		t.Errorf("format %q, want env", got.format)
	}
	if want := env("SUPABASE_URL=http://localhost:54321", "MAX_UPLOAD_MB=10", "SIGNUPS_OPEN=true"); !same(baseValues(got), want) {
		t.Errorf("base %v, want %v", baseValues(got), want)
	}
	if f := got.own["staging"]; f.File != ".env.staging" || !same(f.Values, env("MAX_UPLOAD_MB=500", "SIGNUPS_OPEN=true")) {
		t.Errorf("staging's own %+v", f)
	}
	if f := got.own["live"]; f.File != ".env.production" || f.Values["SIGNUPS_OPEN"] != "false" {
		t.Errorf("live's own %+v", f)
	}
	own, secrets := copiesOwn(baseValues(got), got.own)
	if !same(own["staging"], env("MAX_UPLOAD_MB=500", "SIGNUPS_OPEN=true")) {
		t.Errorf("staging's own values %v: all .env.staging sets, equal to .env or not", own["staging"])
	}
	if !same(own["live"], env("MAX_UPLOAD_MB=10", "SIGNUPS_OPEN=false")) {
		t.Errorf("live's own values %v: all .env.production sets, equal to .env or not, and no secret", own["live"])
	}
	if len(secrets) != 1 || secrets[0] != "SUPABASE_SERVICE_KEY" {
		t.Errorf("secrets %v: a secret in a copy's file is left out and named", secrets)
	}

	// Only .env: as before.
	got = readAppFiles(writeApp(t, map[string]string{".env": ana[".env"], "server.js": ana["server.js"]}))
	if got.format != "env" || len(got.own) != 0 || len(got.others) != 0 {
		t.Errorf("only .env: format %q, own %v, others %v", got.format, got.own, got.others)
	}
	if want := env("SUPABASE_URL=http://localhost:54321", "MAX_UPLOAD_MB=10", "SIGNUPS_OPEN=true"); !same(baseValues(got), want) {
		t.Errorf("only .env: base %v, want %v", baseValues(got), want)
	}
	own, _ = copiesOwn(baseValues(got), got.own)
	if len(own) != 0 {
		t.Errorf("only .env: own %v", own)
	}
}

// A file is one copy's own by its name, in the words people use: staging
// for staging, live for production. An upload of staging.tfvars goes to
// staging; common.tfvars and .env go to the base.
func TestWhichCopyAFileIsTheOwnFileOf(t *testing.T) {
	for file, want := range map[string]string{
		"staging.tfvars": "staging", "envs/stage.tfvars": "staging", ".env.staging": "staging",
		"prod.tfvars": "live", "production.tfvars": "live", ".env.production": "live", ".env.prod": "live", ".env.live": "live",
		"common.tfvars": "", "terraform.tfvars": "", "dev.tfvars": "", ".env": "", "app.env": "", ".env.development": "", "app.yaml": "",
	} {
		if got := copyOfFile(file); got != want {
			t.Errorf("copyOfFile(%q) = %q, want %q", file, got, want)
		}
	}
}

// cub mini copies writes and takes a Terraform app's copies as var files, so
// an agent edits staging's settings in the form it knows.
func TestCopiesOfATerraformAppAreVarFiles(t *testing.T) {
	held := env("cpu=512", "desired_count=1", "env=staging", "ports=[80, 443]", "public=false")
	text := settingsText("tfvars", held)
	want := "cpu = 512\ndesired_count = 1\nenv = \"staging\"\nports = [80, 443]\npublic = false\n"
	if text != want {
		t.Errorf("wrote:\n%s\nwant:\n%s", text, want)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, copyFile("tfvars"))
	if filepath.Base(path) != "app.tfvars" {
		t.Errorf("file %s, want app.tfvars", path)
	}
	_ = os.WriteFile(path, []byte(text+"# raised for the big-file tests\ndesired_count = 2\n"), 0o644)
	back, ok := readSettings(path, "tfvars")
	if !ok {
		t.Fatal("app.tfvars could not be read")
	}
	held["desired_count"] = "2"
	if !same(back, held) {
		t.Errorf("read back %v, want %v", back, held)
	}
	if settingsText("env", env("A=1")) != "A=1\n" || copyFile("env") != "app.env" {
		t.Error("an env app's copies are app.env, as before")
	}
}
