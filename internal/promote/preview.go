package promote

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/previewapp"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// One private registration per app folder, cub context and try or copy.
// Only the directly launched application, or the watcher of an app run by
// its own command, inherits the marker at descriptor 3. No command, caller
// environment, setting value or supplied URL is saved; a command is kept
// as a digest only, to tell a changed one.
type previewRun struct {
	Name           string `json:"name,omitempty"`
	LiveRevisionID string `json:"liveRevisionID,omitempty"`
	PID            int    `json:"pid"`
	Port           int    `json:"port"`
	Marker         string `json:"marker"`
	Revision       int    `json:"revision"`
	// Copy is staging or production for the app run with that copy's settings.
	Copy string `json:"copy,omitempty"`
	// Group: PID watches the app's command, and the app is its process group.
	Group      bool   `json:"group,omitempty"`
	Host       string `json:"host,omitempty"`
	CommandSum string `json:"commandSum,omitempty"`
}

var errPreviewBind = errors.New("the app must bind its HTTP listener to 127.0.0.1")

var previewEnvKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (r previewRun) owned(dir string) (bool, error) {
	if r.PID == 0 {
		return false, nil
	}
	if r.PID < 2 || !strings.HasPrefix(r.Marker, "instance-") || filepath.Base(r.Marker) != r.Marker {
		return false, fmt.Errorf("invalid saved preview registration")
	}
	signalCheck := syscall.Kill(r.PID, 0)
	if errors.Is(signalCheck, syscall.ESRCH) {
		return false, nil
	} else if signalCheck != nil && !errors.Is(signalCheck, syscall.EPERM) {
		return false, signalCheck
	}
	path := filepath.Join(dir, r.Marker)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false, fmt.Errorf("cannot verify the saved preview marker")
	}
	// The file operand matches the inode even on macOS's /var -> /private/var.
	// lsof returns 1 with no diagnostics when no selected descriptor matches.
	// An inspection failure leaves the registration intact.
	cmd := exec.Command("lsof", "-nP", "-a", "-p", strconv.Itoa(r.PID), "-d", "3", "-Fp", path)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return strings.Contains("\n"+string(out), "\np"+strconv.Itoa(r.PID)+"\n"), nil
	}
	var status *exec.ExitError
	if errors.As(err, &status) && status.ExitCode() == 1 && len(out) == 0 {
		if errors.Is(signalCheck, syscall.EPERM) {
			return false, fmt.Errorf("the saved process exists but its preview marker could not be verified")
		}
		return false, nil
	}
	return false, fmt.Errorf("cannot verify the local preview process with lsof: %w", err)
}

func (r previewRun) listenPort() (int, error) {
	if r.Group {
		port, _, err := r.listen()
		return port, err
	}
	out, err := exec.Command("lsof", "-nP", "-a", "-p", strconv.Itoa(r.PID), "-iTCP", "-sTCP:LISTEN", "-Fn").Output()
	if err != nil {
		return 0, fmt.Errorf("the app has no visible TCP listener")
	}
	port := 0
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "n") {
			continue
		}
		host, number, err := net.SplitHostPort(line[1:])
		if err != nil || host != "127.0.0.1" {
			return 0, errPreviewBind
		}
		candidate, err := strconv.Atoi(number)
		if err != nil || candidate < 1 || candidate > 65535 || (port != 0 && port != candidate) {
			return 0, fmt.Errorf("the app must have one local HTTP listener")
		}
		port = candidate
	}
	if port == 0 {
		return 0, fmt.Errorf("the app is not listening yet")
	}
	return port, nil
}

// listen finds the port the app's process group listens on: the one it was
// given, where it listens there, else its only one. A dev server may listen
// on ::1 for localhost; any address beyond this machine is refused.
func (r previewRun) listen() (int, string, error) {
	out, err := exec.Command("lsof", "-nP", "-a", "-g", strconv.Itoa(r.PID), "-iTCP", "-sTCP:LISTEN", "-Fn").Output()
	if err != nil {
		return 0, "", fmt.Errorf("the app is not listening yet")
	}
	ports := map[int]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "n") {
			continue
		}
		host, number, err := net.SplitHostPort(line[1:])
		if err != nil || (host != "127.0.0.1" && host != "::1") {
			return 0, "", errPreviewBind
		}
		if port, err := strconv.Atoi(number); err == nil && port > 0 && port < 65536 {
			ports[port] = host
		}
	}
	if host, ok := ports[r.Port]; ok {
		return r.Port, host, nil
	}
	if len(ports) == 1 {
		for port, host := range ports {
			return port, host, nil
		}
	}
	if len(ports) == 0 {
		return 0, "", fmt.Errorf("the app is not listening yet")
	}
	return 0, "", fmt.Errorf("the app listens on several local ports and not on PORT; give its command after -- with the port to use")
}

func (r previewRun) url() string {
	host := r.Host
	if host == "" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(r.Port)) + "/"
}

func (r previewRun) check(dir string) (string, error) {
	if owned, err := r.owned(dir); err != nil {
		return "", err
	} else if !owned {
		return "", fmt.Errorf("the saved preview process is no longer running")
	}
	port, err := r.listenPort()
	if err != nil {
		return "", err
	}
	if r.Port != port {
		return "", fmt.Errorf("the saved preview port is no longer this app's listener")
	}
	url := r.url()
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get(url)
	if err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			return "", fmt.Errorf("the preview process owns %s, but this session lacks permission to read it. Request local network access to fetch that address and check the page: %w", url, err)
		}
		return "", fmt.Errorf("the preview did not answer its local HTTP address: %w", err)
	}
	res.Body.Close()
	// A dev server that answers at all is up, though its / may be a 404
	// for an app that serves only an API.
	if r.Group && res.StatusCode >= 200 && res.StatusCode < 500 {
		res.StatusCode = 200
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("preview returned HTTP %d", res.StatusCode)
	}
	if owned, err := r.owned(dir); err != nil {
		return "", err
	} else if !owned {
		return "", fmt.Errorf("the preview exited during the check")
	}
	return url, nil
}

func (r previewRun) stop(dir string) error {
	owned, err := r.owned(dir)
	if err != nil || !owned {
		return err
	}
	p, err := os.FindProcess(r.PID)
	if err != nil {
		return err
	}
	defer p.Release()
	if err = p.Signal(syscall.SIGTERM); errors.Is(err, syscall.EPERM) {
		// A fresh scoped session may read the marker and own its directory,
		// while macOS permits only the launching session to signal the child.
		// Ask the preview itself to stop through the same verified marker.
		marker, openErr := os.OpenFile(filepath.Join(dir, r.Marker), os.O_WRONLY|syscall.O_NOFOLLOW, 0)
		if openErr != nil {
			return openErr
		}
		_, writeErr := marker.WriteAt([]byte("S"), 0)
		closeErr := marker.Close()
		if err := errors.Join(writeErr, closeErr); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	// The watcher of an app run by its own command gives the app's process
	// group five seconds to stop before it stops it outright.
	tries := 20
	if r.Group {
		tries = 160
	}
	for range tries {
		// A quitting child can close its marker before the OS releases its
		// process ID. Wait for the next observation before reporting failure.
		if owned, err := r.owned(dir); err == nil && !owned {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	if owned, err := r.owned(dir); err != nil || !owned {
		return err
	}
	if r.Group {
		return syscall.Kill(-r.PID, syscall.SIGKILL)
	}
	return p.Kill()
}

const previewControl = `const fs = require('node:fs');
const marker = process.env.CONFIGHUB_PREVIEW_CONTROL;
delete process.env.CONFIGHUB_PREVIEW_CONTROL;
const flag = Buffer.alloc(1);
function checkStop() {
  if (fs.readSync(3, flag, 0, 1, 0) === 1 && flag[0] === 83) {
    process.kill(process.pid, 'SIGTERM');
  }
}
fs.watch(marker, {persistent: false}, checkStop);
checkStop();
`

func startPreview(app, dir, entry, envFile string, rev int) (previewRun, error) {
	var r previewRun
	if _, err := exec.LookPath("lsof"); err != nil {
		return r, fmt.Errorf("lsof is required to verify which process owns the preview URL")
	}
	version, err := exec.Command("node", "--version").Output()
	var major, minor int
	if err != nil {
		return r, fmt.Errorf("Node.js 20.6 or newer is required for an env-file preview")
	}
	if _, err := fmt.Sscanf(strings.TrimSpace(string(version)), "v%d.%d", &major, &minor); err != nil || major < 20 || (major == 20 && minor < 6) {
		return r, fmt.Errorf("Node.js 20.6 or newer is required for an env-file preview")
	}
	marker, err := os.CreateTemp(dir, "instance-")
	if err != nil {
		return r, err
	}
	defer marker.Close()
	// The preview can honor an explicit stop from another scoped session
	// through its private marker. Watching the file adds no service or port.
	control, err := os.CreateTemp(dir, "control-*.cjs")
	if err != nil {
		_ = os.Remove(marker.Name())
		return r, err
	}
	defer os.Remove(control.Name())
	_, writeErr := control.WriteString(previewControl)
	if err := errors.Join(writeErr, control.Close()); err != nil {
		_ = os.Remove(marker.Name())
		return r, err
	}
	cmd := exec.Command("node", "--require", control.Name(), "--env-file="+envFile, entry)
	cmd.Dir = app
	// Secrets and the ConfigHub login from the calling shell are not app settings.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "HOST=127.0.0.1", "HOSTNAME=127.0.0.1", "PORT=0", "CONFIGHUB_PREVIEW_CONTROL=" + marker.Name()}
	cmd.ExtraFiles = []*os.File{marker}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		os.Remove(marker.Name())
		return r, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			_ = os.Remove(marker.Name())
		} else {
			_ = cmd.Process.Release()
		}
	}()
	r = previewRun{PID: cmd.Process.Pid, Marker: filepath.Base(marker.Name()), Revision: rev}
	end := time.Now().Add(8 * time.Second)
	for time.Now().Before(end) {
		r.Port, err = r.listenPort()
		if errors.Is(err, errPreviewBind) {
			break
		}
		if err == nil {
			if _, err = r.check(dir); err == nil {
				ok = true
				return r, nil
			}
		}
		if cmd.Process.Signal(syscall.Signal(0)) != nil {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	return previewRun{}, fmt.Errorf("could not verify the preview after starting %s: %v", filepath.Base(entry), err)
}

func previewDirectory(config, context, app, appName, name string) string {
	id := sha256.Sum256([]byte(context + "\x00" + app + "\x00" + appName + "\x00" + name))
	return filepath.Join(config, "local-previews", fmt.Sprintf("%x", id))
}

func readPreviewRun(state string) (previewRun, error) {
	var r previewRun
	data, err := os.ReadFile(state)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("cannot read this local preview's registration: %w", err)
	}
	return r, nil
}

func (r previewRun) printStatus(out io.Writer, dir, name, copy string) error {
	if copy != "" {
		if r == (previewRun{}) {
			return fmt.Errorf("the app is not running with %s's settings here. To run it with them: cub mini preview --%s", copy, copy)
		}
		url, err := r.check(dir)
		if err != nil {
			return fmt.Errorf("the app run with %s's settings is not running as it was registered: %w. To run it again: cub mini preview --%s", copy, err, copy)
		}
		_, err = fmt.Fprintln(out, r.location(url, name))
		return err
	}
	if r == (previewRun{}) {
		return fmt.Errorf("no verified running preview for this try: no preview process is registered. To show its saved settings, run cub mini preview --try %s in the app's scoped session", name)
	}
	url, err := r.check(dir)
	if err != nil {
		return fmt.Errorf("no verified running preview for this try: %w", err)
	}
	_, err = fmt.Fprintln(out, r.location(url, name))
	return err
}

func (r previewRun) location(url, name string) string {
	switch r.Copy {
	case "staging":
		return fmt.Sprintf("Staging is running at %s, with staging's settings (revision %d).", url, r.Revision)
	case "production":
		// A local run of the app, never production: say so, since "production
		// is running" reads as if production itself had changed.
		return fmt.Sprintf("Your app is running at %s on this machine, with production's approved settings (revision %d). Production itself is unchanged.", url, r.Revision)
	}
	if r.LiveRevisionID != "" {
		return fmt.Sprintf("Preview %s is running at %s (saved production settings, app revision %d).", name, url, r.Revision)
	}
	return fmt.Sprintf("Preview is running at %s (try-%s, app revision %d).", url, name, r.Revision)
}

// The directory hash binds each registration to this checkout, app and
// context. Older registrations did not record a name; verify the default
// in its known directory. A named old registration still supports --try.
func runningPreviews(out io.Writer, config, context, app, component string) error {
	defaultDir := previewDirectory(config, context, app, component, "preview")
	entries, err := os.ReadDir(filepath.Dir(defaultDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var matched bool
	var failures []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(filepath.Dir(defaultDir), entry.Name())
		run, err := readPreviewRun(filepath.Join(dir, "run.json"))
		if err != nil {
			if dir == defaultDir {
				failures = append(failures, err)
			}
			continue
		}
		name := run.Name
		if name == "" && dir == defaultDir {
			name = "preview"
		}
		key := name
		if run.Copy == "staging" || run.Copy == "production" {
			name, key = run.Copy, copyKey(run.Copy)
		} else if !ValidTryName(name) {
			continue
		}
		if run.PID == 0 || dir != previewDirectory(config, context, app, component, key) {
			continue
		}
		if err := run.printStatus(out, dir, name, run.Copy); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
		} else {
			matched = true
		}
	}
	if matched {
		return nil
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	return (previewRun{}).printStatus(out, defaultDir, "preview", "")
}

// copyKey names a copy's registration so that no try's name can take it.
func copyKey(copy string) string { return "@" + copy }

// RegisteredPreviewStatus reads the current folder's running previews from a fresh
// plugin session. It needs neither cub nor hub credentials. An unregistered
// folder falls through to the usual package command.
func RegisteredPreviewStatus(out io.Writer) (bool, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return true, err
	}
	return RegisteredPreviewStatusInDir(cwd, out)
}

// RegisteredPreviewStatusInDir reports registered preview status for dir without
// changing the process working directory.
func RegisteredPreviewStatusInDir(dir string, out io.Writer) (bool, error) {
	app, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return true, err
	}
	config, context := journal.RegisteredAgentSession(app)
	if config == "" {
		return false, nil
	}
	note, ok := journal.ReadPrivateAdoptedNote(journal.OutsideNoteIn(config, app))
	if !ok {
		note, ok = journal.ReadAdoptedNote(app)
	}
	if !ok {
		return true, fmt.Errorf("check the preview from the root of the attached app")
	}
	return true, runningPreviews(out, config, context, app, note.Name)
}

// Preview runs the app from the current checkout with the settings of a
// copy: staging, production as approved, a named try, or a saved production
// revision. A Node app whose start script runs node directly is run that
// way; any other app is run with its own command, from package.json, a
// Procfile or after --. Status never starts a process or consults the hub.
func Preview(cub string, args []string) error {
	// The app's own command, when given, comes after --.
	var command []string
	for i, a := range args {
		if a == "--" {
			command, args = args[i+1:], args[:i]
			if len(command) == 0 {
				return fmt.Errorf("give the app's command after --, as you run it yourself, such as: cub mini preview --staging -- npm run dev")
			}
			break
		}
	}
	flags := words.NewFlags("preview")
	var name string
	flags.Func("try", "which isolated try to run", func(value string) error {
		if !ValidTryName(value) {
			return fmt.Errorf("use a try name starting with a lowercase letter, followed by lowercase letters, digits or dashes")
		}
		name = value
		return nil
	})
	staging := flags.Bool("staging", false, "run the app with staging's settings")
	production := flags.Bool("production", false, "run the app with the settings approved for production")
	fromLive := savedSelectorFlag(flags, "from-live")
	status := flags.Bool("status", false, "verify the URL of the already running preview")
	stop := flags.Bool("stop", false, "stop this folder's local preview")
	sandbox := flags.String("daytona", "", "with --staging, run the app in this Daytona sandbox instead of on this machine")
	sandboxFolder := flags.String("sandbox-dir", "", "with --daytona, the app's folder in the sandbox (default: the folder's name in the sandbox's home)")
	port := flags.Int("port", 0, "with --daytona, the port the app listens on in the sandbox (default: staging's PORT, else 3000)")
	reason := flags.String("change-desc", "", "reason for changing a preview setting")
	var settings []string
	flags.Func("set", "KEY=VALUE to change in this try only (repeatable)", func(pair string) error {
		key, _, ok := strings.Cut(pair, "=")
		if !ok || !previewEnvKey.MatchString(key) {
			return fmt.Errorf("use KEY=VALUE with an environment variable name")
		}
		settings = append(settings, pair)
		return nil
	})
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	if len(flags.Args()) != 0 || (*stop && *status) {
		return fmt.Errorf("use cub mini preview [--staging | --production | --try NAME] [--from-live WHEN | --set KEY=VALUE --change-desc WHY | --status | --stop] [-- COMMAND] inside the attached app")
	}
	copy := ""
	switch {
	case *staging && *production:
		return fmt.Errorf("run one copy at a time: --staging or --production")
	case *staging:
		copy = "staging"
	case *production:
		copy = "production"
	}
	if *sandbox == "" && (*sandboxFolder != "" || *port != 0) {
		return fmt.Errorf("--sandbox-dir and --port go with --daytona SANDBOX")
	}
	if *sandbox != "" && (copy != "staging" || *status) {
		return fmt.Errorf("a Daytona sandbox runs staging's settings only: cub mini preview --staging --daytona SANDBOX [--stop]. Production's settings go to production's host when you approve")
	}
	if copy != "" && (name != "" || *fromLive != "" || len(settings) > 0) {
		return fmt.Errorf("run one copy at a time: --staging, --production, --try NAME or --from-live WHEN. To change staging itself: cub mini set APP KEY=VALUE --variant staging --change-desc WHY")
	}
	if len(command) > 0 && (*status || *stop) {
		return fmt.Errorf("give the app's command only to start it; --status and --stop need none")
	}
	if *fromLive != "" && (len(settings) > 0 || *status || *stop) {
		return fmt.Errorf("open saved production settings on their own; use --status or --stop separately")
	}
	if len(settings) > 0 {
		if *status || *stop {
			return fmt.Errorf("use --set to change a preview, or read or stop it separately")
		}
		if strings.TrimSpace(*reason) == "" {
			return fmt.Errorf("give the setting a reason with --change-desc")
		}
	} else if *reason != "" {
		return fmt.Errorf("--change-desc needs a setting to change with --set")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	app, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	note, ok := journal.ReadAdoptedNote(app)
	if !ok {
		return fmt.Errorf("run cub mini preview from the root of the attached app, where its settings were adopted")
	}
	if *sandbox != "" {
		return PreviewInDaytona(os.Stdout, cub, note.Name, app, *sandbox, *sandboxFolder, *port, command, *stop)
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("the local preview needs the app's configured cub context")
	}
	// The registration lives where the folder's agent sessions look for it.
	regConfig, regContext := config, context
	// An owner launcher pins CUB_CONFIG even when passed an agent context.
	// Creating a second registration there makes the real app session lose it.
	if assigned, assignedContext := journal.RegisteredAgentSession(app); assigned != "" {
		expected, wantErr := os.Stat(assigned)
		actual, haveErr := os.Stat(config)
		if context != assignedContext || wantErr != nil || haveErr != nil || !os.SameFile(expected, actual) {
			if copy == "" || wantErr != nil {
				if os.Getenv("CLAUDECODE") != "" || os.Getenv("CLAUDE_CODE_ENTRYPOINT") != "" || os.Getenv("CLAUDE_PROJECT_DIR") != "" {
					return fmt.Errorf("start a fresh Claude Code chat in this folder to use its scoped preview permissions")
				}
				return fmt.Errorf("open this app with its run-codex launcher to use its preview, or reopen Claude Code in the app with its assigned settings. Keep the owner launcher for approvals")
			}
			// Staging and production are the person's to see as much as the
			// agent's. The person reads the hub with their own key, and the
			// run is registered with the folder's agent session, so that a
			// later chat there finds it, and either can stop it.
			regConfig, regContext = assigned, assignedContext
		}
	}
	if *status && name == "" && copy == "" {
		return runningPreviews(os.Stdout, regConfig, regContext, app, note.Name)
	}
	var saved savedProduction
	if *fromLive != "" {
		c, err := hubClient(cub)
		if err != nil {
			return err
		}
		saved, err = savedProductionAt(c, note.Name, *fromLive)
		if err != nil {
			return err
		}
		if name == "" {
			name = fmt.Sprintf("live-r%d", saved.Number)
		}
	}
	if name == "" && copy == "" {
		name = "preview"
	}
	key := name
	if copy != "" {
		name, key = copy, copyKey(copy)
	}
	dir := previewDirectory(regConfig, regContext, app, note.Name, key)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	state := filepath.Join(dir, "run.json")
	old, err := readPreviewRun(state)
	if err != nil {
		return err
	}
	if *stop {
		if old.PID == 0 {
			if copy != "" {
				fmt.Printf("The app is not running with %s's settings here, so there is nothing to stop.\n", copy)
				return nil
			}
			fmt.Printf("There is no registered preview named %s here. List running previews with cub mini preview --status, then stop one with cub mini preview --try NAME --stop.\n", name)
			return nil
		}
		if err := old.stop(dir); err != nil {
			return err
		}
		if old.Marker != "" && filepath.Base(old.Marker) == old.Marker {
			_ = os.Remove(filepath.Join(dir, old.Marker))
		}
		if err := os.Remove(state); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if copy == "production" {
			fmt.Println("Your app run on this machine with production's settings is stopped. Production itself is unchanged.")
			return nil
		}
		if copy != "" {
			fmt.Printf("The app run with %s's settings is stopped.\n", copy)
			return nil
		}
		fmt.Println("The local preview is stopped.")
		return nil
	}
	if *status {
		return old.printStatus(os.Stdout, dir, name, copy)
	}
	if old.PID != 0 && old.LiveRevisionID != saved.RevisionID {
		return fmt.Errorf("the name %s already belongs to a different preview; choose another --try name, or stop the existing one first", name)
	}
	// A Node app started by node directly keeps the preview it has always
	// had; any other app, and any copy, runs with its own command.
	entry, nodeErr := "", error(nil)
	if copy == "" && len(command) == 0 {
		entry, nodeErr = previewapp.Entry(app)
	}
	var run appCommand
	if copy != "" || len(command) > 0 || nodeErr != nil {
		if run, err = findAppCommand(app, command); err != nil {
			return err
		}
	}
	if len(settings) > 0 {
		// Only the folder's assigned try may receive these values. The base and
		// its downstream environments are never targets of a preview request.
		setArgs := append([]string{"--variant", "try-" + name, "--change-desc", *reason, "--", note.Name}, settings...)
		if err := setOnly(cub, setArgs); err != nil {
			return err
		}
	}
	tmp, err := os.MkdirTemp(dir, "settings-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	var revision, left int
	var values map[string]string
	if copy != "" {
		variant := map[string]string{"staging": "staging", "production": "live"}[copy]
		if delivery.Planted("production-reads-staging") {
			variant = "staging"
		}
		// The copy is read into a folder of the preview's own; the app's
		// files are never written.
		into := tmp
		if delivery.Planted("pulled-into-app") {
			into = app
		}
		values, revision, left, err = copySettings(cub, note.Name, variant, into)
		if err != nil {
			return fmt.Errorf("%s's settings could not be read, so the app was not started: %w", copy, err)
		}
	} else {
		if revision, err = previewSettings(cub, note.Name, name, tmp, saved); err != nil {
			return err
		}
		if run.said != "" {
			values, left = envFromFile(filepath.Join(tmp, "app.env"))
		}
	}
	if old.Revision == revision && old.Group == (run.said != "") && old.CommandSum == run.sum() {
		if url, err := old.check(dir); err == nil {
			fmt.Println(old.location(url, name))
			return nil
		}
	}
	var next previewRun
	if run.said == "" {
		next, err = startPreview(app, dir, entry, filepath.Join(tmp, "app.env"), revision)
	} else {
		next, err = runApp(os.Stdout, app, dir, run, runningSaid(run, copy, name, saved, values, left), values, revision)
	}
	if err != nil {
		return err
	}
	discard := func() { _ = next.stop(dir); _ = os.Remove(filepath.Join(dir, next.Marker)) }
	if err := old.stop(dir); err != nil {
		discard()
		return fmt.Errorf("kept the earlier registration because its process could not be stopped: %w", err)
	}
	next.Name, next.LiveRevisionID, next.Copy = name, saved.RevisionID, copy
	b, err := json.Marshal(next)
	if err == nil {
		err = writeWhole(state, b)
	}
	if err != nil {
		discard()
		return err
	}
	if old.Marker != "" && filepath.Base(old.Marker) == old.Marker {
		_ = os.Remove(filepath.Join(dir, old.Marker))
	}
	if copy != "" {
		fmt.Println(next.location(next.url(), name), "It keeps running after this session ends; to stop it: cub mini preview --"+copy+" --stop")
		return nil
	}
	fmt.Println(next.location(next.url(), name), "It will stay running when this session closes.")
	return nil
}

// runApp says what it runs, then runs it with values as environment
// variables on a free local port.
func runApp(out io.Writer, app, dir string, run appCommand, said string, values map[string]string, revision int) (previewRun, error) {
	if !delivery.Planted("command-named-after") {
		fmt.Fprintln(out, said)
	}
	port, err := freePort()
	if err != nil {
		return previewRun{}, err
	}
	next, err := startApp(app, dir, run, appEnvironment(os.Environ(), values, port), port, revision)
	if delivery.Planted("command-named-after") {
		fmt.Fprintln(out, said)
	}
	next.CommandSum = run.sum()
	return next, err
}

// runningSaid is the line said before the app starts: the command, where it
// was found, and whose settings it runs with, counted, never shown.
func runningSaid(run appCommand, copy, name string, saved savedProduction, values map[string]string, left int) string {
	count := words.Count(len(values), "setting")
	whose := fmt.Sprintf("the %s of try %s", count, name)
	switch {
	case copy == "staging":
		whose = "staging's " + count
	case copy == "production":
		whose = fmt.Sprintf("the %s approved for production", count)
	case saved.RevisionID != "":
		whose = fmt.Sprintf("the %s production held at revision %d", count, saved.Number)
	}
	said := fmt.Sprintf("Running %s, with %s as environment variables; your files are not changed.", run.said, whose)
	if left > 0 {
		said += fmt.Sprintf(" %s kept as a secret %s still read from the app's own files.", words.Count(left, "setting"), words.Agree(left, "is", "are"))
	}
	if delivery.Planted("values-said") {
		for _, k := range sortedKeys(values) {
			said += " " + k + "=" + values[k]
		}
	}
	return said
}

func previewSettings(cub, app, name, dir string, saved savedProduction) (int, error) {
	if saved.RevisionID != "" {
		c, err := hubClient(cub)
		if err != nil {
			return 0, err
		}
		data, err := c.Run("revision", "data", saved.UnitID, strconv.Itoa(saved.Number), "--space", app+"-live")
		if err != nil {
			return 0, hubError(err)
		}
		return saved.Number, os.WriteFile(filepath.Join(dir, "app.env"), withoutMarker(data, ".env"), 0600)
	}
	if err := Pull(cub, []string{app, "--variant", "try-" + name, "--dir", dir}); err != nil {
		return 0, err
	}
	held := readPullState(dir)
	receipt, ok := held.Files["app.env"]
	if !ok || len(held.Files) != 1 || receipt.Revision <= 0 {
		return 0, fmt.Errorf("automatic preview currently needs the try to hold one app.env file")
	}
	return receipt.Revision, nil
}
