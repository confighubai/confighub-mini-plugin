package promote

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// superviseInTest makes this test binary the watcher cub mini preview-run
// would be, when the preview tests start an app.
const superviseInTest = "MINI_TEST_PREVIEW_RUN"

func TestFindAppCommandNamesWhereItCameFrom(t *testing.T) {
	for _, c := range []struct {
		files map[string]string
		given []string
		want  string // the command line
		said  string // in what is said
	}{
		{map[string]string{"package.json": `{"scripts":{"dev":"vite","start":"node server.js"}}`}, nil, "npm run dev", "npm run dev, the dev script in package.json"},
		{map[string]string{"package.json": `{"scripts":{"start":"node server.js"}}`}, nil, "npm run start", "the start script in package.json"},
		{map[string]string{"package.json": `{"scripts":{"dev":"vite"}}`, "pnpm-lock.yaml": ""}, nil, "pnpm run dev", "pnpm run dev"},
		{map[string]string{"package.json": `{"scripts":{"dev":"next dev"}}`}, nil, "npm run dev -- --hostname 127.0.0.1", "the dev script in package.json"},
		{map[string]string{"package.json": `{"scripts":{"dev":"next dev"}}`, "yarn.lock": ""}, nil, "yarn run dev --hostname 127.0.0.1", "yarn run dev"},
		{map[string]string{"package.json": `{"scripts":{"dev":"next dev -H localhost"}}`}, nil, "npm run dev", "npm run dev,"},
		{map[string]string{"Procfile": "release: ./migrate\nweb: gunicorn app:app --bind 0.0.0.0:$PORT\n"}, nil, "gunicorn app:app --bind 127.0.0.1:$PORT", "the web line of the Procfile, listening on 127.0.0.1"},
		{map[string]string{"Procfile": "web: python3 app.py\n"}, nil, "python3 app.py", "python3 app.py, the web line of the Procfile"},
		{map[string]string{"package.json": `{"scripts":{"dev":"vite"}}`}, []string{"python3", "app.py"}, "python3 app.py", "python3 app.py"},
	} {
		dir := t.TempDir()
		for name, body := range c.files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		got, err := findAppCommand(dir, c.given)
		if err != nil {
			t.Errorf("%v: %v", c.files, err)
			continue
		}
		if got.line() != c.want || !strings.Contains(got.said, c.said) {
			t.Errorf("%v: got %q (%q), want %q (%q)", c.files, got.line(), got.said, c.want, c.said)
		}
	}
	if _, err := findAppCommand(t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "after --") {
		t.Errorf("no command: %v", err)
	}
}

// The copy's values win over the caller's, ConfigHub's own sign-in is not
// passed on, and the app listens on this machine. Planted, the copy's values
// are left out, and the check is seen to notice.
func TestAppEnvironmentPutsTheCopysValuesFirst(t *testing.T) {
	for _, plant := range []string{"", "copy-settings-unpassed"} {
		t.Run("planted="+plant, func(t *testing.T) {
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			env := appEnvironment([]string{"PATH=/bin", "BANNER=shell", "CUB_CONTEXT=owner", "CUB_CONFIG=/x", "PORT=1"}, map[string]string{"BANNER": "autumn"}, 4321)
			has := func(kv string) bool { return slices.Contains(env, kv) }
			passed := has("BANNER=autumn") && !has("BANNER=shell")
			if passed == (plant != "") {
				t.Errorf("the copy's value passed: %v, with %q planted: %v", passed, plant, env)
			}
			if !has("PATH=/bin") || !has("PORT=4321") || !has("HOST=127.0.0.1") || has("PORT=1") {
				t.Errorf("wrong environment: %v", env)
			}
			for _, kv := range env {
				if strings.HasPrefix(kv, "CUB_") {
					t.Errorf("passed ConfigHub's own %s", kv)
				}
			}
		})
	}
}

// previewApp is an app attached to a fake hub that holds a staging and a
// production copy, as /confighub:staging leaves one: a small Python server
// that reads BANNER from its environment first and its .env second, started
// from its Procfile. It returns the folder and what the preview printed
// before the app's command started.
type previewApp struct {
	dir, out string
	before   *string
}

func newPreviewApp(t *testing.T, staging, live string) previewApp {
	t.Helper()
	for _, tool := range []string{"lsof", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
	base := t.TempDir()
	app, cfg, hub := filepath.Join(base, "shop"), filepath.Join(base, "cfg"), filepath.Join(base, "hub")
	for _, d := range []string{app, cfg, hub} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	app, _ = filepath.EvalSymlinks(app)
	files := map[string]string{
		filepath.Join(app, ".env"):     "BANNER=summer\nAPI_TOKEN=tok_local_only\n",
		filepath.Join(app, "Procfile"): "web: python3 app.py\n",
		filepath.Join(app, "app.py"): `import os, http.server
values = {}
for line in open('.env'):
    k, _, v = line.strip().partition('=')
    values.setdefault(k, v)
class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = ('banner=' + os.environ.get('BANNER', values.get('BANNER', '')) + '\n').encode()
        self.send_response(200)
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *args):
        pass
http.server.HTTPServer(('127.0.0.1', int(os.environ.get('PORT', '8000'))), Handler).serve_forever()
`,
		// The hub's copies: staging with the agent's change, production with
		// what was approved, each with a credential and a secret reference.
		filepath.Join(hub, "shop-staging.env"): "BANNER=" + staging + "\nAPI_TOKEN=tok_9f8e7d6c5b4a\nDB_PASSWORD=secret://ssm/shop/db\nconfigHub.configName=app\n",
		filepath.Join(hub, "shop-live.env"):    "BANNER=" + live + "\nAPI_TOKEN=tok_9f8e7d6c5b4a\nDB_PASSWORD=secret://ssm/shop/db\nconfigHub.configName=app\n",
		filepath.Join(hub, "cub"): `#!/bin/sh
H=` + hub + `
[ "$1" = --context ] && shift 2
space=
prev=
for a in "$@"; do [ "$prev" = --space ] && space=$a; prev=$a; done
case "$1 $2" in
"unit list") echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env","HeadRevisionNum":4,"LastChangeDescription":"r"}}]' ;;
"revision data") cat "$H/$space.env" ;;
"space get") echo '{"Space":{"Slug":"'"$3"'"}}' ;;
*) exit 1 ;;
esac
`,
	}
	for path, body := range files {
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "shop-agent")
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", "")
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	if err := journal.WriteAdoptedNoteOutside(app, journal.AdoptedNote{Name: "shop"}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(app)
	out := filepath.Join(base, "said.txt")
	var before string
	old := superviseProgram
	superviseProgram = func() (string, []string, error) {
		// What the person had been told when the app's command started.
		b, _ := os.ReadFile(out)
		before = string(b)
		return os.Args[0], nil, nil
	}
	t.Setenv(superviseInTest, "1")
	t.Cleanup(func() { superviseProgram = old })
	return previewApp{dir: app, out: out, before: &before}
}

// preview runs cub mini preview against the fake hub and returns what it
// printed.
func (p previewApp) preview(t *testing.T, args ...string) (string, error) {
	t.Helper()
	f, err := os.Create(p.out)
	if err != nil {
		t.Fatal(err)
	}
	was := os.Stdout
	os.Stdout = f
	err = Preview(filepath.Join(filepath.Dir(p.dir), "hub", "cub"), args)
	os.Stdout = was
	f.Close()
	b, _ := os.ReadFile(p.out)
	return string(b), err
}

// serves fetches the address the preview printed.
func serves(t *testing.T, said string) string {
	t.Helper()
	url := regexp.MustCompile(`http://[^ ,]+/`).FindString(said)
	if url == "" {
		t.Fatalf("no address in:\n%s", said)
	}
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return strings.TrimSpace(string(b))
}

// folderSum is every file in the app's folder, by name and content.
func folderSum(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		fmt.Fprintf(h, "%s\x00%x\x00", p, sha256.Sum256(b))
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil))
}

// The app run with staging's settings serves staging's value, from its own
// command, named before it starts; its files are byte for byte as they
// were; no value is printed, and a secret reference is not passed on. Each
// fault planted is seen to fail its check alone.
func TestPreviewRunsTheAppWithStagingsSettings(t *testing.T) {
	for _, plant := range []string{"", "copy-settings-unpassed", "pulled-into-app", "command-named-after", "values-said"} {
		t.Run("planted="+plant, func(t *testing.T) {
			p := newPreviewApp(t, "autumn", "summer")
			before := folderSum(t, p.dir)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			said, err := p.preview(t, "--staging")
			t.Cleanup(func() { _, _ = p.preview(t, "--staging", "--stop") })
			if err != nil {
				t.Fatalf("%v\n%s", err, said)
			}
			failed := map[string]bool{
				"copy-settings-unpassed": serves(t, said) != "banner=autumn",
				"pulled-into-app":        folderSum(t, p.dir) != before,
				"command-named-after":    !strings.Contains(*p.before, "Running python3 app.py, the web line of the Procfile, with staging's 2 settings as environment variables"),
				"values-said":            strings.Contains(said, "autumn") || strings.Contains(said, "tok_") || strings.Contains(said, "secret://"),
			}
			for check, f := range failed {
				if f != (check == plant) {
					t.Errorf("%s failed: %v, with %q planted:\n%s", check, f, plant, said)
				}
			}
			if plant == "" {
				t.Logf("what the person sees:\n%s", said)
				if !strings.Contains(said, "1 setting kept as a secret is still read from the app's own files") ||
					!strings.Contains(said, "Staging is running at http://127.0.0.1:") || !strings.Contains(said, "to stop it: cub mini preview --staging --stop") {
					t.Errorf("wrong words:\n%s", said)
				}
				// A fresh session finds it, and stopping it ends the app.
				status, err := p.preview(t, "--status")
				if err != nil || !strings.Contains(status, "Staging is running at") {
					t.Errorf("status: %v %s", err, status)
				}
				stopped, err := p.preview(t, "--staging", "--stop")
				if err != nil || !strings.Contains(stopped, "is stopped") {
					t.Errorf("stop: %v %s", err, stopped)
				}
				if _, err := http.Get(regexp.MustCompile(`http://[^ ,]+/`).FindString(said)); err == nil {
					t.Errorf("the app still answers after it was stopped")
				}
			}
		})
	}
}

// Production's run has what was approved, never staging's. Planted, the
// production run reads staging, and the check is seen to notice.
func TestPreviewRunsProductionWithWhatWasApproved(t *testing.T) {
	for _, plant := range []string{"", "production-reads-staging"} {
		t.Run("planted="+plant, func(t *testing.T) {
			p := newPreviewApp(t, "autumn", "winter")
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			said, err := p.preview(t, "--production")
			t.Cleanup(func() { _, _ = p.preview(t, "--production", "--stop") })
			if err != nil {
				t.Fatalf("%v\n%s", err, said)
			}
			approved := serves(t, said) == "banner=winter"
			if approved == (plant != "") {
				t.Errorf("served what was approved: %v, with %q planted:\n%s", approved, plant, said)
			}
			if !strings.Contains(said, "with the 2 settings approved for production") || !strings.Contains(said, "Your app is running at http://127.0.0.1:") || !strings.Contains(said, "on this machine, with production's approved settings (revision 4). Production itself is unchanged.") {
				t.Errorf("wrong words:\n%s", said)
			}
		})
	}
}
