package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// The plugin's two hub jobs, each typed by a person in an app's folder:
// /cub:staging gives the app a staging and a production copy, and
// /cub:start-from APP starts it from an app already in the hub. The
// plugin's program only checks what it can without a hub, fetches the
// confighub mini package when it is not here, and hands the rest to that
// package's program: adopting a folder, starting a hub and setting up the
// agent's key are not linked into the plugin's program, which has a size limit.

// appJobRequest is what the plugin's program hands the package's.
type appJobRequest struct {
	Job string `json:"job"`
	// Dir is the app's folder, and Record the folder whose record the
	// plugin keeps, the project it is in.
	Dir     string            `json:"dir"`
	Record  string            `json:"record,omitempty"`
	From    string            `json:"from,omitempty"`
	Preview *requestedPreview `json:"preview,omitempty"`
	// Heroku is the Heroku app the person named, for a folder with no Git
	// remote to it.
	Heroku string `json:"heroku,omitempty"`
	// Unikraft is the Unikraft Cloud service the person named, as SERVICE
	// or METRO/SERVICE: nothing in a folder names one.
	Unikraft string `json:"unikraft,omitempty"`
}

type requestedPreview struct {
	App      string   `json:"app"`
	Settings []string `json:"settings,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

// appJobAnswer is what the package's program answers: what to show the
// person, or why it stopped.
type appJobAnswer struct {
	Said  string `json:"said,omitempty"`
	Error string `json:"error,omitempty"`
	// Context is the hub's cub context, for a request to start one.
	Context         string `json:"context,omitempty"`
	PreviewAttached bool   `json:"previewAttached,omitempty"`
}

func appJobHelp(job string) string {
	if job == "start-from" {
		return `cub local start-from [APP [FOLDER]]
  Start a new app in FOLDER (default: current folder) from APP, an app already
  in your ConfigHub hub, inheriting APP's shared settings while keeping the
  values this folder's own files set.

  With no APP, lists the apps in your hub you can start from.

Flags:
  -h, --help           Show this help
`
	}
	return `cub local staging [FOLDER] [--heroku APP | --unikraft SERVICE]
  Give an app in FOLDER (default: current folder) a staging and a production
  copy of its settings in a ConfigHub hub, starting a Local Hub via
  confighub/cub-server if no hub is reachable.

  Staging takes agent changes at once; production requires your approval
  (cub variant approve --change-order). Credentials stay out of the hub.

Flags:
  --heroku APP         Read starting production settings from a Heroku app
  --unikraft SERVICE   Read starting production settings from a Unikraft Cloud service
  -h, --help           Show this help
`
}

// appJob is cub local staging and cub local start-from [APP] (and legacy
// cub mini staging / start-from), which the plugin runs as /cub:staging
// and /cub:start-from.
func appJob(job string, args []string, out io.Writer) error {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			fmt.Fprint(out, appJobHelp(job))
			return nil
		}
	}
	if len(args) == 1 && args[0] == "help" {
		fmt.Fprint(out, appJobHelp(job))
		return nil
	}
	from, folder := "", ""
	heroku, args, err := herokuNamed(job, args)
	if err != nil {
		return err
	}
	unikraft, args, err := unikraftNamed(job, args)
	if err != nil {
		return err
	}
	if heroku != "" && unikraft != "" {
		return fmt.Errorf("nothing was changed: name one host, --heroku APP or --unikraft SERVICE")
	}
	switch {
	case job == "staging" && len(args) <= 1:
		if len(args) == 1 {
			folder = args[0]
		}
	case job == "start-from" && len(args) <= 2:
		if len(args) >= 1 {
			from = args[0]
		}
		if len(args) == 2 {
			folder = args[1]
		}
	case job == "staging":
		return fmt.Errorf("/cub:staging takes at most the app's folder, and --heroku APP for an app on Heroku or --unikraft SERVICE for one on Unikraft Cloud: type it in the app's folder, or name the folder after it")
	default:
		return fmt.Errorf("name one app, and the new app's folder if it is not this one: /cub:start-from APP [FOLDER]")
	}
	if strings.HasPrefix(folder, "-") {
		return fmt.Errorf("unknown flag %q; run \"cub local %s --help\"", folder, job)
	}
	if strings.HasPrefix(from, "-") {
		return fmt.Errorf("unknown flag %q; run \"cub local %s --help\"", from, job)
	}
	if from != "" && !appNameRule.MatchString(from) {
		return fmt.Errorf("%q cannot name an app: use lowercase letters, digits and dashes, starting with a letter", from)
	}
	cfg, err := personConfig()
	if err != nil {
		return err
	}
	if who := agentKeyIn(cfg); who != "" {
		return fmt.Errorf("nothing was changed: cub is signed in here as an agent's key (%s), as an agent's sessions in a connected folder are. Giving an app a staging and a production copy is a person's step: type it in a Claude Code session of your own, signed in as yourself", who)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	// The record belongs to the project the session works in; the app is
	// its folder, or one in it that the person names, as the plugin's lines
	// name an app in another folder of the project.
	record := journal.Project(cwd)
	project := record
	if folder != "" {
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(record, folder)
		}
		if st, err := os.Stat(folder); err != nil || !st.IsDir() {
			return fmt.Errorf("nothing was changed: %s is not a folder", homePath(folder))
		}
		project = folder
	}
	if resolved, err := filepath.EvalSymlinks(project); err == nil {
		project = resolved
	}
	listing := job == "start-from" && from == ""
	connected := journal.AdoptedName(project) != ""
	// An app already on Vercel or Fly may keep its settings there alone:
	// the package's program reads them from the host.
	linked := job == "staging" && (linkedToHost(project) || heroku != "" || unikraft != "")
	if !listing && !connected && !holdsSettingsFile(project) && !linked {
		fmt.Fprintln(out, noSettingsSaid(job, project))
		if line := herokuHint(job, project); line != "" {
			fmt.Fprintln(out, line)
		}
		if line := kraftHint(job, project); line != "" {
			fmt.Fprintln(out, line)
		}
		return nil
	}
	req := appJobRequest{Job: job, Dir: project, Record: record, From: from, Heroku: heroku, Unikraft: unikraft}
	if program := installedProgram(cfg); program != "" {
		answer, err := handAppJob(program, cfg, req)
		if err != nil {
			return err
		}
		if answer.Error != "" {
			return errors.New(answer.Error)
		}
		fmt.Fprint(out, answer.Said)
		return nil
	}
	if listing {
		cubBin := findCubBinary(cfg)
		if cubBin == "" {
			fmt.Fprintln(out, noAppsYet)
			return nil
		}
		if _, _, err := hubForRecord(cubBin, cfg, os.Getenv("CUB_CONTEXT")); err != nil {
			fmt.Fprintln(out, noAppsYet)
			return nil
		}
	}
	prevCfg, hadCfg := os.LookupEnv("CUB_CONFIG")
	_ = os.Setenv("CUB_CONFIG", cfg)
	defer func() {
		if hadCfg {
			_ = os.Setenv("CUB_CONFIG", prevCfg)
		} else {
			_ = os.Unsetenv("CUB_CONFIG")
		}
	}()
	said, err := runAppJob("", req)
	if err != nil {
		return err
	}
	fmt.Fprint(out, said)
	return nil
}

// personConfig is the person's cub configuration, as an absolute path.
func personConfig() (string, error) {
	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		cfg = filepath.Join(home, ".confighub")
	}
	return filepath.Abs(cfg)
}

// localHub starts a Local Hub on this machine via the official confighub/cub-server
// plugin ("cub server local up") when no legacy confighub-mini package is installed.
// It returns the cub binary path and the active local context.
func localHub(cfg, job string, out io.Writer) (string, string, error) {
	if os.Getenv("CUB_NO_LOCAL_HUB") == "1" {
		return "", "", fmt.Errorf("Local Hub is disabled in this environment (CUB_NO_LOCAL_HUB=1); use Cloud Hub instead (cub auth login && cub agent push --cloud)")
	}
	if installedProgram(cfg) == "" {
		if who := agentKeyIn(cfg); who != "" {
			return "", "", fmt.Errorf("nothing was started: cub is signed in here as an agent's key (%s). Starting a hub is a person's step: type it in a Claude Code session of your own, signed in as yourself", who)
		}
		cubBin, err := ensureCubServerPlugin(cfg)
		if err != nil {
			return "", "", err
		}
		if cubBin == "" {
			return "", "", fmt.Errorf("Local Hub uses the official confighub/cub-server plugin: %s, then run \"cub plugin install server && cub server local up\"", cubInstallGuidance)
		}
		up := exec.Command(cubBin, "server", "local", "up")
		up.Env = append(withoutEnv(os.Environ(), "CUB_CONFIG"), "CUB_CONFIG="+cfg)
		up.Stdout, up.Stderr = out, out
		if err := up.Run(); err != nil {
			return "", "", fmt.Errorf("cub server local up: %w", err)
		}
		ctxName := currentContextIn(cubBin, cfg)
		if ctxName == "" {
			return "", "", fmt.Errorf("cub server local up finished without setting a current context")
		}
		journal.NoteInstalled("/cub:" + job)
		return cubBin, ctxName, nil
	}
	cub, answer, err := startLocalJob(cfg, job, out, appJobRequest{Job: "hub"})
	return cub, answer.Context, err
}

func startLocalJob(cfg, job string, out io.Writer, req appJobRequest) (string, appJobAnswer, error) {
	if who := agentKeyIn(cfg); who != "" {
		return "", appJobAnswer{}, fmt.Errorf("nothing was started: cub is signed in here as an agent's key (%s). Starting a hub is a person's step: type it in a Claude Code session of your own, signed in as yourself", who)
	}
	if program := installedProgram(cfg); program != "" {
		answer, err := handAppJob(program, cfg, req)
		if err != nil {
			return "", appJobAnswer{}, err
		}
		if answer.Error != "" {
			return "", appJobAnswer{}, errors.New(answer.Error)
		}
		if answer.Context == "" {
			return "", appJobAnswer{}, fmt.Errorf("the confighub mini package started no hub")
		}
		if resolved, err := filepath.EvalSymlinks(program); err == nil {
			program = resolved
		}
		return filepath.Join(filepath.Dir(program), "cub"), answer, nil
	}
	cubBin, ctxName, err := localHub(cfg, job, out)
	if err != nil {
		return "", appJobAnswer{}, err
	}
	ans := appJobAnswer{Context: ctxName}
	if req.Preview != nil {
		prevCfg, hadCfg := os.LookupEnv("CUB_CONFIG")
		prevCtx, hadCtx := os.LookupEnv("CUB_CONTEXT")
		_ = os.Setenv("CUB_CONFIG", cfg)
		_ = os.Setenv("CUB_CONTEXT", ctxName)
		err := attachLocalPreview("", cubBin, req.Dir, req.Preview, true)
		if hadCfg {
			_ = os.Setenv("CUB_CONFIG", prevCfg)
		} else {
			_ = os.Unsetenv("CUB_CONFIG")
		}
		if hadCtx {
			_ = os.Setenv("CUB_CONTEXT", prevCtx)
		} else {
			_ = os.Unsetenv("CUB_CONTEXT")
		}
		if err != nil {
			return "", appJobAnswer{}, err
		}
		ans.PreviewAttached = true
	}
	return cubBin, ans, nil
}

// agentKeyIn says what makes cub here an agent's, or "" when it is the
// person's: a session prepared for an agent, an agent's own configuration,
// or a sign-in as a service account.
func agentKeyIn(cfg string) string {
	if os.Getenv("CUB_MINI_ARRIVAL_OWNER_CONFIG") != "" {
		return "a session prepared for an agent"
	}
	if strings.Contains(filepath.Base(filepath.Clean(cfg)), "-agent-") {
		return cfg
	}
	if who := signedInAs(); strings.Contains(who, "@serviceaccount.") {
		return who
	}
	return ""
}

// handAppJob runs the job in the confighub mini package's program. A test
// replaces it.
var handAppJob = func(program, cfg string, req appJobRequest) (appJobAnswer, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return appJobAnswer{}, err
	}
	run := exec.Command(program, "mini", "app-job")
	run.Env = append(withoutEnv(os.Environ(), "CUB_CONFIG", "CUB_CONTEXT"), "CUB_CONFIG="+cfg)
	var stdout, stderr bytes.Buffer
	run.Stdin, run.Stdout, run.Stderr = bytes.NewReader(raw), &stdout, &stderr
	runErr := run.Run()
	var answer appJobAnswer
	if json.Unmarshal(stdout.Bytes(), &answer) != nil {
		if strings.Contains(stderr.String(), `unknown command "app-job"`) {
			pkg := filepath.Dir(filepath.Dir(program))
			if resolved, e := filepath.EvalSymlinks(program); e == nil {
				pkg = filepath.Dir(filepath.Dir(resolved))
			}
			return answer, fmt.Errorf("nothing was changed: the confighub mini on this machine, %s, is older than this plugin and cannot do this. In a terminal of your own, %s mini get updates it; then type the command again", filepath.Base(pkg), journal.PersonCub(cfg))
		}
		if runErr == nil {
			runErr = fmt.Errorf("it gave no answer")
		}
		return answer, fmt.Errorf("the confighub mini package did not finish: %v %s", runErr, strings.TrimSpace(stderr.String()))
	}
	return answer, nil
}

func withoutEnv(env []string, names ...string) []string {
	var out []string
	for _, v := range env {
		keep := true
		for _, n := range names {
			if strings.HasPrefix(v, n+"=") {
				keep = false
			}
		}
		if keep {
			out = append(out, v)
		}
	}
	return out
}

func noSettingsSaid(job, project string) string {
	if job == "staging" {
		return fmt.Sprintf("Nothing was changed: /cub:staging looked in %s for a settings file, %s, or a link to Vercel (.vercel/project.json, from vercel link), Fly (fly.toml) or Heroku (a Git remote from heroku git:remote), and found none. For an app on Heroku or Unikraft Cloud, name it once: /cub:staging --heroku APP, or --unikraft SERVICE.", homePath(project), strings.Join(settingsFiles(), ", "))
	}
	return fmt.Sprintf("Nothing was changed: /cub:%s looked in %s for a settings file, %s, and found none.", job, homePath(project), strings.Join(settingsFiles(), ", "))
}

// linkedToHost says the folder is linked to Vercel, as vercel link leaves
// it, to Fly, by its fly.toml, or to Heroku, by a Git remote to an app.
func linkedToHost(project string) bool {
	for _, file := range []string{filepath.Join(".vercel", "project.json"), "fly.toml"} {
		if info, e := os.Lstat(filepath.Join(project, file)); e == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return len(delivery.HerokuRemotes(project)) > 0
}

// herokuNamed takes --heroku APP out of /cub:staging's arguments: the
// Heroku app the person names, for a folder with no Git remote to it.
func herokuNamed(job string, args []string) (string, []string, error) {
	var rest []string
	app := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		v, inline := strings.CutPrefix(a, "--heroku=")
		if a != "--heroku" && !inline {
			rest = append(rest, a)
			continue
		}
		if !inline {
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("name the Heroku app: /cub:staging --heroku APP")
			}
			i++
			v = args[i]
		}
		if job != "staging" || app != "" || !delivery.HerokuAppName.MatchString(v) {
			return "", nil, fmt.Errorf("nothing was changed: --heroku names one Heroku app, as /cub:staging --heroku APP, in lowercase letters, digits and dashes")
		}
		app = v
	}
	return app, rest, nil
}

// unikraftNamed takes --unikraft SERVICE out of /cub:staging's
// arguments: the Unikraft Cloud service the person names, as SERVICE or
// METRO/SERVICE.
func unikraftNamed(job string, args []string) (string, []string, error) {
	var rest []string
	service := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		v, inline := strings.CutPrefix(a, "--unikraft=")
		if a != "--unikraft" && !inline {
			rest = append(rest, a)
			continue
		}
		if !inline {
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("name the Unikraft Cloud service: /cub:staging --unikraft SERVICE")
			}
			i++
			v = args[i]
		}
		name, metro, _ := strings.Cut(v, "/")
		if strings.Contains(v, "/") {
			name, metro = metro, name
		}
		if job != "staging" || service != "" || !delivery.UnikraftServiceName.MatchString(name) || (strings.Contains(v, "/") && !delivery.UnikraftMetro.MatchString(metro)) {
			return "", nil, fmt.Errorf("nothing was changed: --unikraft names one Unikraft Cloud service, as /cub:staging --unikraft SERVICE, or METRO/SERVICE, in lowercase letters, digits and dashes")
		}
		service = v
	}
	return service, rest, nil
}

// kraftHint is the line for a folder with a Kraftfile, which the Unikraft
// tools build an app from: nothing in it names the service it runs as.
func kraftHint(job, project string) string {
	if job != "staging" {
		return ""
	}
	for _, file := range []string{"Kraftfile", "kraft.yaml", "kraft.yml"} {
		if info, e := os.Lstat(filepath.Join(project, file)); e == nil && info.Mode().IsRegular() {
			return fmt.Sprintf("%s has a %s, as an app on Unikraft Cloud has. If it runs there, name its service once and production's settings are read from it: /cub:staging --unikraft SERVICE", homePath(project), file)
		}
	}
	return ""
}

// herokuHint is the line for a folder Heroku runs with no Git remote to its
// app: a Procfile or an app.json, which Heroku reads, and no settings file.
func herokuHint(job, project string) string {
	if job != "staging" {
		return ""
	}
	for _, file := range []string{"Procfile", "app.json"} {
		if info, e := os.Lstat(filepath.Join(project, file)); e == nil && info.Mode().IsRegular() {
			return fmt.Sprintf("%s has a %s, as an app on Heroku has, and no Git remote to a Heroku app. If it runs on Heroku, name the app once and its config vars are read from there: /cub:staging --heroku APP", homePath(project), file)
		}
	}
	return ""
}

func fetchedSaid(version, person string) string {
	return fmt.Sprintf("Downloaded confighub mini %s, ConfigHub for this machine, and checked it against its published checksum. To remove it and all it keeps: %s mini uninstall --delete-data", version, person)
}

const noAppsYet = "There is no app in a hub on this machine yet. The first step is /cub:staging in the first app's folder."
