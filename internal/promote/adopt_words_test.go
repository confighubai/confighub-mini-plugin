package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// adoptSays runs adopt on a folder against a cub that answers as an empty
// hub does, except for the commands in answers, and returns what adopt
// printed, with the folder's path written DIR.
func adoptSays(t *testing.T, files map[string]string, answers map[string]string, args ...string) string {
	t.Helper()
	tmp := t.TempDir()
	cub := filepath.Join(tmp, "cub")
	script := "#!/bin/sh\nwhile [ \"${1#--}\" != \"$1\" ]; do shift 2; done\ncase \"$*\" in\n"
	for prefix, answer := range answers {
		script += "  \"" + prefix + "\"*) printf '%s\\n' '" + answer + "'; exit 0 ;;\n"
	}
	script += `esac
case "$1 $2" in
  "space get"|"unit data"|"unit get"|"component get") exit 1 ;;
  "unit list"|"changeorder list"|"trigger list"|"space list") echo '[]' ;;
esac
exit 0
`
	if err := os.WriteFile(cub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "api")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_CONTEXT", "fake")
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("CUB_MINI_STARTERS", "")
	var err error
	out := capture(t, func() { err = Adopt(cub, append([]string{dir, "--name", "api"}, args...)) })
	if err != nil {
		out += "error: " + err.Error() + "\n"
	}
	return strings.ReplaceAll(out, dir, "DIR")
}

// TestAdoptSaysWhatItLeftOutAndWhatStopsIt is what adopt prints, word for
// word, for a value that looks like a password, an environment file it
// makes no copy for, a rule the settings break, and an app made from
// another app.
func TestAdoptSaysWhatItLeftOutAndWhatStopsIt(t *testing.T) {
	said := adoptSays(t, map[string]string{
		".env":            "PORT=8080\nDB_PASSWORD=hunter2\nREPLICAS=9\n",
		".env.prod":       "PORT=9090\n",
		".env.production": "PORT=9191\n",
	}, map[string]string{
		"unit list --space api-base": `[{"Unit":{"Slug":"app","ValidationErrors":{"pattern-web/replicas-limit/vet-cel":"no"}}}]`,
	})
	for _, want := range []string{
		"ConfigHub now keeps api's settings, from .env, with .env.production for production. Your files are unchanged.\n",
		"  Your settings that differ from the defaults in pattern-web/web-service: REPLICAS=9. A new version of those defaults will not overwrite them.\n",
		"  ConfigHub did not keep DB_PASSWORD: its value looks like a password or a token. Have the app read it from a file, and name the file in a setting such as DB_PASSWORD_FILE.\n",
		"  ConfigHub did not read .env.prod: adopt makes a staging and a production copy only. To make another copy: cub variant create NAME api-base\n",
		"  These settings break the rules each change must pass: pattern-web/replicas-limit/vet-cel. Staging and production release nothing until the settings are changed to fit.\n",
		"  It keeps three copies of them: api-base, the shared settings that staging and production start from; api-staging; and api-live, for production.\n",
		"  Commit DIR/.confighub-app with the app. It records what your files matched in ConfigHub, so that cub mini upload from any clone proposes only that clone's changes.\n",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("adopt does not say %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, "Production has") {
		t.Errorf("adopt stopped by a rule still says what production has:\n%s", said)
	}

	said = adoptSays(t, map[string]string{".env": "LIMIT=60\n"}, map[string]string{
		"unit data --space orders-base app": "LIMIT=10\nREGION=eu\nconfigHub.configName=app\n",
		"space get orders-base":             `{"Space":{"Slug":"orders-base"}}`,
	}, "--pattern", "orders")
	for _, want := range []string{
		"  Your settings that differ from the defaults in orders-base/app: LIMIT=60. A new version of those defaults will not overwrite them.\n",
		"  Defaults from orders-base/app, for settings DIR does not set: REGION=eu.\n",
		"  When orders's settings change, api can take the change and keep its own values: cub mini upgrade orders-base/app --change-desc WHY\n",
		"  Production takes the shared settings only after you approve them. To see them and approve them, in a terminal of your own: cub mini approve api-live\n",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("adopt --pattern does not say %q:\n%s", want, said)
		}
	}

	said = adoptSays(t, map[string]string{".env": "LIMIT=60\n", ".env.production": "LIMIT=120\n"}, nil, "--dry-run")
	if want := "  Production would have its own settings from .env.production at once: LIMIT=120. It would take the shared settings only after you approve them.\n"; !strings.Contains(said, want) {
		t.Errorf("adopt --dry-run does not say %q:\n%s", want, said)
	}
}
