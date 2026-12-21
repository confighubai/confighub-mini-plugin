package promote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

// fakeHerokuState names the folder the heroku stand-in below keeps its state
// in. The stand-in is this test binary.
const fakeHerokuState = "HEROKU_TEST_FAKE_HEROKU"

// fakeHerokuApp is one app the stand-in holds.
type fakeHerokuApp struct {
	Name     string            `json:"name"`
	Pipeline string            `json:"pipeline,omitempty"`
	Stage    string            `json:"stage,omitempty"`
	Config   map[string]string `json:"config"`
	// Addons is the config vars each add-on sets, and Attached the names
	// of attachments, each of which sets NAME_URL.
	Addons   [][]string `json:"addons,omitempty"`
	Attached []string   `json:"attached,omitempty"`
	Release  int        `json:"release"`
}

// fakeHeroku answers as the heroku command does, in the forms its source
// prints: apps:info with the app inside "app" and its pipeline coupling as
// an object; config as one flat object; addons as a list; pipelines:info as
// {"pipeline":...,"apps":[...]} with each coupling under
// "pipelineCoupling"; and config:set, which prints its progress and the
// release on standard error and the values it set on standard output. With
// the file other-form in its folder it answers in the other forms read: the
// app's fields at the top level with a coupling list of one, config vars
// wrapped in an object, add-ons wrapped in "addons", a bare list of
// pipeline apps with "pipeline_coupling", each after a line of text on
// standard output. It always writes a line to standard error. It logs
// commands and names, never values.
func fakeHeroku(args []string) int {
	state := os.Getenv(fakeHerokuState)
	var logged []string
	for _, a := range args {
		if k, _, ok := strings.Cut(a, "="); ok {
			a = k + "=..."
		}
		logged = append(logged, a)
	}
	f, _ := os.OpenFile(filepath.Join(state, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	fmt.Fprintln(f, strings.Join(logged, " "))
	f.Close()
	fmt.Fprintln(os.Stderr, " ›   Warning: heroku update available from 10.0.0 to 10.1.0.")
	if len(args) == 0 {
		return 2
	}
	if _, err := os.Stat(filepath.Join(state, "fail-"+args[0])); err == nil {
		return 1
	}
	_, other := os.Stat(filepath.Join(state, "other-form"))
	alt := other == nil
	flag := func(name string) string {
		for i, a := range args {
			if a == name && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	load := func(name string) (fakeHerokuApp, bool) {
		var a fakeHerokuApp
		b, err := os.ReadFile(filepath.Join(state, "apps", name+".json"))
		return a, err == nil && json.Unmarshal(b, &a) == nil
	}
	print := func(v any) {
		if alt {
			fmt.Println("Heroku CLI notice: this output may change")
		}
		b, _ := json.MarshalIndent(v, "", "  ")
		os.Stdout.Write(append(b, '\n'))
	}
	app, ok := load(flag("-a"))
	switch args[0] {
	case "apps:info":
		if !ok {
			fmt.Fprintln(os.Stderr, " ›   Error: Couldn't find that app.")
			return 1
		}
		name := app.Name
		if b, err := os.ReadFile(filepath.Join(state, "describe-as")); err == nil {
			name = strings.TrimSpace(string(b))
		}
		fields := map[string]any{"name": name, "id": "id-" + app.Name}
		var c any
		if app.Pipeline != "" {
			c = map[string]any{"stage": app.Stage, "app": map[string]any{"id": "id-" + app.Name}, "pipeline": map[string]any{"id": "pid-" + app.Pipeline, "name": app.Pipeline}}
		}
		if alt {
			if c != nil {
				fields["pipeline_coupling"] = []any{c}
			}
			print(fields)
		} else {
			print(map[string]any{"addons": []any{}, "app": fields, "collaborators": []any{}, "dynos": []any{}, "pipeline_coupling": c})
		}
	case "config:get":
		// As heroku config:get prints it: the value, then a newline. A
		// failed read is asked for by the test's environment.
		if !ok || len(args) < 2 || os.Getenv("HEROKU_TEST_FAIL_CONFIG_GET") != "" {
			return 1
		}
		fmt.Println(app.Config[args[1]])
	case "config":
		if !ok {
			return 1
		}
		if alt {
			print(map[string]any{"config_vars": app.Config})
		} else {
			print(app.Config)
		}
	case "addons":
		if !ok {
			return 1
		}
		var list []any
		for _, vars := range app.Addons {
			list = append(list, map[string]any{"config_vars": vars, "app": map[string]any{"name": app.Name}})
		}
		for _, name := range app.Attached {
			list = append(list, map[string]any{"config_vars": []string{}, "attachments": []any{map[string]any{"name": name, "app": map[string]any{"name": app.Name}}}})
		}
		if list == nil {
			list = []any{}
		}
		if alt {
			print(map[string]any{"addons": list})
		} else {
			print(list)
		}
	case "pipelines:info":
		pipeline := strings.TrimPrefix(args[1], "pid-")
		entries, _ := os.ReadDir(filepath.Join(state, "apps"))
		var apps []any
		for _, e := range entries {
			a, _ := load(strings.TrimSuffix(e.Name(), ".json"))
			if a.Pipeline != pipeline {
				continue
			}
			c := map[string]any{"stage": a.Stage}
			if alt {
				apps = append(apps, map[string]any{"name": a.Name, "pipeline_coupling": c})
			} else {
				apps = append(apps, map[string]any{"name": a.Name, "id": "id-" + a.Name, "pipelineCoupling": c})
			}
		}
		if alt {
			print(apps)
		} else {
			print(map[string]any{"pipeline": map[string]any{"id": "pid-" + pipeline, "name": pipeline}, "apps": apps})
		}
	case "config:set":
		if !ok {
			return 1
		}
		var names []string
		for _, a := range args[1:] {
			if k, v, ok := strings.Cut(a, "="); ok {
				app.Config[k] = v
				names = append(names, k)
				fmt.Printf("%s: %s\n", k, v)
			}
		}
		app.Release++
		fmt.Fprintf(os.Stderr, "Setting %s and restarting ⬢ %s... done, v%d\n", strings.Join(names, ", "), app.Name, app.Release)
		b, _ := json.Marshal(app)
		os.WriteFile(filepath.Join(state, "apps", app.Name+".json"), b, 0o644)
	default:
		return 2
	}
	return 0
}

// herokuWorld is a folder linked to the Heroku app shop by its Git remote,
// and the heroku stand-in that holds shop and its pipeline's staging app.
type herokuWorld struct {
	t             *testing.T
	folder, state string
}

const herokuStripe = "sk_" + "live_51HerokuStandInKey0000000000"

func newHerokuState(t *testing.T, folder, state string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(state, "apps"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRemote(t, folder, "heroku", "https://git.heroku.com/shop.git")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(state, "bin", "heroku")
	os.MkdirAll(filepath.Dir(bin), 0o755)
	write(t, bin, fmt.Sprintf("#!/bin/sh\n%s=%q exec %q \"$@\"\n", fakeHerokuState, state, exe), 0o755)
	was := herokuBin
	herokuBin = func() string { return bin }
	t.Cleanup(func() { herokuBin = was })
}

func newHerokuWorld(t *testing.T) *herokuWorld {
	t.Helper()
	dir := t.TempDir()
	w := &herokuWorld{t: t, folder: filepath.Join(dir, "shop"), state: filepath.Join(dir, "heroku")}
	os.MkdirAll(w.folder, 0o755)
	newHerokuState(t, w.folder, w.state)
	w.app(fakeHerokuApp{Name: "shop", Pipeline: "shop-pipe", Stage: "production", Config: map[string]string{
		"APP_BANNER": "baseline", "WEB_CONCURRENCY": "4",
		"DATABASE_URL": "postgres://u:p4ss@ec2.compute.amazonaws.com:5432/d1", "REDIS_URL": "redis://h:6379",
		"STRIPE_KEY": herokuStripe, "HEROKU_APP_NAME": "shop",
	}, Addons: [][]string{{"DATABASE_URL"}}, Attached: []string{"REDIS"}})
	w.app(fakeHerokuApp{Name: "shop-staging", Pipeline: "shop-pipe", Stage: "staging", Config: map[string]string{
		"APP_BANNER": "staging-teal", "WEB_CONCURRENCY": "2", "DATABASE_URL": "postgres://u:p@staging-db/d2",
	}, Addons: [][]string{{"DATABASE_URL"}}})
	return w
}

func (w *herokuWorld) app(a fakeHerokuApp) {
	b, _ := json.Marshal(a)
	write(w.t, filepath.Join(w.state, "apps", a.Name+".json"), string(b), 0o644)
}

func (w *herokuWorld) read(file string) string {
	b, _ := os.ReadFile(filepath.Join(w.state, file))
	return string(b)
}

// gitRemote gives folder a Git repository with one remote, as heroku
// git:remote writes it.
func gitRemote(t *testing.T, folder, remote, url string) {
	t.Helper()
	os.MkdirAll(filepath.Join(folder, ".git"), 0o755)
	write(t, filepath.Join(folder, ".git", "config"), fmt.Sprintf("[core]\n\tbare = false\n[remote \"%s\"]\n\turl = %s\n\tfetch = +refs/heads/*:refs/remotes/%s/*\n", remote, url, remote), 0o644)
}

func herokuApp(t *testing.T, state, name string) fakeHerokuApp {
	var a fakeHerokuApp
	b, _ := os.ReadFile(filepath.Join(state, "apps", name+".json"))
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// A folder linked to a Heroku app in a pipeline: production starts from the
// production app's config vars that can come into the hub, and staging from
// the staging app's. Credentials, the config vars the app's add-ons set and
// Heroku's own stay on Heroku, counted; Heroku is only read, whichever form
// the heroku command prints.
func TestStartFromHerokuReadsTheConfigVarsAndThePipeline(t *testing.T) {
	for _, form := range []string{"source", "other"} {
		t.Run(form, func(t *testing.T) {
			w := newHerokuWorld(t)
			if form == "other" {
				write(t, filepath.Join(w.state, "other-form"), "", 0o644)
			}
			h, err := ReadHostStart(w.folder)
			if err != nil {
				t.Fatal(err)
			}
			if h.Host != "Heroku" || h.Where != "Heroku app shop" || h.App != "shop" || h.StagingApp != "shop-staging" {
				t.Errorf("starts from %+v", h)
			}
			if envLine(h.Production) != "APP_BANNER=baseline WEB_CONCURRENCY=4" || h.Left != 4 {
				t.Errorf("production %s, %d left; want two settings and four left: the database, the attachment, the key and Heroku's own", envLine(h.Production), h.Left)
			}
			if envLine(h.Staging) != "APP_BANNER=staging-teal WEB_CONCURRENCY=2" || h.StagingWhere != "Heroku app shop-staging" {
				t.Errorf("staging %s from %s", envLine(h.Staging), h.StagingWhere)
			}
			for _, l := range strings.Split(strings.TrimSpace(w.read("calls")), "\n") {
				if !strings.HasPrefix(l, "apps:info") && !strings.HasPrefix(l, "config -a") && !strings.HasPrefix(l, "addons") && !strings.HasPrefix(l, "pipelines:info") {
					t.Errorf("ran %q on Heroku", l)
				}
			}
		})
	}
}

// The folder's remote may name the staging app: production is still the
// pipeline's production app, and staging the app the remote names.
func TestStartFromHerokuWhenTheRemoteNamesTheStagingApp(t *testing.T) {
	w := newHerokuWorld(t)
	gitRemote(t, w.folder, "staging", "git@heroku.com:shop-staging.git")
	h, err := ReadHostStart(w.folder)
	if err != nil {
		t.Fatal(err)
	}
	if h.App != "shop" || h.StagingApp != "shop-staging" {
		t.Errorf("production %s, staging %s", h.App, h.StagingApp)
	}
}

// With no pipeline, staging starts as production does; an app the person
// names is read the same way, with no Git remote; two remotes neither of
// which is production in a pipeline connect nothing.
func TestStartFromHerokuWithoutAPipelineOrARemote(t *testing.T) {
	w := newHerokuWorld(t)
	w.app(fakeHerokuApp{Name: "shop", Config: map[string]string{"APP_BANNER": "baseline"}})
	h, err := ReadHostStart(w.folder)
	if err != nil || h.Staging != nil || h.StagingApp != "" {
		t.Errorf("no pipeline: %+v %v", h, err)
	}
	os.RemoveAll(filepath.Join(w.folder, ".git"))
	if h, err := ReadHostStart(w.folder); h != nil || err != nil {
		t.Errorf("no remote and nothing named: %+v %v", h, err)
	}
	h, err = ReadHostStartNamed(w.folder, "shop")
	if err != nil || h.App != "shop" || envLine(h.Production) != "APP_BANNER=baseline" {
		t.Errorf("named: %+v %v", h, err)
	}
	w.app(fakeHerokuApp{Name: "shop-two", Config: map[string]string{"APP_BANNER": "x"}})
	os.MkdirAll(filepath.Join(w.folder, ".git"), 0o755)
	write(t, filepath.Join(w.folder, ".git", "config"), "[remote \"heroku\"]\n\turl = https://git.heroku.com/shop.git\n[remote \"two\"]\n\turl = https://git.heroku.com/shop-two.git\n", 0o644)
	_, err = ReadHostStart(w.folder)
	var mismatch LinkMismatch
	if !errors.As(err, &mismatch) || !strings.Contains(err.Error(), "which one production runs as is not guessed") {
		t.Errorf("two remotes: %v", err)
	}
}

// A link the heroku command does not confirm connects nothing, and nothing
// is read from the app. Planted, the check is seen to be what refuses.
func TestStartFromHerokuRefusesALinkHerokuDoesNotConfirm(t *testing.T) {
	for _, plant := range []string{"", "host-link-unchecked"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w := newHerokuWorld(t)
			write(t, filepath.Join(w.state, "describe-as"), "someone-else", 0o644)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			_, err := ReadHostStart(w.folder)
			var mismatch LinkMismatch
			if plant == "" && (!errors.As(err, &mismatch) || strings.Contains(w.read("calls"), "config -a")) {
				t.Errorf("not refused, or read: %v\n%s", err, w.read("calls"))
			}
			if plant != "" && err != nil {
				t.Errorf("with host-link-unchecked planted it still refused: %v", err)
			}
		})
	}
	// An app Heroku does not know connects nothing either.
	w := newHerokuWorld(t)
	os.Remove(filepath.Join(w.state, "apps", "shop.json"))
	if _, err := ReadHostStart(w.folder); err == nil || !strings.Contains(err.Error(), "nothing was connected") {
		t.Errorf("unknown app: %v", err)
	}
}

// A credential, and a config var an add-on sets, never come into the hub.
// Planted, the check that leaves them out is seen to be what does.
func TestStartFromHerokuLeavesCredentialsAndAddonVarsOnHeroku(t *testing.T) {
	for _, plant := range []string{"", "host-credential-kept"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w := newHerokuWorld(t)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			h, err := ReadHostStart(w.folder)
			if err != nil {
				t.Fatal(err)
			}
			line := envLine(h.Production) + " " + envLine(h.Staging)
			kept := strings.Contains(line, herokuStripe) || strings.Contains(line, "DATABASE_URL") || strings.Contains(line, "REDIS_URL")
			if plant == "" && kept {
				t.Errorf("a credential or an add-on's config var came in: %s", line)
			}
			if plant != "" && !kept {
				t.Errorf("with host-credential-kept planted they were still left out")
			}
		})
	}
}

// Adopt started from Heroku says where each copy's settings came from,
// writes no file in the folder, and shows no credential.
func TestAdoptFromHerokuWritesNoFile(t *testing.T) {
	w := newHerokuWorld(t)
	h, err := ReadHostStart(w.folder)
	if err != nil {
		t.Fatal(err)
	}
	defer StartFromHost(h)()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "cub"), "#!/bin/sh\nexit 1\n", 0o755)
	t.Setenv("CUB_CONFIG", filepath.Join(dir, "config"))
	t.Setenv("CUB_CONTEXT", "owner")
	t.Setenv(startersSetting, "")
	before, _ := os.ReadDir(w.folder)
	var adoptErr error
	out := capture(t, func() {
		adoptErr = Adopt(filepath.Join(dir, "cub"), []string{w.folder, "--name", "shop", "--existing-baseline", "--own-values", "--note-outside", "--dry-run"})
	})
	if adoptErr != nil {
		t.Fatal(adoptErr)
	}
	if !strings.Contains(out, "from Heroku app shop's production settings, with Heroku app shop-staging's settings for staging") {
		t.Errorf("does not say where the settings came from:\n%s", out)
	}
	for _, never := range []string{herokuStripe, "STRIPE_KEY", "p4ss", "DATABASE_URL"} {
		if strings.Contains(out, never) {
			t.Errorf("printed %s:\n%s", never, out)
		}
	}
	if after, _ := os.ReadDir(w.folder); len(after) != len(before) {
		t.Errorf("wrote into the folder: %v", after)
	}
}

// newHerokuDelivery is the delivery world with shop's folder linked to the
// Heroku app shop, which holds a credential of its own and an add-on's
// database URL.
func newHerokuDelivery(t *testing.T) (*deliveryWorld, string) {
	w := newDeliveryWorld(t, "")
	state := filepath.Join(t.TempDir(), "heroku")
	newHerokuState(t, w.folder, state)
	hw := &herokuWorld{t: t, folder: w.folder, state: state}
	hw.app(fakeHerokuApp{Name: "shop", Pipeline: "shop-pipe", Stage: "production", Config: map[string]string{
		"SESSION_SECRET": "kept-by-heroku", "DATABASE_URL": "postgres://u:p4ss@db/shop", "HEROKU_APP_NAME": "shop",
	}, Addons: [][]string{{"DATABASE_URL"}}, Release: 1})
	hw.app(fakeHerokuApp{Name: "shop-staging", Pipeline: "shop-pipe", Stage: "staging", Config: map[string]string{}})
	return w, state
}

func herokuCalls(state string) string {
	b, _ := os.ReadFile(filepath.Join(state, "calls"))
	return string(b)
}

// Approving a change, at a terminal, asks once whether production goes to
// the Heroku app, saying that setting config vars restarts it, then sets
// the approved config vars there in the same command. Credentials and the
// add-on's database URL stay as Heroku holds them, and no value is printed
// or logged.
func TestApproveDeliversToTheHerokuApp(t *testing.T) {
	w, state := newHerokuDelivery(t)
	w.inFolder()
	w.approving(5, shopFive)
	w.answer("y\n")
	var err error
	out := capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("what the person sees:\n%s", out)
	for _, want := range []string{
		"Send shop's approved production settings to Heroku app shop, now and each time you approve a change from now on? It sends APP_BANNER, EDGE_CACHE_SECONDS, and no credential. Heroku restarts the app each time its config vars change. [y/N]",
		"Live on Heroku app shop: APP_BANNER, EDGE_CACHE_SECONDS changed, and Heroku restarted the app (release v2). The app now holds the 2 settings you approved.",
		"Left in Heroku as they are: 2 secrets.",
		"Not sent, as defaults shop does not set itself: PORT.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	got := herokuApp(t, state, "shop").Config
	if envLine(got) != "APP_BANNER=tangerine DATABASE_URL=postgres://u:p4ss@db/shop EDGE_CACHE_SECONDS=30 HEROKU_APP_NAME=shop SESSION_SECRET=kept-by-heroku" {
		t.Errorf("Heroku holds %s", envLine(got))
	}
	if len(herokuApp(t, state, "shop-staging").Config) != 0 {
		t.Errorf("the staging app was changed")
	}
	for _, never := range []string{"s3cr3t-value-4", "secret://ssm", "tangerine", "p4ss", "kept-by-heroku"} {
		if strings.Contains(out, never) || strings.Contains(herokuCalls(state), never) {
			t.Errorf("%q was printed or logged:\n%s\n%s", never, out, herokuCalls(state))
		}
	}
	// The yes is kept, for the app it was given to: a remote changed since
	// does not redirect delivery.
	gitRemote(t, w.folder, "heroku", "https://git.heroku.com/someone-else.git")
	w.approving(6, strings.Replace(shopFive, "=30", "=45", 1))
	aTerminal = func() bool { return false }
	out = capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil || !strings.Contains(out, "Live on Heroku app shop: EDGE_CACHE_SECONDS changed, and Heroku restarted the app (release v3).") || herokuApp(t, state, "shop").Config["EDGE_CACHE_SECONDS"] != "45" {
		t.Errorf("the second approval did not deliver to the same app without asking: %v\n%s", err, out)
	}
	// A rollback is approved like any change, and delivered the same way.
	w.approving(7, shopFour)
	out = capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if err != nil || herokuApp(t, state, "shop").Config["EDGE_CACHE_SECONDS"] != "60" {
		t.Errorf("the rollback was not delivered: %v\n%s", err, out)
	}
}

// Delivered already and still held: nothing is set, so Heroku does not
// restart the app. With the check planted out, the config vars are set.
func TestHerokuNothingToChangeSetsNothing(t *testing.T) {
	for _, plant := range []string{"", "redeploy-always"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, state := newHerokuDelivery(t)
			w.inFolder()
			w.answer("y\n")
			if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
				t.Fatal(err)
			}
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			before := herokuCalls(state)
			var err error
			out := capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
			set := strings.Contains(strings.TrimPrefix(herokuCalls(state), before), "config:set")
			if plant == "" && (err != nil || set || !strings.Contains(out, "Already live on Heroku app shop: the app holds the 2 settings you approved (revision 4). Nothing was written, and the app was not restarted.")) {
				t.Errorf("a delivery with nothing to change set config vars: %v\n%s", err, out)
			}
			if plant != "" && !set {
				t.Errorf("with redeploy-always planted nothing was set:\n%s", out)
			}
		})
	}
}

// The first yes, and naming the app, are the person's: an agent's session
// can give neither, and nothing is set. With the check planted out, the
// agent's yes goes through, so the check is what refuses.
func TestHerokuFirstYesIsRefusedInAnAgentsSession(t *testing.T) {
	for _, plant := range []string{"", "agent-yes"} {
		t.Run("planted="+plant, func(t *testing.T) {
			w, state := newHerokuDelivery(t)
			w.inFolder()
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			err := Deliver(w.cub, []string{"shop", "--yes"}, "Claude Code")
			set := strings.Contains(herokuCalls(state), "config:set")
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "this runs in Claude Code, so nothing was sent") || set) {
				t.Errorf("an agent gave the first yes: %v\n%s", err, herokuCalls(state))
			}
			if plant != "" && (err != nil || !set) {
				t.Errorf("with agent-yes planted the agent's yes was still refused: %v", err)
			}
		})
	}
	w, _ := newHerokuDelivery(t)
	w.inFolder()
	err := Deliver(w.cub, []string{"shop", "--heroku", "shop-staging"}, "Claude Code")
	if err == nil || !strings.Contains(err.Error(), "naming the Heroku app shop's production runs as is your step") {
		t.Errorf("an agent named the app: %v", err)
	}
	if r := readDeliveryRecord("http://127.0.0.1:9", "shop"); r.Heroku != nil {
		t.Errorf("an agent's name was kept: %+v", r.Heroku)
	}
}

// A change still waiting is not sent, and a head no approval covers is
// refused before anything is set.
func TestHerokuSendsNothingThatWaits(t *testing.T) {
	w, state := newHerokuDelivery(t)
	w.inFolder()
	waitingNow = func(cubclient.Client) ([]waitingOrder, []map[string]any, error) {
		return []waitingOrder{{base: "shop-base", name: "upload-5", scope: []string{"shop-live"}}}, nil, nil
	}
	w.answer("y\n")
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
	if err != nil || !strings.Contains(out, "shop-base/upload-5, and is not sent") || herokuApp(t, state, "shop").Config["EDGE_CACHE_SECONDS"] != "60" {
		t.Errorf("the waiting change: %v\n%s", err, out)
	}
	w.release(5, shopFive, false)
	before := herokuCalls(state)
	err = Deliver(w.cub, []string{"shop"}, "")
	if err == nil || !strings.Contains(err.Error(), "delivery refused") || strings.Contains(strings.TrimPrefix(herokuCalls(state), before), "config:set") {
		t.Errorf("an unapproved head was delivered: %v", err)
	}
}

// --compare writes nothing: it says Heroku matches, or names what differs,
// without a value.
func TestHerokuCompareNamesWhatDiffers(t *testing.T) {
	w, state := newHerokuDelivery(t)
	w.inFolder()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	before := herokuCalls(state)
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--compare"}, "") })
	if err != nil || !strings.Contains(out, "Heroku app shop holds the 2 settings you approved (revision 4).") {
		t.Errorf("clean compare: %v\n%s", err, out)
	}
	a := herokuApp(t, state, "shop")
	a.Config["EDGE_CACHE_SECONDS"] = "5"
	(&herokuWorld{t: t, state: state}).app(a)
	err = Deliver(w.cub, []string{"shop", "--compare"}, "")
	if err == nil || !strings.Contains(err.Error(), "Heroku app shop does not hold what was approved for production (revision 4): EDGE_CACHE_SECONDS differs. Nothing was written.") || strings.Contains(err.Error(), "=5") {
		t.Errorf("drift: %v", err)
	}
	if strings.Contains(strings.TrimPrefix(herokuCalls(state), before), "config:set") {
		t.Errorf("compare wrote to Heroku")
	}
}

// A credential, and a config var an add-on sets, are never sent: they are
// counted as left on Heroku. Planted out, each is sent, so each check is
// what keeps it back.
func TestHerokuCredentialsAndAddonVarsAreNotSent(t *testing.T) {
	for _, c := range []struct{ plant, key, value string }{
		{"", "SESSION_SECRET", "s3cr3t-value-4"}, {"credential-sent", "SESSION_SECRET", "s3cr3t-value-4"},
		{"", "DATABASE_URL", "sqlite-file"}, {"addon-sent", "DATABASE_URL", "sqlite-file"},
	} {
		t.Run(c.key+"/planted="+c.plant, func(t *testing.T) {
			w, state := newHerokuDelivery(t)
			w.inFolder()
			w.set("ownlive", `[{"PathMutationMap":{"APP_BANNER":{"Protected":true},"`+c.key+`":{"Protected":true}}}]`)
			w.release(4, "APP_BANNER=tangerine\n"+c.key+"="+c.value+"\n", true)
			if plant := c.plant; plant != "" {
				defer delivery.Plant(plant)()
			}
			w.answer("y\n")
			out := capture(t, func() { Deliver(w.cub, []string{"shop"}, "") })
			sent := herokuApp(t, state, "shop").Config[c.key] == c.value
			if c.plant == "" && (sent || !strings.Contains(out, "Left in Heroku as they are: 1 secret.")) {
				t.Errorf("%s was sent:\n%s", c.key, out)
			}
			if c.plant != "" && !sent {
				t.Errorf("with %s planted %s was still kept back:\n%s", c.plant, c.key, out)
			}
		})
	}
}

// A delivery that fails after the approval leaves the approval standing,
// says what Heroku may hold and how to finish; deliver then finishes.
func TestHerokuFailedDeliveryLeavesTheApprovalStanding(t *testing.T) {
	w, state := newHerokuDelivery(t)
	w.inFolder()
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop"}, ""); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(state, "fail-config:set"), "", 0o644)
	w.approving(5, shopFive)
	var err error
	out := capture(t, func() { err = ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	for _, want := range []string{
		"Approved, and production in ConfigHub has it. It is not live on Heroku app shop yet: heroku config:set failed",
		"Heroku may hold some of the approved settings; check them with heroku config -a shop.",
		"To finish: cub mini deliver shop",
	} {
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("missing %q: %v\n%s", want, err, out)
		}
	}
	os.Remove(filepath.Join(state, "fail-config:set"))
	out = capture(t, func() { err = Deliver(w.cub, []string{"shop"}, "") })
	if err != nil || herokuApp(t, state, "shop").Config["EDGE_CACHE_SECONDS"] != "30" {
		t.Errorf("deliver did not finish: %v\n%s", err, out)
	}
}

// A folder with no Git remote to Heroku: the person names the app once with
// --heroku, and from then on approving sends production there. Named as the
// pipeline's staging app, production still goes to its production app.
func TestHerokuAppNamedOnceIsKept(t *testing.T) {
	w, state := newHerokuDelivery(t)
	w.inFolder()
	os.RemoveAll(filepath.Join(w.folder, ".git"))
	if err := Deliver(w.cub, []string{"shop"}, ""); err == nil || !strings.Contains(err.Error(), "cub mini deliver shop --heroku APP") {
		t.Errorf("no link: %v", err)
	}
	w.answer("y\n")
	if err := Deliver(w.cub, []string{"shop", "--heroku", "shop-staging"}, ""); err != nil {
		t.Fatal(err)
	}
	if herokuApp(t, state, "shop").Config["EDGE_CACHE_SECONDS"] != "60" || len(herokuApp(t, state, "shop-staging").Config) != 0 {
		t.Errorf("not delivered to the production app")
	}
	w.approving(5, shopFive)
	aTerminal = func() bool { return false }
	out := capture(t, func() { ApproveCarrying(w.cub, []string{"shop", "--yes"}, "") })
	if !strings.Contains(out, "Live on Heroku app shop: EDGE_CACHE_SECONDS changed") {
		t.Errorf("the named app was not kept:\n%s", out)
	}
	// Kept by the staging step: approving asks the first yes, and sends.
	w2, state2 := newHerokuDelivery(t)
	w2.inFolder()
	os.RemoveAll(filepath.Join(w2.folder, ".git"))
	if err := RememberHerokuApp(w2.cub, "shop", w2.folder, "shop", "shop-staging", true); err != nil {
		t.Fatal(err)
	}
	w2.approving(5, shopFive)
	w2.answer("y\n")
	out = capture(t, func() { ApproveCarrying(w2.cub, []string{"shop", "--yes"}, "") })
	if !strings.Contains(out, "Send shop's approved production settings to Heroku app shop") || herokuApp(t, state2, "shop").Config["EDGE_CACHE_SECONDS"] != "30" {
		t.Errorf("the app the staging step kept:\n%s", out)
	}
}

// Before any approval, compare reads the app's config vars against
// production as it started, and nothing is sent.
func TestHerokuCompareBeforeAnyApproval(t *testing.T) {
	w, state := newHerokuDelivery(t)
	w.inFolder()
	w.set("revs", `[{"Revision":{"RevisionNum":2}}]`)
	w.set("livedata", "APP_BANNER=tangerine\nconfigHub.configName=app\n")
	a := herokuApp(t, state, "shop")
	a.Config["APP_BANNER"] = "tangerine"
	(&herokuWorld{t: t, state: state}).app(a)
	var err error
	out := capture(t, func() { err = Deliver(w.cub, []string{"shop", "--compare"}, "") })
	if err != nil || !strings.Contains(out, "Heroku app shop holds production's 1 setting (revision 4).") {
		t.Errorf("compare before approval: %v\n%s", err, out)
	}
	if strings.Contains(herokuCalls(state), "config:set") {
		t.Errorf("compare wrote to Heroku")
	}
}
