package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// jobFolder makes an app's folder, a Git repository holding .env, and a cub
// configuration of the person's own, with a cub on the PATH signed in as
// user, and the folder as the working directory.
func jobFolder(t *testing.T, user string) (project, cfg string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	project = filepath.Join(home, "shop")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".env"), []byte("PORT=8080\nLOG_LEVEL=info\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(project); err == nil {
		project = resolved
	}
	cfg = filepath.Join(home, ".confighub")
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "")
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", "")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	bin := t.TempDir()
	cub := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n  \"context get -o json\") echo '{\"name\":\"mine\",\"coordinate\":{\"user\":%q}}' ;;\nesac\n", user)
	if err := os.WriteFile(filepath.Join(bin, "cub"), []byte(cub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	was, _ := os.Getwd()
	if err := os.Chdir(project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(was) })
	return project, cfg
}

// packageFiles are the files of a package as small as wholePackage takes.
func packageFiles() map[string]string {
	return map[string]string{
		"manifest.json":          "{}\n",
		"cub-plugin.yaml":        "name: mini\n",
		"bin/cub":                "#!/bin/sh\n#" + strings.Repeat("x", 1<<20+1) + "\nexit 0\n",
		"bin/confighub-mini-app": "#!/bin/sh\nexit 0\n",
	}
}

// installPackage puts an unpacked package where cub mini get puts one.
func installPackage(t *testing.T, cfg string) string {
	t.Helper()
	pkg := filepath.Join(cfg, "mini", "confighub-mini-9.9.9-"+runtime.GOOS+"-"+runtime.GOARCH)
	for name, body := range packageFiles() {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(pkg, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkg, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(pkg, "bin", "confighub-mini-app")
}

// handedJobs replaces the hand-over to the package's program, answering said.
func handedJobs(t *testing.T, said string) *[]appJobRequest {
	t.Helper()
	var got []appJobRequest
	old := handAppJob
	handAppJob = func(program, cfg string, req appJobRequest) (appJobAnswer, error) {
		got = append(got, req)
		return appJobAnswer{Said: said}, nil
	}
	t.Cleanup(func() { handAppJob = old })
	return &got
}

func TestStagingRefusesAnAgentsKey(t *testing.T) {
	_, cfg := jobFolder(t, "agent-1@serviceaccount.local")
	installPackage(t, cfg)
	handed := handedJobs(t, "connected\n")
	var out bytes.Buffer
	err := appJob("staging", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "agent's key") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("want a plain refusal, got %v", err)
	}
	if len(*handed) != 0 || out.Len() != 0 {
		t.Errorf("went on: %v %q", *handed, out.String())
	}
	// A session prepared for an agent is refused the same way.
	_, cfg = jobFolder(t, "me@example.com")
	installPackage(t, cfg)
	t.Setenv("CUB_MINI_ARRIVAL_OWNER_CONFIG", cfg)
	if err := appJob("start-from", []string{"shop"}, &out); err == nil || !strings.Contains(err.Error(), "agent's key") {
		t.Errorf("a prepared session: got %v", err)
	}
}

func TestStagingWithNoSettingsFileChangesNothing(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	if err := os.Remove(filepath.Join(project, ".env")); err != nil {
		t.Fatal(err)
	}
	handed := handedJobs(t, "connected\n")
	var out bytes.Buffer
	if err := appJob("staging", nil, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"Nothing was changed", ".env, app.env", "found none"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q: %s", want, got)
		}
	}
	if len(*handed) != 0 {
		t.Errorf("handed on: %v", *handed)
	}
	if _, err := os.Stat(filepath.Join(cfg, "mini")); err == nil {
		t.Errorf("downloaded with no settings file")
	}
}

// On a clean home with no legacy confighub-mini tarball, staging starts a
// Local Hub via official confighub/cub-server ("cub server local up") and runs
// in-process.
func TestStagingOnCleanHomeUsesCubServerNeverReleasesAPI(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")

	logFile := filepath.Join(t.TempDir(), "cub.log")
	bin := t.TempDir()
	// Stub cub starts with no active hub until `cub server local up` is called.
	stateFile := filepath.Join(t.TempDir(), "started")
	cubScript := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %q
case "$*" in
  "plugin install server")
    mkdir -p "$CUB_CONFIG/plugins/server"
    exit 0
    ;;
  "server local up")
    touch %q
    exit 0
    ;;
  *"context get -o json"*)
    if [ -f %q ]; then
      echo '{"name":"local","coordinate":{"serverURL":"http://127.0.0.1:32180","user":"admin@local.confighub.dev"}}'
    else
      echo '{"name":"default","metadata":{"description":"Default context created by cub"},"coordinate":{"serverURL":"https://hub.confighub.com"}}'
    fi
    exit 0
    ;;
  *"space list"*)
    echo '[]'
    exit 0
    ;;
esac
exit 0
`, logFile, stateFile, stateFile)
	if err := os.WriteFile(filepath.Join(bin, "cub"), []byte(cubScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")

	// Stub connect so we verify ensureHubForJob + runAppJob end-to-end without a real server.
	oldSteps := appJobSteps
	t.Cleanup(func() { appJobSteps = oldSteps })
	connected := false
	appJobSteps.connect = func(pkg, owner, context, dir, name, role, own string, adoptArgs []string) (string, bool, error) {
		connected = true
		if context != "local" {
			t.Errorf("connect got context %q, want local", context)
		}
		return "Production has what the folder held, so nothing waits for your approval now.\n", false, journal.WriteAdoptedNoteOutside(dir, journal.AdoptedNote{Name: name})
	}
	appJobSteps.apps = func(cubclient.Client) ([]string, error) { return nil, nil }
	appJobSteps.waiting = func(cub, dir string) (string, error) { return "Nothing is waiting for you.\n", nil }

	var out bytes.Buffer
	if err := appJob("staging", nil, &out); err != nil {
		t.Fatalf("appJob staging failed: %v\noutput:\n%s", err, out.String())
	}
	if !connected {
		t.Fatalf("expected staging to connect %s in-process", project)
	}
	if !strings.Contains(out.String(), "now has a staging and a production copy") {
		t.Errorf("unexpected staging output:\n%s", out.String())
	}
	logged, _ := os.ReadFile(logFile)
	if !strings.Contains(string(logged), "plugin install server") || !strings.Contains(string(logged), "server local up") {
		t.Errorf("expected cub-server plugin install + local up, got cub calls:\n%s", logged)
	}
	if installedProgram(cfg) != "" {
		t.Errorf("should not install legacy confighub-mini tarball in %s", cfg)
	}
}

// staging --help / -h and start-from --help print concise help and do not
// treat --help as a folder path.
func TestStagingAndStartFromHelpFlags(t *testing.T) {
	_, _ = jobFolder(t, "me@example.com")
	for _, tc := range []struct {
		job  string
		args []string
		want string
	}{
		{"staging", []string{"--help"}, "cub local staging [FOLDER]"},
		{"staging", []string{"-h"}, "cub local staging [FOLDER]"},
		{"staging", []string{"help"}, "cub local staging [FOLDER]"},
		{"start-from", []string{"--help"}, "cub local start-from [APP [FOLDER]]"},
		{"start-from", []string{"-h"}, "cub local start-from [APP [FOLDER]]"},
	} {
		var out bytes.Buffer
		if err := appJob(tc.job, tc.args, &out); err != nil {
			t.Errorf("%s %v returned error: %v", tc.job, tc.args, err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("%s %v output %q missing %q", tc.job, tc.args, out.String(), tc.want)
		}
	}
}

// stubSteps replaces the steps that need a hub, and returns what connect was
// asked to adopt.
func stubSteps(t *testing.T, apps []string, adopted string, starting bool, copied func(cub, project string) (string, error)) *[][]string {
	t.Helper()
	old := appJobSteps
	t.Cleanup(func() { appJobSteps = old })
	var asked [][]string
	appJobSteps.hub = func(pkg, owner string) (string, bool, bool, error) {
		if err := os.MkdirAll(filepath.Join(owner, "servers", "mini"), 0o700); err != nil {
			return "", false, false, err
		}
		return "mini", true, false, os.WriteFile(filepath.Join(owner, "servers", "mini", "runtime.json"), []byte("{}"), 0o600)
	}
	appJobSteps.apps = func(cubclient.Client) ([]string, error) { return apps, nil }
	appJobSteps.connect = func(pkg, owner, context, project, name, role, own string, adoptArgs []string) (string, bool, error) {
		asked = append(asked, adoptArgs)
		return adopted, starting, journal.WriteAdoptedNoteOutside(project, journal.AdoptedNote{Name: name})
	}
	appJobSteps.waiting = func(cub, project string) (string, error) {
		return "Nothing is waiting for you.\n", nil
	}
	appJobSteps.copyRecord = copied
	return &asked
}

// recordChanges records two sessions of an agent changing .env, as the hook
// does.
func recordChanges(t *testing.T, project string) {
	t.Helper()
	env := filepath.Join(project, ".env")
	send := func(session string, ev map[string]any) {
		ev["session_id"], ev["cwd"] = session, project
		b, _ := json.Marshal(ev)
		journal.Hook(bytes.NewReader(b), io.Discard)
	}
	send("s1", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "more logging while we find the checkout bug"})
	if err := os.WriteFile(env, []byte("PORT=8080\nLOG_LEVEL=debug\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	send("s1", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": env, "old_string": "LOG_LEVEL=info", "new_string": "LOG_LEVEL=debug"}})
	send("s1", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
	send("s2", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "serve on 9090 like the proxy expects"})
	if err := os.WriteFile(env, []byte("PORT=9090\nLOG_LEVEL=debug\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	send("s2", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": env, "old_string": "PORT=8080", "new_string": "PORT=9090"}})
	send("s2", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done."})
}

// The words a person reads for these jobs are the app's, never ConfigHub's.
func checkAppWords(t *testing.T, said string) {
	t.Helper()
	// A command's own flag or subcommand is how the person types it, not a word they read.
	words := strings.ReplaceAll(said, "--variant live", "")
	words = strings.ReplaceAll(words, "variant approve --change-order", "")
	for _, word := range []string{"Space", "Unit", "variant", "base", "change order", "Component"} {
		if strings.Contains(words, word) {
			t.Errorf("says %q:\n%s", word, said)
		}
	}
	if n := strings.Count(strings.TrimRight(said, "\n"), "\n") + 1; n > 6 {
		t.Errorf("%d lines, more than six:\n%s", n, said)
	}
}

func TestStagingConnectsTheFolder(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	recordChanges(t, project)
	asked := stubSteps(t, nil, "Production has what the folder held, so nothing waits for your approval now.\n", false,
		func(cub, project string) (string, error) {
			return "  2 changes written to shop-env-local, each with its reason or request\n", nil
		})
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("what the person sees:\n%s", said)
	want := []string{
		"shop now has a staging and a production copy of its settings, in a hub on this machine. Your files are unchanged.",
		stagingProductionSaid,
		nextSessionSaid,
		"What your agents changed here before today is in the hub too: 2 changes to 2 settings, each with its request.",
		"Production has what your files hold, so nothing waits for you now.",
		runWithCopySaid(journal.PersonCub(cfg)),
	}
	if said != strings.Join(want, "\n")+"\n" {
		t.Errorf("got:\n%s\nwant:\n%s", said, strings.Join(want, "\n"))
	}
	checkAppWords(t, said)
	if len(*asked) != 1 || strings.Join((*asked)[0], " ") != project+" --name shop --existing-baseline --note-outside --own-values" {
		t.Errorf("adopted with %v, not arrival's path", *asked)
	}
	for _, a := range (*asked)[0] {
		if a == "--approve" {
			t.Errorf("approved production")
		}
	}
}

// A folder whose only settings file is the .env.local Next.js and Vite read
// is an app's, and the staging step goes on to connect it. Planted, the
// folder is taken for no app's, as it was before, and the check notices.
func TestStagingConnectsAFolderWithOnlyEnvLocal(t *testing.T) {
	for _, plant := range []string{"", "local-env-unread"} {
		t.Run("planted="+plant, func(t *testing.T) {
			project, cfg := jobFolder(t, "me@example.com")
			installPackage(t, cfg)
			if err := os.Rename(filepath.Join(project, ".env"), filepath.Join(project, ".env.local")); err != nil {
				t.Fatal(err)
			}
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			handed := handedJobs(t, "connected\n")
			var out bytes.Buffer
			if err := appJob("staging", nil, &out); err != nil {
				t.Fatal(err)
			}
			connected := len(*handed) == 1 && out.String() == "connected\n"
			if connected == (plant != "") {
				t.Errorf("connected: %v, with %q planted: %s", connected, plant, out.String())
			}
		})
	}
}

func TestStagingInAConnectedFolderShowsWhatWaits(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	if err := journal.WriteAdoptedNoteOutside(project, journal.AdoptedNote{Name: "shop"}); err != nil {
		t.Fatal(err)
	}
	asked := stubSteps(t, []string{"shop"}, "", false, nil)
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, "already connected: shop has a staging and a production copy") || !strings.Contains(said, "Nothing is waiting for you.") {
		t.Errorf("got:\n%s", said)
	}
	if len(*asked) != 0 {
		t.Errorf("connected again: %v", *asked)
	}
}

// Started from another app, production's first settings wait for the person,
// and the command ends with the one line they run in their own terminal.
func TestStartFromLeavesProductionsFirstApprovalWaiting(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	if err := os.Rename(project, filepath.Join(filepath.Dir(project), "web")); err != nil {
		t.Fatal(err)
	}
	project = filepath.Join(filepath.Dir(project), "web")
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	asked := stubSteps(t, []string{"shop"}, "  Production takes the shared settings only after you approve them. To see them and approve them, in a terminal of your own: ~/.confighub/mini/cub mini approve web-live\n", false, nil)
	said, err := runAppJob(pkg, appJobRequest{Job: "start-from", Dir: project, From: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("what the person sees:\n%s", said)
	checkAppWords(t, said)
	if !strings.HasPrefix(said, "web now starts from shop: it has shop's shared settings and keeps the values its own files set") {
		t.Errorf("got:\n%s", said)
	}
	last := strings.Split(strings.TrimRight(said, "\n"), "\n")
	if want := "Production's first settings wait for your approval. Because Claude cannot self-approve production, review and approve them in your own terminal: " + journal.PersonCub(cfg) + " variant approve --change-order web-live"; last[len(last)-1] != want {
		t.Errorf("last line %q, want %q", last[len(last)-1], want)
	}
	if len(*asked) != 1 || strings.Join((*asked)[0], " ") != project+" --name web --pattern shop --note-outside" {
		t.Errorf("adopted with %v", *asked)
	}
	// An agent wrote production's settings in a folder adopted as staging:
	// nothing waits on an order, and the copy itself is what is approved.
	if got := waitsSaid("", "shop", true, "cub"); got != "Production's first settings wait for your approval. Because Claude cannot self-approve production, review and approve them in your own terminal: cub variant approve --change-order shop-live" {
		t.Errorf("starting values: %s", got)
	}
	// The setup report's line on approving a change order made later names
	// no change that waits.
	if got := waitsSaid("    Production takes it only once you approve a change order: cub changeorder create --space shop-base NAME ..., then cub mini approve shop-base/NAME\n", "shop", false, "cub"); got != nothingWaitsSaid {
		t.Errorf("the setup report's line was taken for a waiting change: %s", got)
	}
}

func TestStartFromListsTheAppsItCouldStartFrom(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	asked := stubSteps(t, []string{"api", "shop"}, "", false, nil)
	// With no hub yet, nothing is started to list nothing.
	said, err := runAppJob(pkg, appJobRequest{Job: "start-from", Dir: project})
	if err != nil || said != noAppsYet+"\n" {
		t.Errorf("no hub: got %q %v", said, err)
	}
	if _, err := os.Stat(filepath.Join(cfg, "servers", "mini", "runtime.json")); err == nil {
		t.Errorf("a hub was started to list nothing")
	}
	if err := os.MkdirAll(filepath.Join(cfg, "servers", "mini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "servers", "mini", "runtime.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteAdoptedNoteOutside(project, journal.AdoptedNote{Name: "shop"}); err != nil {
		t.Fatal(err)
	}
	said, err = runAppJob(pkg, appJobRequest{Job: "start-from", Dir: project})
	if err != nil || !strings.Contains(said, "start from: api. Type /confighub:start-from APP") {
		t.Errorf("listing leaves out this folder's own app: got %q %v", said, err)
	}
	said, err = runAppJob(pkg, appJobRequest{Job: "start-from", Dir: filepath.Join(filepath.Dir(project), "new"), From: "nope"})
	if err != nil || !strings.Contains(said, "no app named nope") || !strings.Contains(said, "api, shop") {
		t.Errorf("an unknown app: got %q %v", said, err)
	}
	if len(*asked) != 0 {
		t.Errorf("connected something: %v", *asked)
	}
	// From the plugin's side, with no package at all, nothing is downloaded
	// to list nothing.
	if err := os.RemoveAll(filepath.Join(cfg, "mini")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := appJob("start-from", nil, &out); err != nil || out.String() != noAppsYet+"\n" {
		t.Errorf("no package: got %q %v", out.String(), err)
	}
}

// When copying the record fails, the app is still connected, and the person
// is told how to copy it.
func TestARecordThatIsNotCopiedLeavesTheAppConnected(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	recordChanges(t, project)
	stubSteps(t, nil, "", false, func(cub, project string) (string, error) {
		return "", fmt.Errorf("cub unit create: the hub refused")
	})
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, "Your app is connected, but what your agents changed here before today was not copied into the hub (cub unit create: the hub refused). Run `cub agent push --yes` to copy it.") {
		t.Errorf("got:\n%s", said)
	}
	if journal.AdoptedName(project) != "shop" {
		t.Errorf("not connected")
	}
}

// What /confighub:why showed before the hub came is what it shows after: in
// the person's configuration, and in the agent's, which the folder's next
// sessions use. The record goes into the hub by /confighub:to-hub's own code.
func TestWhyIsUnchangedOnceTheRecordIsInTheHub(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	recordChanges(t, project)
	why := func(config string) string {
		t.Helper()
		t.Setenv("CUB_CONFIG", config)
		var out bytes.Buffer
		if err := journal.Changes([]string{"--dir", project, "--why", "LOG_LEVEL"}, &out); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CUB_CONFIG", cfg)
		return out.String()
	}
	before := why(cfg)
	if !strings.Contains(before, "more logging while we find the checkout bug") {
		t.Fatalf("nothing recorded:\n%s", before)
	}
	// A cub that takes everything the copy asks, and keeps what it was asked.
	log := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$*\" in\n  *\"space get \"*) exit 1 ;;\n  *\"space list\"*) echo '[{\"Space\":{\"Slug\":\"shop-env-base\",\"SpaceID\":\"s1\",\"ComponentID\":\"c1\"}},{\"Space\":{\"Slug\":\"shop-env-local\",\"SpaceID\":\"s2\",\"ComponentID\":\"c1\",\"Labels\":{\"Variant\":\"local\"},\"Annotations\":{\"UpstreamSpaceID\":\"s1\"}}}]' ;;\n  *\"unit list --space shop-env-local -o json\") echo '[{\"Unit\":{\"Slug\":\"shop-env\",\"ToolchainType\":\"AppConfig/Env\"}}]' ;;\n  *\"-o json\"*) echo '[]' ;;\nesac\nexit 0\n"
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	stubSteps(t, nil, "", false, func(_, project string) (string, error) {
		var said bytes.Buffer
		err := captureStdout(&said, func() error { return copyRecord(cub, []string{"--from-record", "--dir", project}) })
		return said.String(), err
	})
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, "is in the hub too: 2 changes to 2 settings") {
		t.Errorf("got:\n%s", said)
	}
	copied, _ := os.ReadFile(log)
	if !strings.Contains(string(copied), "variant upload") || !strings.Contains(string(copied), "more logging while we find the checkout bug") {
		t.Errorf("the record did not go to the hub:\n%s", copied)
	}
	if after := why(cfg); after != before {
		t.Errorf("why changed in the person's configuration:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	_, own, _ := arrivalNames(cfg, project)
	if after := why(own); after != before {
		t.Errorf("why in the folder's next sessions differs:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// An app in another folder of the project is named after the command, as
// the plugin's lines name it; the record stays the project's.
func TestStartFromTakesTheNewAppsFolder(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	installPackage(t, cfg)
	web := filepath.Join(project, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(web, ".env"), []byte("PORT=8081\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	handed := handedJobs(t, "web now starts from shop\n")
	var out bytes.Buffer
	if err := appJob("start-from", []string{"shop", "web"}, &out); err != nil {
		t.Fatal(err)
	}
	if len(*handed) != 1 || (*handed)[0].Dir != web || (*handed)[0].Record != project || (*handed)[0].From != "shop" {
		t.Errorf("handed %+v", *handed)
	}
	if err := appJob("start-from", []string{"shop", "nowhere"}, &out); err == nil || !strings.Contains(err.Error(), "is not a folder") {
		t.Errorf("a folder that is not there: %v", err)
	}
}

// With no hub, /confighub:to-hub's dry run downloads and starts nothing and
// says what --yes would do; with --yes it starts a hub on this machine by
// /confighub:staging's own code, says so, and copies.
func TestToHubWithNoHubStartsOneOnlyWithYes(t *testing.T) {
	_, cfg := jobFolder(t, "")
	handed := handedJobs(t, "")
	var out bytes.Buffer
	if err := captureStdout(&out, func() error { return toHub(nil) }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), noHubDrySaid) || !strings.Contains(out.String(), "cub agent push --local --yes") {
		t.Errorf("dry run said:\n%s", out.String())
	}
	if len(*handed) != 0 || installedProgram(cfg) != "" {
		t.Errorf("the dry run downloaded or started something")
	}
	installPackage(t, cfg)
	old := handAppJob
	handAppJob = func(program, cfg string, req appJobRequest) (appJobAnswer, error) {
		*handed = append(*handed, req)
		return appJobAnswer{Context: "mini"}, nil
	}
	t.Cleanup(func() { handAppJob = old })
	out.Reset()
	if err := captureStdout(&out, func() error { return toHub([]string{"--yes"}) }); err != nil {
		t.Fatal(err)
	}
	if len(*handed) != 1 || (*handed)[0].Job != "hub" {
		t.Errorf("handed %+v", *handed)
	}
	if !strings.Contains(out.String(), "No hub was reachable, so a hub was started on this machine for the record: mini.") {
		t.Errorf("--yes said:\n%s", out.String())
	}
	// A context named that cub does not have is still refused, not started.
	*handed = nil
	if err := captureStdout(&out, func() error { return toHub([]string{"--yes", "--context", "elsewhere"}) }); err == nil || len(*handed) != 0 {
		t.Errorf("a named context: %v, handed %+v", err, *handed)
	}
}

func TestToHubLocalCloudAndInteractiveBridge(t *testing.T) {
	_, cfg := jobFolder(t, "")
	handed := handedJobs(t, "")
	installPackage(t, cfg)

	// 1. Passing both --local and --cloud fails closed.
	if err := toHub([]string{"--local", "--cloud"}); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("expected error for --local --cloud, got %v", err)
	}

	// 2. --cloud dry-run prints Cloud Hub preview without launching anything.
	var out bytes.Buffer
	if err := captureStdout(&out, func() error { return toHub([]string{"--cloud"}) }); err != nil {
		t.Fatalf("toHub --cloud dry-run: %v", err)
	}
	if !strings.Contains(out.String(), "cub agent push --cloud --yes") {
		t.Errorf("--cloud dry-run output missing hint:\n%s", out.String())
	}

	// 3. Interactive prompt choosing [1] starts Local Hub and promotes.
	oldTTY := toHubStdinIsTTY
	oldPrompt := toHubPromptIO
	oldCloud := toHubCloudLogin
	oldHand := handAppJob
	t.Cleanup(func() {
		toHubStdinIsTTY = oldTTY
		toHubPromptIO = oldPrompt
		toHubCloudLogin = oldCloud
		handAppJob = oldHand
	})
	toHubStdinIsTTY = func() bool { return true }
	toHubPromptIO = func(io.Writer) (string, error) { return "2", nil }
	handAppJob = func(program, cfg string, req appJobRequest) (appJobAnswer, error) {
		*handed = append(*handed, req)
		return appJobAnswer{Context: "mini"}, nil
	}
	out.Reset()
	if err := captureStdout(&out, func() error { return toHub(nil) }); err != nil {
		t.Fatalf("interactive choice 2 (Local Hub): %v", err)
	}
	if len(*handed) != 1 || (*handed)[0].Job != "hub" {
		t.Errorf("interactive choice 2 handed %+v, want Local Hub start", *handed)
	}

	// 4. Interactive prompt choosing [q] stays in Zero Hub dry-run without starting anything.
	*handed = nil
	toHubPromptIO = func(io.Writer) (string, error) { return "q", nil }
	out.Reset()
	if err := captureStdout(&out, func() error { return toHub(nil) }); err != nil {
		t.Fatalf("interactive choice q: %v", err)
	}
	if len(*handed) != 0 {
		t.Errorf("interactive choice q should not start a hub, got %+v", *handed)
	}
	if !strings.Contains(out.String(), "cub agent push --cloud --yes") {
		t.Errorf("interactive choice q missing graduation hint:\n%s", out.String())
	}

	// 5. Interactive prompt choosing [1] triggers Cloud Hub login path.
	cloudCalled := false
	toHubPromptIO = func(io.Writer) (string, error) { return "1", nil }
	toHubCloudLogin = func(cub, cfg string) error {
		cloudCalled = true
		return fmt.Errorf("mock-auth-stop")
	}
	fakeBin := t.TempDir()
	fakeCub := filepath.Join(fakeBin, "cub")
	if err := os.WriteFile(fakeCub, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+":"+os.Getenv("PATH"))
	if err := captureStdout(&out, func() error { return toHub(nil) }); err == nil || !strings.Contains(err.Error(), "mock-auth-stop") || !cloudCalled {
		t.Errorf("interactive choice 2: cloudCalled=%v err=%v", cloudCalled, err)
	}
}

// A folder linked to Vercel or Fly with no settings file is handed on: the
// package's program reads production's settings from the host.
func TestStagingInAFolderLinkedToAHostGoesOn(t *testing.T) {
	for _, link := range []string{".vercel/project.json", "fly.toml"} {
		t.Run(link, func(t *testing.T) {
			project, cfg := jobFolder(t, "me@example.com")
			installPackage(t, cfg)
			if err := os.Remove(filepath.Join(project, ".env")); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(project, link)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(project, link), []byte("{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			handed := handedJobs(t, "connected\n")
			var out bytes.Buffer
			if err := appJob("staging", nil, &out); err != nil {
				t.Fatal(err)
			}
			if len(*handed) != 1 || out.String() != "connected\n" {
				t.Errorf("not handed on: %v %q", *handed, out.String())
			}
			// start-from still needs a settings file of its own.
			out.Reset()
			if err := appJob("start-from", []string{"shop"}, &out); err != nil || !strings.Contains(out.String(), "found none") {
				t.Errorf("start-from: %v %q", err, out.String())
			}
		})
	}
}

// hostStub has the folder's host hold the settings of a small shop on
// Vercel, and returns how often it was read.
func hostStub(t *testing.T, err error) *int {
	t.Helper()
	read := 0
	old := appJobSteps.readHost
	appJobSteps.readHost = func(string, string, string) (*promote.HostStart, error) {
		read++
		if err != nil {
			return nil, err
		}
		return &promote.HostStart{Host: "Vercel", Where: "Vercel project web", Production: map[string]string{"APP_BANNER": "baseline", "EDGE_CACHE_SECONDS": "60"}, Staging: map[string]string{"APP_BANNER": "preview-coral"}, Left: 2}, nil
	}
	t.Cleanup(func() { appJobSteps.readHost = old })
	return &read
}

// In a folder linked to Vercel with no settings file, production starts from
// what Vercel holds, adopted with nothing approved, and the person reads where
// production's settings came from, what stays on Vercel, what the agent may
// do, and the one command that puts a production change live there. No value
// is shown.
func TestStagingStartsProductionFromTheHost(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	if err := os.Remove(filepath.Join(project, ".env")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".vercel"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".vercel", "project.json"), []byte(`{"projectId":"prj_web","orgId":"team_1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	hostStub(t, nil)
	asked := stubSteps(t, nil, "Production has what the folder held, so nothing waits for your approval now.\n", false, nil)
	var during *promote.HostStart
	connect := appJobSteps.connect
	appJobSteps.connect = func(pkg, owner, context, project, name, role, own string, adoptArgs []string) (string, bool, error) {
		during = promote.HostStarting()
		return connect(pkg, owner, context, project, name, role, own, adoptArgs)
	}
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("what the person sees:\n%s", said)
	want := []string{
		"shop now has a staging and a production copy of its settings, in a hub on this machine. Production starts from the 2 settings Vercel project web holds for production, and staging from its 1 Preview setting. Nothing on Vercel was changed, and no settings file was written in this folder.",
		stagingProductionSaid,
		"Left on Vercel as they are, and not in the hub: 2 settings that cannot be read back, hold a credential, or are shared with another environment.",
		"Approving a production change puts it live on Vercel project web. In a terminal of your own: " + journal.PersonCub(cfg) + " variant approve --change-order shop; the first time, it asks you once whether production's settings go there.",
		nextSessionSaid,
	}
	if said != strings.Join(want, "\n")+"\n" {
		t.Errorf("got:\n%s\nwant:\n%s", said, strings.Join(want, "\n"))
	}
	checkAppWords(t, said)
	for _, value := range []string{"baseline", "60", "preview-coral"} {
		if strings.Contains(said, value) {
			t.Errorf("shows a value, %s", value)
		}
	}
	if during == nil || during.Where != "Vercel project web" {
		t.Errorf("adopt did not start from the host: %v", during)
	}
	if promote.HostStarting() != nil {
		t.Errorf("the host's settings stayed set after the job")
	}
	if len(*asked) != 1 || strings.Join((*asked)[0], " ") != project+" --name shop --existing-baseline --note-outside --own-values" {
		t.Errorf("adopted with %v", *asked)
	}
	if entries, _ := os.ReadDir(project); len(entries) != 2 {
		t.Errorf("wrote into the folder: %v", entries)
	}
}

// A link the host does not confirm connects nothing, and starts no hub; with
// settings files too, it still connects nothing.
func TestStagingConnectsNothingWhenTheHostDoesNotConfirmTheLink(t *testing.T) {
	for _, files := range []bool{false, true} {
		t.Run(fmt.Sprintf("files=%v", files), func(t *testing.T) {
			project, cfg := jobFolder(t, "me@example.com")
			pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
			if !files {
				if err := os.Remove(filepath.Join(project, ".env")); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(project, "fly.toml"), []byte("app = \"web\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			hostStub(t, promote.LinkMismatch{Why: "nothing was connected: Vercel describes another project"})
			asked := stubSteps(t, nil, "", false, nil)
			_, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
			if err == nil || !strings.Contains(err.Error(), "nothing was connected") {
				t.Errorf("not refused: %v", err)
			}
			if len(*asked) != 0 {
				t.Errorf("connected: %v", *asked)
			}
			if _, err := os.Stat(filepath.Join(cfg, "servers", "mini", "runtime.json")); err == nil {
				t.Errorf("a hub was started")
			}
		})
	}
}

// With settings files, the files start production as before; the settings
// the host holds otherwise are named, without values, with what approving
// does from now on.
func TestStagingWithFilesNamesWhatTheHostHoldsOtherwise(t *testing.T) {
	project, cfg := jobFolder(t, "me@example.com")
	pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
	if err := os.WriteFile(filepath.Join(project, ".env"), []byte("APP_BANNER=baseline\nEDGE_CACHE_SECONDS=30\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".vercel"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".vercel", "project.json"), []byte(`{"projectId":"prj_web","orgId":"team_1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	hostStub(t, nil)
	stubSteps(t, nil, "", false, nil)
	var during *promote.HostStart
	connect := appJobSteps.connect
	appJobSteps.connect = func(pkg, owner, context, project, name, role, own string, adoptArgs []string) (string, bool, error) {
		during = promote.HostStarting()
		return connect(pkg, owner, context, project, name, role, own, adoptArgs)
	}
	said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("what the person sees:\n%s", said)
	checkAppWords(t, said)
	if during != nil {
		t.Errorf("adopt started from the host, not the files")
	}
	if !strings.HasPrefix(said, "shop now has a staging and a production copy of its settings, in a hub on this machine. Your files are unchanged.") ||
		!strings.Contains(said, "Vercel project web holds other values for production than your files for EDGE_CACHE_SECONDS; the first change you approve sends your files' values there.") {
		t.Errorf("got:\n%s", said)
	}
	if strings.Contains(said, "60") || strings.Contains(said, "30") {
		t.Errorf("shows a value:\n%s", said)
	}
}

// What the person reads when Vercel shows every production setting, none of
// them, or some: the ones it will not show are named, with the command that
// sets one through ConfigHub; a credential is only counted; no value is shown.
func TestStagingSaysWhichSettingsTheHostWillNotShow(t *testing.T) {
	for _, c := range []struct {
		name  string
		start promote.HostStart
		want  []string
	}{
		{"all", promote.HostStart{Production: map[string]string{"APP_BANNER": "baseline", "EDGE_CACHE_SECONDS": "60"}},
			[]string{"Production starts from the 2 settings Vercel project web holds for production, and staging starts with the same settings."}},
		{"none", promote.HostStart{Production: map[string]string{}, Hidden: []string{"APP_BANNER", "EDGE_CACHE_SECONDS"}, Left: 1},
			[]string{"Vercel project web shows none of production's settings, so production starts with none, and staging starts with none either.",
				"Vercel holds 2 settings it will not show: APP_BANNER, EDGE_CACHE_SECONDS. They stay as they are until you set them through ConfigHub, as a production change that waits for your approval: cub mini set shop APP_BANNER=VALUE --variant live --change-desc WHY. 1 more setting stays on Vercel and out of the hub: credentials, or settings shared with another environment."}},
		{"some", promote.HostStart{Production: map[string]string{"EDGE_CACHE_SECONDS": "60"}, Hidden: []string{"APP_BANNER"}},
			[]string{"Production starts from the 1 setting Vercel project web holds for production",
				"Vercel holds 1 setting it will not show: APP_BANNER. It stays as it is until you set it through ConfigHub"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			project, cfg := jobFolder(t, "me@example.com")
			pkg := filepath.Dir(filepath.Dir(installPackage(t, cfg)))
			if err := os.Remove(filepath.Join(project, ".env")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(project, "fly.toml"), []byte("app = \"web\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			start := c.start
			start.Host, start.Where = "Vercel", "Vercel project web"
			old := appJobSteps.readHost
			appJobSteps.readHost = func(string, string, string) (*promote.HostStart, error) { return &start, nil }
			t.Cleanup(func() { appJobSteps.readHost = old })
			stubSteps(t, nil, "", false, nil)
			said, err := runAppJob(pkg, appJobRequest{Job: "staging", Dir: project})
			if err != nil {
				t.Fatal(err)
			}
			said = strings.ReplaceAll(said, journal.PersonCub(cfg)+" ", "cub ")
			t.Logf("what the person sees:\n%s", said)
			checkAppWords(t, said)
			for _, w := range c.want {
				if !strings.Contains(said, w) {
					t.Errorf("lacks %q", w)
				}
			}
			for _, v := range []string{"baseline", "60"} {
				if strings.Contains(said, v) {
					t.Errorf("shows a value, %s", v)
				}
			}
		})
	}
}
