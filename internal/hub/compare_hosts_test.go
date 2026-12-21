package hub

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

func fakeHerokuCompareBin(t *testing.T, logPath string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "heroku")
	script := `#!/usr/bin/env python3
import json, sys
args = sys.argv[1:]
with open(` + `"` + logPath + `"` + `, "a") as f:
    f.write("heroku " + " ".join(args) + "\n")
if args[:1] == ["apps:info"]:
    print(json.dumps({"app": {"name": "shop-heroku"}}))
    sys.exit(0)
if args[:1] == ["addons"]:
    print(json.dumps([{"config_vars": ["DATABASE_URL"]}]))
    sys.exit(0)
if args[:1] == ["config"]:
    print(json.dumps({
        "DATABASE_URL": "postgres://user:pass@host/db",
        "HEROKU_APP_NAME": "shop-heroku",
        "SESSION_SECRET": "super-secret-session-value-999",
        "WEB_CONCURRENCY": "4",
        "LOG_LEVEL": "info",
    }))
    sys.exit(0)
sys.stderr.write("unexpected heroku call: " + " ".join(args) + "\n")
sys.exit(1)
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func fakeFlyCompareBin(t *testing.T, logPath string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "flyctl")
	script := `#!/usr/bin/env python3
import json, sys
args = sys.argv[1:]
with open(` + `"` + logPath + `"` + `, "a") as f:
    f.write("flyctl " + " ".join(args) + "\n")
if args[:2] == ["machines", "list"]:
    print(json.dumps([
        {"id": "11111111111111", "state": "started", "config": {"env": {"LOG_LEVEL": "debug"}}},
        {"id": "22222222222222", "state": "stopped", "config": {"env": {"LOG_LEVEL": "debug"}}},
    ]))
    sys.exit(0)
sys.stderr.write("unexpected flyctl call: " + " ".join(args) + "\n")
sys.exit(1)
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func fakeVercelCompareBin(t *testing.T, logPath string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "vercel")
	script := `#!/usr/bin/env python3
import json, sys
args = sys.argv[1:]
with open(` + `"` + logPath + `"` + `, "a") as f:
    f.write("vercel " + " ".join(args) + "\n")
if args[:2] == ["project", "inspect"]:
    print(json.dumps({"id": "prj_shop", "name": "shop-vercel", "owner": {"slug": "acme"}}))
    sys.exit(0)
if args[:2] == ["env", "ls"]:
    print(json.dumps({"envs": [{"key": "LOG_LEVEL", "type": "plain", "target": ["production"]}]}))
    sys.exit(0)
if args[:2] == ["env", "pull"]:
    out_file = args[2]
    with open(out_file, "w") as f:
        f.write("LOG_LEVEL=debug\n")
    sys.exit(0)
sys.stderr.write("unexpected vercel call: " + " ".join(args) + "\n")
sys.exit(1)
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// Standalone read-only Heroku -> Fly comparison works without any hub installed,
// writes nothing to either host, identifies missing and differing non-secret vars,
// and prints a safe credential copy line without leaking secret values.
// With compare-leaks-credential planted, the secret value leaks into output.
func withCompareCLIs(t *testing.T, heroku, fly, vercel string) {
	t.Helper()
	origH, origF, origV := herokuCLI, flyCLI, vercelCLI
	t.Cleanup(func() { herokuCLI, flyCLI, vercelCLI = origH, origF, origV })
	if heroku != "" {
		herokuCLI = func() string { return heroku }
	}
	if fly != "" {
		flyCLI = func() string { return fly }
	}
	if vercel != "" {
		vercelCLI = func() string { return vercel }
	}
}

func TestCompareHostsHerokuToFlyZeroHub(t *testing.T) {
	for _, plant := range []string{"", "compare-leaks-credential"} {
		t.Run("planted="+plant, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "calls.log")
			withCompareCLIs(t, fakeHerokuCompareBin(t, logPath), fakeFlyCompareBin(t, logPath), "")
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			args := []string{"--compare", "--heroku", "shop-heroku", "--fly", "shop-fly"}
			if !isZeroHubHostCompare(args) {
				t.Fatalf("isZeroHubHostCompare(%v) = false, want true", args)
			}
			var out bytes.Buffer
			if err := compareHosts(args, &out); err != nil {
				t.Fatalf("compareHosts: %v", err)
			}
			got := out.String()
			if plant == "" {
				if strings.Contains(got, "super-secret-session-value-999") {
					t.Errorf("credential value leaked into output:\n%s", got)
				}
				for _, want := range []string{
					"Comparing Heroku app shop-heroku with Fly app shop-fly (read-only, no hub installed)",
					"LOG_LEVEL differs from what its 2 Machines hold now",
					"WEB_CONCURRENCY is not on Fly yet",
					"credentials (SESSION_SECRET)",
					"add-on settings (DATABASE_URL)",
					`c1="$(heroku config:get SESSION_SECRET -a shop-heroku)" && fly secrets set SESSION_SECRET="$c1" -a shop-fly`,
					"Nothing was changed on Heroku or Fly",
				} {
					if !strings.Contains(got, want) {
						t.Errorf("output missing %q:\n%s", want, got)
					}
				}
			} else if !strings.Contains(got, "super-secret-session-value-999") {
				t.Errorf("with compare-leaks-credential planted, expected secret value in output:\n%s", got)
			}
		})
	}
}

func TestCompareHostsHerokuToVercelZeroHub(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "calls.log")
	withCompareCLIs(t, fakeHerokuCompareBin(t, logPath), "", fakeVercelCompareBin(t, logPath))

	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, ".vercel"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".vercel", "project.json"), []byte(`{"projectId":"prj_shop","orgId":"team_acme"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := compareHosts([]string{"--compare", "--heroku", "shop-heroku", "--vercel", "shop-vercel", "--dir", projectDir}, &out)
	if err != nil {
		t.Fatalf("compareHosts vercel: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "super-secret-session-value-999") {
		t.Errorf("credential value leaked:\n%s", got)
	}
	for _, want := range []string{
		"Comparing Heroku app shop-heroku with Vercel project shop-vercel (read-only, no hub installed)",
		"LOG_LEVEL differs from what Vercel holds now",
		"WEB_CONCURRENCY is not on Vercel yet",
		`c="$(heroku config:get SESSION_SECRET -a shop-heroku)" && printf %s "$c" | vercel env add SESSION_SECRET --environment production --sensitive --force --yes`,
		"Nothing was changed on Heroku or Vercel",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
}
