package promote

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Running the app with a copy's settings: the app's own command, found in
// package.json or a Procfile or given after --, run with the settings of
// staging, production or a try as environment variables. Vite, Next.js,
// python-dotenv, dotenv and Node's --env-file each let a variable already in
// the environment win over the same key in a .env file, so the copy's values
// are what the app reads, and its files are left as they are.

// appCommand is the command that runs the app, and how it is named.
type appCommand struct {
	argv  []string // run as it is
	shell string   // or a line run by sh -c, as a Procfile line is
	said  string   // the command and where it came from, as the person reads it
}

func (c appCommand) line() string {
	if c.shell != "" {
		return c.shell
	}
	return strings.Join(c.argv, " ")
}

// sum stands for the command in a registration, which keeps no command.
func (c appCommand) sum() string {
	if c.shell == "" && len(c.argv) == 0 {
		return ""
	}
	h := sha256.Sum256([]byte(c.shell + "\x00" + strings.Join(c.argv, "\x00")))
	return fmt.Sprintf("%x", h[:8])
}

var (
	nextScript = regexp.MustCompile(`^next\s+(dev|start)(\s|$)`)
	hostFlag   = regexp.MustCompile(`(^|\s)(-H|--hostname)(\s|=|$)`)
	anyAddress = regexp.MustCompile(`\b0\.0\.0\.0\b`)
)

// errNoCommand says how to give the command when none is found.
const errNoCommand = "found no command that runs this app: package.json has no dev or start script, and there is no Procfile with a web: line. Give the app's own command after --, for example: cub mini preview --staging -- python3 app.py"

// findAppCommand is the command the app is run with: the one given after
// --; else package.json's dev script, then its start script, run with the
// package manager its lock file names; else the Procfile's web: line.
func findAppCommand(app string, given []string) (appCommand, error) {
	if len(given) > 0 {
		return appCommand{argv: given, said: strings.Join(given, " ")}, nil
	}
	if b, err := readSmallFile(filepath.Join(app, "package.json")); err == nil {
		var pkg struct{ Scripts map[string]string }
		if json.Unmarshal(b, &pkg) == nil {
			for _, script := range []string{"dev", "start"} {
				body := strings.TrimSpace(pkg.Scripts[script])
				if body == "" {
					continue
				}
				manager := packageManager(app)
				argv := []string{manager, "run", script}
				// next dev listens on every network interface unless told
				// otherwise; the preview listens on this machine only.
				if nextScript.MatchString(body) && !hostFlag.MatchString(body) {
					if manager == "npm" {
						argv = append(argv, "--")
					}
					argv = append(argv, "--hostname", "127.0.0.1")
				}
				return appCommand{argv: argv, said: fmt.Sprintf("%s, the %s script in package.json", strings.Join(argv, " "), script)}, nil
			}
		}
	}
	if b, err := readSmallFile(filepath.Join(app, "Procfile")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(l), "web:"); ok && strings.TrimSpace(rest) != "" {
				line := strings.TrimSpace(rest)
				said := "the web line of the Procfile"
				// A Procfile is written for a host, where the app listens on
				// every interface; here it listens on this machine only.
				if anyAddress.MatchString(line) {
					line = anyAddress.ReplaceAllString(line, "127.0.0.1")
					said += ", listening on 127.0.0.1"
				}
				return appCommand{shell: line, said: line + ", " + said}, nil
			}
		}
	}
	return appCommand{}, errors.New(errNoCommand)
}

func readSmallFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, fmt.Errorf("%s is not a small regular file", path)
	}
	return os.ReadFile(path)
}

// packageManager is the one the app's lock file names; npm without one.
func packageManager(app string) string {
	for _, l := range []struct{ file, manager string }{{"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lockb", "bun"}, {"bun.lock", "bun"}} {
		if _, err := os.Lstat(filepath.Join(app, l.file)); err == nil {
			return l.manager
		}
	}
	return "npm"
}

// copySettings reads the settings a copy holds now, as cub mini pull would
// write them: for production, only what was approved. A value kept as a
// secret reference is left out, so that the app reads its own value as it
// does today. It returns the settings, the revision, and how many were
// left out.
func copySettings(cub, app, variant, dir string) (map[string]string, int, int, error) {
	if err := quietly(func() error { return Pull(cub, []string{app, "--variant", variant, "--dir", dir}) }); err != nil {
		return nil, 0, 0, err
	}
	return envFromPull(dir)
}

// envFromPull reads the settings files a pull wrote into dir.
func envFromPull(dir string) (map[string]string, int, int, error) {
	held := readPullState(dir)
	files := make([]string, 0, len(held.Files))
	for f := range held.Files {
		files = append(files, f)
	}
	sort.Strings(files)
	settings, revision, left := map[string]string{}, 0, 0
	for _, f := range files {
		if filepath.Ext(f) != ".env" {
			continue
		}
		values, n := envFromFile(filepath.Join(dir, f))
		for k, v := range values {
			settings[k] = v
		}
		left += n
		revision = max(revision, held.Files[f].Revision)
	}
	if revision == 0 {
		return nil, 0, 0, fmt.Errorf("this copy holds no settings as environment variables")
	}
	return settings, revision, left, nil
}

// envFromFile reads one settings file as environment variables. A value
// kept as a secret reference is left out and counted.
func envFromFile(path string) (map[string]string, int) {
	settings, left := map[string]string{}, 0
	b, err := os.ReadFile(path)
	if err != nil {
		return settings, 0
	}
	for k, v := range envValues(string(b)) {
		if !previewEnvKey.MatchString(k) {
			continue
		}
		if strings.HasPrefix(v, "secret://") {
			left++
			continue
		}
		settings[k] = v
	}
	return settings, left
}

// quietly runs work with its standard output discarded: a pull's lines are
// not what the person asked to see.
func quietly(work func() error) error {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer null.Close()
	was := os.Stdout
	os.Stdout = null
	defer func() { os.Stdout = was }()
	return work()
}

// appEnvironment is the environment the app runs with: the caller's, less
// ConfigHub's own sign-in, with the copy's settings over it, and an address
// on this machine.
func appEnvironment(caller []string, settings map[string]string, port int) []string {
	set := map[string]string{}
	for k, v := range settings {
		if !delivery.Planted("copy-settings-unpassed") {
			set[k] = v
		}
	}
	set["HOST"], set["HOSTNAME"], set["PORT"] = "127.0.0.1", "127.0.0.1", strconv.Itoa(port)
	var out []string
	for _, kv := range caller {
		k, _, _ := strings.Cut(kv, "=")
		if _, over := set[k]; over || strings.HasPrefix(k, "CUB_") || strings.HasPrefix(k, "CONFIGHUB_PREVIEW_") {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+set[k])
	}
	return out
}

// freePort is a port nothing on this machine listens on now.
func freePort() (int, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// superviseProgram is the program, with its first arguments, that watches
// the app: this one, as cub mini preview-run. A test replaces it.
var superviseProgram = func() (string, []string, error) {
	self, err := os.Executable()
	return self, []string{"mini", "preview-run"}, err
}

// appStartWait is how long a dev server may take to answer: Next.js builds
// the first page when it is asked for.
var appStartWait = 90 * time.Second

// startApp starts the app's command under a watcher of its own, in a process
// group of its own that outlives this call. The watcher holds the preview's
// marker, so the same checks that verify a Node preview verify it, and it
// stops the whole group when asked through the marker from another session.
// The app's output goes to output.log in dir, which only this user can read.
func startApp(app, dir string, command appCommand, env []string, port, rev int) (previewRun, error) {
	var r previewRun
	if _, err := exec.LookPath("lsof"); err != nil {
		return r, fmt.Errorf("lsof is required to verify which process owns the preview URL")
	}
	program, first, err := superviseProgram()
	if err != nil {
		return r, err
	}
	marker, err := os.CreateTemp(dir, "instance-")
	if err != nil {
		return r, err
	}
	defer marker.Close()
	logPath := filepath.Join(dir, "output.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		_ = os.Remove(marker.Name())
		return r, err
	}
	defer log.Close()
	args := append([]string{}, first...)
	if command.shell != "" {
		args = append(args, "--shell", command.shell)
	} else {
		args = append(append(args, "--"), command.argv...)
	}
	cmd := exec.Command(program, args...)
	cmd.Dir, cmd.Env = app, env
	cmd.Stdout, cmd.Stderr = log, log
	cmd.ExtraFiles = []*os.File{marker}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		_ = os.Remove(marker.Name())
		return r, err
	}
	r = previewRun{PID: cmd.Process.Pid, Marker: filepath.Base(marker.Name()), Revision: rev, Group: true, Port: port}
	ok := false
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	defer func() {
		if !ok {
			_ = syscall.Kill(-r.PID, syscall.SIGTERM)
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
				_ = syscall.Kill(-r.PID, syscall.SIGKILL)
			}
			_ = os.Remove(marker.Name())
		}
	}()
	end := time.Now().Add(appStartWait)
	for time.Now().Before(end) {
		select {
		case <-exited:
			return previewRun{}, fmt.Errorf("%s stopped before it answered on a local port. Its output is in %s", command.line(), logPath)
		default:
		}
		found, host, e := r.listen()
		err = e
		if errors.Is(err, errPreviewBind) {
			return previewRun{}, fmt.Errorf("%s listens on every network interface, and a preview listens on 127.0.0.1 only. Have your server bind to process.env.HOST || \"127.0.0.1\" (HOST=127.0.0.1 is passed in the environment), or give the command after -- with an option that makes it listen on 127.0.0.1", command.line())
		}
		if err == nil {
			r.Port, r.Host = found, host
			if _, err = r.check(dir); err == nil {
				ok = true
				return r, nil
			}
			r.Port = port
		}
		time.Sleep(200 * time.Millisecond)
	}
	return previewRun{}, fmt.Errorf("%s did not answer on a local port within %s (%v). Its output is in %s", command.line(), words.Count(int(appStartWait.Seconds()), "second"), err, logPath)
}

// SuperviseApp is cub mini preview-run: it runs the app's command, given
// after -- or as a line after --shell, and stays as the preview's process
// until the app ends or a stop comes, by a signal or through the marker
// at descriptor 3, and then stops the app's whole process group.
func SuperviseApp(args []string) error {
	var cmd *exec.Cmd
	switch {
	case len(args) == 2 && args[0] == "--shell":
		cmd = exec.Command("/bin/sh", "-c", args[1])
	case len(args) > 1 && args[0] == "--":
		cmd = exec.Command(args[1], args[2:]...)
	default:
		return fmt.Errorf("cub mini preview starts this itself")
	}
	marker := os.NewFile(3, "marker")
	if marker == nil {
		return fmt.Errorf("cub mini preview starts this itself")
	}
	// Only the watcher holds the marker, so that it alone is the preview's
	// registered process.
	syscall.CloseOnExec(3)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, os.Stdout, os.Stderr
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	group := os.Getpid()
	stop := func() {
		_ = syscall.Kill(-group, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		_ = syscall.Kill(-group, syscall.SIGKILL)
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	flag := make([]byte, 1)
	for {
		select {
		case <-done:
			// What the app's command started in the background goes with it.
			stop()
			return nil
		case <-signals:
			stop()
			return nil
		case <-tick.C:
			if n, _ := marker.ReadAt(flag, 0); n == 1 && flag[0] == 'S' {
				stop()
				return nil
			}
		}
	}
}
