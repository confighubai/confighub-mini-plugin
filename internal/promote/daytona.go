package promote

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// Running the app in a Daytona sandbox with staging's settings: the same
// copy cub mini preview --staging runs on this machine, given to the app's
// own command in a sandbox the person already has, through the daytona
// command. The sandbox gets no ConfigHub key and no credential: what the
// agent changes, it changes in the hub on this machine, so deleting the
// sandbox loses nothing that waits for review.

// daytonaBin is the daytona command, as a variable so that a test can stand
// in for it.
var daytonaBin = func() string { return "daytona" }

// daytonaWait is the pause between asking the sandbox whether the app
// answers, as a variable so that a test need not wait.
var daytonaWait = func() { time.Sleep(time.Second) }

var (
	sandboxName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	sandboxDir  = regexp.MustCompile(`^[A-Za-z0-9._/~-][A-Za-z0-9._/-]{0,199}$`)
)

// daytona runs the daytona command and returns what it printed, which is
// never shown: a command's output in the sandbox can hold values.
func daytona(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, daytonaBin(), args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return out.Bytes(), fmt.Errorf("daytona %s failed", args[0])
	}
	return out.Bytes(), nil
}

// inSandbox runs a shell script in the sandbox. The script goes as one
// argument, encoded, so that daytona exec passes it the same way whether it
// hands the sandbox its arguments or one command line.
func inSandbox(sandbox, script string) ([]byte, error) {
	line := "sh -c 'echo " + base64.StdEncoding.EncodeToString([]byte(script)) + " | base64 -d | sh'"
	return daytona("exec", sandbox, "--", line)
}

// quote is s as one word for sh.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// confirmSandbox asks Daytona for the sandbox: it must describe it by the
// name or ID given, and running. Anything else runs nothing in it.
func confirmSandbox(sandbox string) error {
	raw, err := daytona("info", sandbox, "--format", "json")
	if err != nil {
		return fmt.Errorf("nothing was run: Daytona did not describe the sandbox %s; check its name with daytona list", sandbox)
	}
	var s struct{ ID, Name, State string }
	if json.Unmarshal(raw, &s) != nil {
		return fmt.Errorf("nothing was run: daytona info returned unexpected JSON for %s", sandbox)
	}
	if s.ID != sandbox && s.Name != sandbox && !delivery.Planted("sandbox-unchecked") {
		return fmt.Errorf("nothing was run: Daytona describes another sandbox than %s", sandbox)
	}
	if s.State != "started" && !delivery.Planted("sandbox-unchecked") {
		return fmt.Errorf("nothing was run: the sandbox %s is %s, not started; start it with daytona start %s", sandbox, s.State, sandbox)
	}
	return nil
}

// sandboxRun names the files the run keeps in the sandbox, by app.
func sandboxRun(app string) (pid, log string) {
	return "/tmp/confighub-" + app + "-staging.pid", "/tmp/confighub-" + app + "-staging.log"
}

// PreviewInDaytona is cub mini preview --staging --daytona SANDBOX: the app's
// own command, run in the sandbox's copy of the app with staging's settings
// as environment variables; with stop, the run is stopped. A credential,
// and a setting kept as a secret reference, stay out of the sandbox.
func PreviewInDaytona(out io.Writer, cub, app, folder, sandbox, dir string, port int, given []string, stop bool) error {
	if !sandboxName.MatchString(sandbox) {
		return fmt.Errorf("%q is not a Daytona sandbox's name or ID", sandbox)
	}
	if dir == "" {
		dir = filepath.Base(folder)
	}
	if !sandboxDir.MatchString(dir) || strings.Contains(dir, "..") {
		return fmt.Errorf("give the app's folder in the sandbox as a plain path, such as ~/shop")
	}
	if _, err := exec.LookPath(daytonaBin()); err != nil {
		return errors.New("nothing was run: the daytona command is not installed here, and the sandbox is reached with it. Install it, sign in with daytona login, and type this again")
	}
	if err := confirmSandbox(sandbox); err != nil {
		return err
	}
	pid, log := sandboxRun(app)
	if stop {
		if _, err := inSandbox(sandbox, fmt.Sprintf("[ -f %s ] || exit 0\nkill -s TERM -- -$(cat %s) 2>/dev/null || kill $(cat %s) 2>/dev/null\nrm -f %s\n", pid, pid, pid, pid)); err != nil {
			return fmt.Errorf("the app run in %s could not be stopped: %v", sandbox, err)
		}
		fmt.Fprintf(out, "The app run in Daytona sandbox %s with staging's settings is stopped. The sandbox itself is left as it is.\n", sandbox)
		return nil
	}
	command, err := findSandboxCommand(folder, given)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "daytona-settings-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	values, revision, left, err := copySettings(cub, app, "staging", tmp)
	if err != nil {
		return fmt.Errorf("staging's settings could not be read, so nothing was run in %s: %w", sandbox, err)
	}
	send := map[string]string{}
	for k, v := range values {
		if (journal.Credential(k, v) || secretSetting(k, v)) && !delivery.Planted("credential-sent") {
			left++
			continue
		}
		if !delivery.Planted("copy-settings-unpassed") {
			send[k] = v
		}
	}
	if p, err := strconv.Atoi(send["PORT"]); err == nil && port == 0 {
		port = p
	}
	if port == 0 {
		port = 3000
	}
	n := len(send)
	if _, ok := send["PORT"]; !ok {
		send["PORT"] = strconv.Itoa(port)
	}
	keys := make([]string, 0, len(send))
	for k := range send {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var env strings.Builder
	for _, k := range keys {
		env.WriteString(" " + k + "=" + quote(send[k]))
	}
	if _, err := inSandbox(sandbox, fmt.Sprintf("test -d %s", sandboxPath(dir))); err != nil {
		return fmt.Errorf("nothing was run: the sandbox %s has no folder %s. Put the app there as you do for your agent's work, for example with git clone, or name its folder with --sandbox-dir", sandbox, dir)
	}
	// The app runs in a process group of its own, whose leader's ID is
	// kept, so a stop ends every process the command starts (npm run dev,
	// for one, runs the app as a child), whatever the sandbox's shell does
	// with the last command. setsid gives the group where there is no
	// terminal for job control, as in a sandbox; set -m is the fallback.
	// kill -s TERM -- -ID is the form both dash and bash accept.
	run := fmt.Sprintf("env%s sh -c %s > %s 2>&1 &", env.String(), quote(command.line()), log)
	run = fmt.Sprintf("if command -v setsid >/dev/null 2>&1; then nohup setsid %s else set -m; nohup %s fi", run, run)
	script := fmt.Sprintf(`cd %s || exit 3
[ -f %s ] && { kill -s TERM -- -$(cat %s) 2>/dev/null || kill $(cat %s) 2>/dev/null; }
%s
echo $! > %s
`, sandboxPath(dir), pid, pid, pid, run, pid)
	if _, err := inSandbox(sandbox, script); err != nil {
		return fmt.Errorf("the app could not be started in %s: %v", sandbox, err)
	}
	// It answers once anything listens on the port; it has stopped if its
	// process is gone.
	check := fmt.Sprintf(`kill -0 $(cat %s) 2>/dev/null || exit 2
(exec 3<>/dev/tcp/127.0.0.1/%d) 2>/dev/null && exit 0
command -v curl >/dev/null && curl -s -o /dev/null http://127.0.0.1:%d/ && exit 0
exit 1
`, pid, port, port)
	answered := false
	for i := 0; i < 60 && !answered; i++ {
		_, err := inSandbox(sandbox, check)
		if err == nil {
			answered = true
			break
		}
		daytonaWait()
	}
	if !answered {
		return fmt.Errorf("%s did not answer on port %d in %s. Its output is in %s in the sandbox", command.line(), port, sandbox, log)
	}
	kept := ""
	if left > 0 {
		kept = fmt.Sprintf(" %s kept out of the sandbox: credentials and secret references stay where they are.", words.Count(left, "setting"))
	}
	fmt.Fprintf(out, "Running %s in Daytona sandbox %s, in %s, with staging's %s (revision %d) as environment variables, on port %d.%s Nothing was written to the hub, and the sandbox has no ConfigHub key: what your agent changes, it changes in the hub on this machine, so deleting the sandbox loses nothing.\n",
		command.line(), sandbox, dir, words.Count(n, "setting"), revision, port, kept)
	fmt.Fprintf(out, "To open it: daytona preview-url %s --port %d. To run it again after staging changes: cub mini preview --staging --daytona %s. To stop it: cub mini preview --staging --daytona %s --stop\n", sandbox, port, sandbox, sandbox)
	return nil
}

// sandboxPath is dir for sh in the sandbox: a path that does not start at
// the root is in the sandbox user's home, and the rest is quoted.
func sandboxPath(dir string) string {
	if strings.HasPrefix(dir, "/") {
		return quote(dir)
	}
	return `"$HOME"/` + quote(strings.TrimPrefix(dir, "~/"))
}

// findSandboxCommand is the app's command as findAppCommand finds it, as the
// app's own files give it: in a sandbox it listens as it would on a host,
// and Daytona's preview URL reaches it there.
func findSandboxCommand(folder string, given []string) (appCommand, error) {
	c, err := findAppCommand(folder, given)
	if err != nil {
		return c, errors.New(strings.Replace(err.Error(), "cub mini preview --staging -- python3 app.py", "cub mini preview --staging --daytona SANDBOX -- python3 app.py", 1))
	}
	if n := len(c.argv); n >= 2 && c.argv[n-2] == "--hostname" && c.argv[n-1] == "127.0.0.1" {
		c.argv = c.argv[:n-2]
		if n := len(c.argv); n > 0 && c.argv[n-1] == "--" {
			c.argv = c.argv[:n-1]
		}
	}
	if b, err := readSmallFile(filepath.Join(folder, "Procfile")); err == nil && len(given) == 0 && c.shell != "" {
		for _, l := range strings.Split(string(b), "\n") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(l), "web:"); ok && strings.TrimSpace(rest) != "" {
				c.shell = strings.TrimSpace(rest)
				break
			}
		}
	}
	return c, nil
}
