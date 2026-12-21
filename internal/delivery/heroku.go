package delivery

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

var (
	// HerokuAppName is a name Heroku gives an app: lowercase letters, digits
	// and dashes, starting with a letter, 3 to 30 long.
	HerokuAppName = regexp.MustCompile(`^[a-z][a-z0-9-]{1,28}[a-z0-9]$`)
	// HerokuVarName is a config var's name a delivery sends.
	HerokuVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	herokuGitURL  = regexp.MustCompile(`^(?:https://git\.heroku\.com/|(?:ssh://)?git@heroku\.com[:/])([a-z][a-z0-9-]{1,28}[a-z0-9])\.git/?$`)
	herokuRelease = regexp.MustCompile(`done, (v[0-9]+)`)
)

// HerokuOwn says a config var is Heroku's own: the ones its dyno metadata
// and its add-ons name HEROKU_*, which no delivery sets.
func HerokuOwn(name string) bool { return strings.HasPrefix(strings.ToUpper(name), "HEROKU_") }

// HerokuRemote is one Git remote of a folder that points to a Heroku app.
type HerokuRemote struct{ Remote, App string }

// HerokuRemotes is the Git remotes of the repository the folder is in, or
// one above it up to the home folder, that point to a Heroku app, as heroku
// create and heroku git:remote write them. It reads the repository's own
// configuration file and runs nothing.
func HerokuRemotes(dir string) []HerokuRemote {
	config := gitConfigOf(dir)
	if config == "" {
		return nil
	}
	info, err := os.Lstat(config)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256<<10 {
		return nil
	}
	f, err := os.Open(config)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []HerokuRemote
	remote := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			remote = ""
			if name, ok := strings.CutPrefix(line, `[remote "`); ok {
				remote, _, _ = strings.Cut(name, `"`)
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || remote == "" || strings.TrimSpace(key) != "url" {
			continue
		}
		if m := herokuGitURL.FindStringSubmatch(strings.Trim(strings.TrimSpace(value), `"`)); m != nil {
			out = append(out, HerokuRemote{Remote: remote, App: m[1]})
		}
	}
	return out
}

// gitConfigOf is the configuration file of the Git repository dir is in, or
// "" when it is in none below the home folder.
func gitConfigOf(dir string) string {
	home, _ := os.UserHomeDir()
	for d := filepath.Clean(dir); d != home && d != filepath.Dir(d); d = filepath.Dir(d) {
		dot := filepath.Join(d, ".git")
		info, err := os.Lstat(dot)
		if err != nil {
			continue
		}
		if info.IsDir() {
			return filepath.Join(dot, "config")
		}
		// A worktree's .git names its own folder, whose commondir names the
		// repository's, which holds the remotes.
		b, err := os.ReadFile(dot)
		if err != nil || len(b) > 4096 {
			return ""
		}
		gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !ok {
			return ""
		}
		gitdir = strings.TrimSpace(gitdir)
		if !filepath.IsAbs(gitdir) {
			gitdir = filepath.Join(d, gitdir)
		}
		if common, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
			c := strings.TrimSpace(string(common))
			if !filepath.IsAbs(c) {
				c = filepath.Join(gitdir, c)
			}
			return filepath.Join(c, "config")
		}
		return filepath.Join(gitdir, "config")
	}
	return ""
}

// Heroku runs the heroku command, always naming the app with -a and from an
// empty folder of its own, so that no Git remote in a checkout an agent can
// change decides which app it reaches. It uses the person's existing
// sign-in. ReadOnly lets it run only the commands that read, for a step
// that must change nothing on Heroku.
type Heroku struct {
	Bin      string
	ReadOnly bool
}

// herokuReads are the heroku commands that read an app and write nothing.
func herokuReads(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "apps:info", "config", "addons", "pipelines:info":
		return true
	}
	return false
}

// run runs the heroku command and returns what it printed on standard
// output, and the line that names the release, which the command prints on
// standard error. Neither is ever printed: config:set prints the values it
// set.
func (h Heroku) run(args ...string) ([]byte, string, error) {
	if h.ReadOnly && !herokuReads(args) && !plantedIs("read-only-off") {
		return nil, "", fmt.Errorf("heroku %s was not run: this step only reads Heroku", args[0])
	}
	empty, err := os.MkdirTemp("", "heroku-settings-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(empty)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	bin := h.Bin
	if bin == "" {
		bin = "heroku"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = empty
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		// What the command printed can hold values. Name the command only.
		return nil, "", fmt.Errorf("heroku %s failed; check that the heroku command is signed in with heroku auth:whoami", args[0])
	}
	release := ""
	if m := herokuRelease.FindStringSubmatch(stderr.String() + stdout.String()); m != nil {
		release = m[1]
	}
	return stdout.Bytes(), release, nil
}

// decodeHeroku reads the JSON the heroku command printed, after any lines of
// other text before it, such as a notice of a newer version.
func decodeHeroku(data []byte, out any) error {
	err := json.Unmarshal(data, out)
	if err == nil {
		return nil
	}
	for i := 0; i < len(data); i++ {
		if (data[i] == '{' || data[i] == '[') && (i == 0 || data[i-1] == '\n') {
			if json.Unmarshal(data[i:], out) == nil {
				return nil
			}
		}
	}
	return err
}

// HerokuApp is an app as heroku apps:info describes it: its name and ID,
// and the pipeline it is in, with its stage there, when it is in one.
type HerokuApp struct {
	Name, ID                    string
	Pipeline, PipelineID, Stage string
}

type herokuCoupling struct {
	Stage    string `json:"stage"`
	Pipeline struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"pipeline"`
}

// coupling reads a pipeline coupling, given as an object or as a list of
// one: the command types it as a list and has been written to print the
// object the API returns.
func coupling(raw json.RawMessage) (herokuCoupling, bool) {
	var c herokuCoupling
	if json.Unmarshal(raw, &c) == nil && c.Stage != "" {
		return c, true
	}
	var list []herokuCoupling
	if json.Unmarshal(raw, &list) == nil && len(list) == 1 && list[0].Stage != "" {
		return list[0], true
	}
	return herokuCoupling{}, false
}

// Info asks Heroku for the app. heroku apps:info --json prints the app
// inside "app", beside its add-ons, dynos and pipeline coupling; the app's
// own fields at the top level are read too.
func (h Heroku) Info(app string) (HerokuApp, error) {
	if !HerokuAppName.MatchString(app) {
		return HerokuApp{}, fmt.Errorf("%q is not a name Heroku gives an app", app)
	}
	raw, _, err := h.run("apps:info", "-a", app, "--json")
	if err != nil {
		return HerokuApp{}, err
	}
	var top map[string]json.RawMessage
	if decodeHeroku(raw, &top) != nil {
		return HerokuApp{}, errors.New("heroku apps:info returned unexpected JSON")
	}
	holder := top
	if inner, ok := top["app"]; ok {
		if json.Unmarshal(inner, &holder) != nil {
			return HerokuApp{}, errors.New("heroku apps:info returned unexpected JSON")
		}
	}
	var a struct{ Name, ID string }
	b, _ := json.Marshal(holder)
	if json.Unmarshal(b, &a) != nil || a.Name == "" {
		return HerokuApp{}, errors.New("heroku apps:info returned no app name")
	}
	out := HerokuApp{Name: a.Name, ID: a.ID}
	for _, at := range []map[string]json.RawMessage{top, holder} {
		if c, ok := coupling(at["pipeline_coupling"]); ok {
			out.Stage, out.Pipeline, out.PipelineID = c.Stage, c.Pipeline.Name, c.Pipeline.ID
			break
		}
	}
	return out, nil
}

// Config reads the app's config vars. heroku config --json prints them as
// one object of names and values; one object holding them, under any key,
// is read too.
func (h Heroku) Config(app string) (map[string]string, error) {
	raw, _, err := h.run("config", "-a", app, "--json")
	if err != nil {
		return nil, err
	}
	var top map[string]json.RawMessage
	if decodeHeroku(raw, &top) != nil {
		return nil, errors.New("heroku config returned unexpected JSON")
	}
	vars := map[string]string{}
	flat := true
	for k, v := range top {
		var s string
		if json.Unmarshal(v, &s) != nil {
			flat = false
			break
		}
		vars[k] = s
	}
	if flat {
		return vars, nil
	}
	if len(top) == 1 {
		for _, v := range top {
			if json.Unmarshal(v, &vars) == nil {
				return vars, nil
			}
		}
	}
	return nil, errors.New("heroku config returned unexpected JSON")
}

// AddonVars is the names of the config vars the app's add-ons set, such as
// DATABASE_URL and REDIS_URL. heroku addons --json lists each add-on with
// the config vars it sets and its attachments, each of which sets its
// name followed by _URL; a list wrapped in "addons" is read too.
func (h Heroku) AddonVars(app string) (map[string]bool, error) {
	raw, _, err := h.run("addons", "-a", app, "--json")
	if err != nil {
		return nil, err
	}
	type attachment struct {
		Name       string   `json:"name"`
		ConfigVars []string `json:"config_vars"`
	}
	type addon struct {
		ConfigVars  []string     `json:"config_vars"`
		Attachments []attachment `json:"attachments"`
	}
	var list []addon
	if decodeHeroku(raw, &list) != nil {
		var wrapped struct{ Addons []addon }
		if decodeHeroku(raw, &wrapped) != nil || wrapped.Addons == nil {
			return nil, errors.New("heroku addons returned unexpected JSON")
		}
		list = wrapped.Addons
	}
	owned := map[string]bool{}
	for _, a := range list {
		for _, v := range a.ConfigVars {
			owned[v] = true
		}
		for _, at := range a.Attachments {
			for _, v := range at.ConfigVars {
				owned[v] = true
			}
			if at.Name != "" {
				owned[strings.ToUpper(at.Name)+"_URL"] = true
			}
		}
	}
	return owned, nil
}

// HerokuStageApp is one app of a pipeline and its stage there.
type HerokuStageApp struct{ Name, Stage string }

// PipelineApps lists a pipeline's apps with their stages. heroku
// pipelines:info --json prints {"pipeline":{...},"apps":[...]}, each app
// with its coupling under "pipelineCoupling"; "pipeline_coupling",
// "coupling", a stage at the app's top level, and a bare list are read too.
func (h Heroku) PipelineApps(pipeline string) ([]HerokuStageApp, error) {
	raw, _, err := h.run("pipelines:info", pipeline, "--json")
	if err != nil {
		return nil, err
	}
	var apps []map[string]json.RawMessage
	var wrapped struct{ Apps []map[string]json.RawMessage }
	if decodeHeroku(raw, &wrapped) == nil && wrapped.Apps != nil {
		apps = wrapped.Apps
	} else if decodeHeroku(raw, &apps) != nil {
		return nil, errors.New("heroku pipelines:info returned unexpected JSON")
	}
	var out []HerokuStageApp
	for _, a := range apps {
		var name, stage string
		json.Unmarshal(a["name"], &name)
		json.Unmarshal(a["stage"], &stage)
		for _, key := range []string{"pipelineCoupling", "pipeline_coupling", "coupling"} {
			if c, ok := coupling(a[key]); ok {
				stage = c.Stage
				break
			}
		}
		if name != "" {
			out = append(out, HerokuStageApp{Name: name, Stage: stage})
		}
	}
	return out, nil
}

// HerokuReceipt is what one delivery to Heroku did: the config vars it
// changed, and the release Heroku made, when it named one.
type HerokuReceipt struct {
	Changed []string
	Release string
}

// HerokuMaxValue is the longest value a delivery sends to Heroku.
const HerokuMaxValue = 4096

// herokuWords is how a delivery's messages name what it sends: production's
// approved settings, or staging's.
type herokuWords struct {
	// settings is "the approved settings"; revision is where a value is
	// taken from, "the approved revision"; changed is what may have changed
	// before writing.
	settings, revision, changed string
}

var approvedWords = herokuWords{
	settings: "the approved settings",
	revision: "the approved revision",
	changed:  "the approval or production settings changed before delivery; review them again",
}

var stagingWords = herokuWords{
	settings: "staging's settings",
	revision: "staging",
	changed:  "staging's settings changed while they were being sent; send them again",
}

// HerokuDeliver sets the nonsecret config vars named in keys, from the
// approved revision released returns, on the app, and only those whose
// value differs: setting a config var restarts the app on Heroku, so
// nothing is set when nothing changed. In compare mode it writes nothing,
// and a difference is a *Drift naming the settings. heroku config:set
// takes values only as arguments, so the values sent, which are never
// credentials, are in its arguments while it runs.
func HerokuDeliver(mode string, h Heroku, app string, keys []string, released func() ([]byte, error)) (HerokuReceipt, error) {
	return herokuDeliver(mode, h, app, keys, released, approvedWords, nil)
}

// HerokuDeliverStaging sets staging's nonsecret config vars on the staging
// app of production's pipeline, by the same rules as HerokuDeliver. Staging
// needs no approval, so what it sends is staging as current returns it.
// Before anything is read or written, Heroku must describe app as the
// staging app of the pipeline production is the production app of: an app
// Heroku couples as production, one in no pipeline, or production itself is
// refused with nothing changed, whatever the kept record names.
func HerokuDeliverStaging(mode string, h Heroku, app, production string, keys []string, current func() ([]byte, error)) (HerokuReceipt, error) {
	guard := func(info HerokuApp) error {
		if plantedIs("staging-stage-unchecked") {
			return nil
		}
		refused := fmt.Errorf("Heroku does not describe %s as the staging app of the pipeline %s is the production app of, so staging is not sent there", app, production)
		if !HerokuAppName.MatchString(production) || app == production || info.Stage != "staging" || pipelineOf(info) == "" {
			return refused
		}
		prod, err := h.Info(production)
		if err != nil {
			return err
		}
		if prod.Name != production || prod.Stage != "production" || pipelineOf(prod) != pipelineOf(info) {
			return refused
		}
		return nil
	}
	return herokuDeliver(mode, h, app, keys, current, stagingWords, guard)
}

// pipelineOf names the pipeline an app is in: its ID, or its name when
// Heroku gives no ID.
func pipelineOf(a HerokuApp) string {
	if a.PipelineID != "" {
		return a.PipelineID
	}
	return a.Pipeline
}

func herokuDeliver(mode string, h Heroku, app string, keys []string, released func() ([]byte, error), w herokuWords, guard func(HerokuApp) error) (HerokuReceipt, error) {
	if mode != "apply" && mode != "compare" {
		return HerokuReceipt{}, errors.New("choose apply or compare")
	}
	if !HerokuAppName.MatchString(app) || len(keys) == 0 {
		return HerokuReceipt{}, errors.New("give a Heroku app and the settings to send")
	}
	data, err := released()
	if err != nil {
		return HerokuReceipt{}, err
	}
	vals, ok := journal.Flat("app.env", data)
	if !ok {
		return HerokuReceipt{}, fmt.Errorf("%s are not an env file", w.settings)
	}
	want := map[string]string{}
	for _, key := range keys {
		value, has := vals[key]
		secret := journal.Credential(key, value) || strings.HasPrefix(value, "secret://")
		if _, twice := want[key]; twice || !HerokuVarName.MatchString(key) || HerokuOwn(key) || !has || len(value) > HerokuMaxValue || strings.ContainsAny(value, "\n\r\x00") || (secret && !plantedIs("credential-sent")) {
			return HerokuReceipt{}, fmt.Errorf("%s needs a nonsecret value on one line in %s, and a name Heroku takes and does not keep for itself", key, w.revision)
		}
		want[key] = value
	}
	unchanged := func(err error) error { return &HostError{Err: err, State: "Nothing was changed on Heroku."} }
	maybe := func(err error) error {
		return &HostError{Err: err, State: fmt.Sprintf("Heroku may hold some of %s; check them with heroku config -a %s.", w.settings, app)}
	}
	info, err := h.Info(app)
	if err != nil {
		return HerokuReceipt{}, unchanged(err)
	}
	if info.Name != app {
		return HerokuReceipt{}, unchanged(errors.New("Heroku describes another app than the one named"))
	}
	if guard != nil {
		if err := guard(info); err != nil {
			return HerokuReceipt{}, unchanged(err)
		}
	}
	owned, err := h.AddonVars(app)
	if err != nil {
		return HerokuReceipt{}, unchanged(err)
	}
	before, err := h.Config(app)
	if err != nil {
		return HerokuReceipt{}, unchanged(err)
	}
	var differ []string
	for _, key := range keys {
		if owned[key] && !plantedIs("addon-sent") {
			return HerokuReceipt{}, unchanged(fmt.Errorf("%s is set by one of the app's add-ons on Heroku, and is left as the add-on sets it", key))
		}
		if held, ok := before[key]; !ok || held != want[key] {
			differ = append(differ, key)
		}
	}
	sort.Strings(differ)
	if mode == "compare" {
		if len(differ) > 0 {
			return HerokuReceipt{}, &Drift{Host: "Heroku app " + app + "'s", Keys: differ}
		}
		return HerokuReceipt{}, nil
	}
	send := differ
	if len(send) == 0 {
		if !plantedIs("redeploy-always") {
			return HerokuReceipt{}, nil
		}
		send = append([]string(nil), keys...)
	}
	again, err := released()
	if (err != nil || !bytes.Equal(again, data)) && !plantedIs("no-recheck") {
		return HerokuReceipt{}, unchanged(errors.New(w.changed))
	}
	args := []string{"config:set", "-a", app}
	for _, k := range send {
		args = append(args, k+"="+want[k])
	}
	_, release, err := h.run(args...)
	if err != nil {
		return HerokuReceipt{}, maybe(err)
	}
	after, err := h.Config(app)
	if err != nil {
		return HerokuReceipt{}, maybe(err)
	}
	for _, k := range keys {
		if after[k] != want[k] {
			return HerokuReceipt{}, maybe(fmt.Errorf("Heroku's config vars did not match %s after writing", w.settings))
		}
	}
	for k, v := range before {
		if _, managed := want[k]; !managed {
			if held, ok := after[k]; !ok || held != v {
				return HerokuReceipt{}, maybe(errors.New("Heroku changed a config var outside the list; check the app before retrying"))
			}
		}
	}
	return HerokuReceipt{Changed: send, Release: release}, nil
}
