package promote

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

// fakeDaytonaState names the folder the daytona stand-in below keeps its
// state in. The stand-in is this test binary.
const fakeDaytonaState = "DAYTONA_TEST_FAKE_DAYTONA"

// fakeDaytona answers as the daytona command does: info --format json
// describes a sandbox by its id, name and state; exec runs a command line in
// the sandbox, here a folder of this machine standing in for its home. It
// keeps everything exec was given, decoded, in reached: what reached the
// sandbox.
func fakeDaytona(args []string) int {
	state := os.Getenv(fakeDaytonaState)
	f, _ := os.OpenFile(filepath.Join(state, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	fmt.Fprintln(f, strings.Join(args[:min(2, len(args))], " "))
	f.Close()
	var boxes map[string]map[string]string
	b, _ := os.ReadFile(filepath.Join(state, "sandboxes.json"))
	json.Unmarshal(b, &boxes)
	if len(args) < 2 {
		return 2
	}
	box, ok := boxes[args[1]]
	if !ok {
		fmt.Fprintln(os.Stderr, "Error: sandbox not found")
		return 1
	}
	switch args[0] {
	case "info":
		if b, err := os.ReadFile(filepath.Join(state, "describe-as")); err == nil {
			box["name"] = strings.TrimSpace(string(b))
		}
		b, _ := json.Marshal(box)
		os.Stdout.Write(append(b, '\n'))
	case "exec":
		if len(args) != 4 || args[2] != "--" || box["state"] != "started" {
			return 2
		}
		line := args[3]
		if m := regexp.MustCompile(`echo ([A-Za-z0-9+/=]+) \|`).FindStringSubmatch(line); m != nil {
			script, _ := base64.StdEncoding.DecodeString(m[1])
			r, _ := os.OpenFile(filepath.Join(state, "reached"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			r.Write(append(script, '\n'))
			r.Close()
		}
		home := filepath.Join(state, "home")
		cmd := exec.Command("/bin/sh", "-c", line)
		cmd.Dir = home
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			if e, ok := err.(*exec.ExitError); ok {
				return e.ExitCode()
			}
			return 1
		}
	default:
		return 2
	}
	return 0
}

// daytonaWorld is the daytona stand-in with one started sandbox, dev-box,
// holding a copy of the app's folder.
type daytonaWorld struct {
	t     *testing.T
	state string
	port  int
}

func newDaytonaWorld(t *testing.T, app string) *daytonaWorld {
	t.Helper()
	state := t.TempDir()
	os.MkdirAll(filepath.Join(state, "bin"), 0o755)
	os.MkdirAll(filepath.Join(state, "home"), 0o755)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(state, "bin", "daytona")
	write(t, bin, fmt.Sprintf("#!/bin/sh\n%s=%q exec %q \"$@\"\n", fakeDaytonaState, state, exe), 0o755)
	was, wasWait := daytonaBin, daytonaWait
	daytonaBin, daytonaWait = func() string { return bin }, func() { time.Sleep(100 * time.Millisecond) }
	t.Cleanup(func() { daytonaBin, daytonaWait = was, wasWait })
	write(t, filepath.Join(state, "sandboxes.json"), `{"dev-box":{"id":"5f2c9a1e-0b7d-4e7a-9d55-3c1e2b7a9f10","name":"dev-box","state":"started","target":"eu"}}`, 0o644)
	if err := exec.Command("cp", "-R", app, filepath.Join(state, "home", filepath.Base(app))).Run(); err != nil {
		t.Fatal(err)
	}
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	return &daytonaWorld{t: t, state: state, port: port}
}

func (d *daytonaWorld) read(file string) string {
	b, _ := os.ReadFile(filepath.Join(d.state, file))
	return string(b)
}

func (d *daytonaWorld) serves() string {
	c := http.Client{Timeout: 2 * time.Second}
	res, err := c.Get("http://127.0.0.1:" + strconv.Itoa(d.port) + "/")
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	b := make([]byte, 100)
	n, _ := res.Body.Read(b)
	return strings.TrimSpace(string(b[:n]))
}

// The app runs in the sandbox's copy of its folder with staging's settings:
// it serves staging's value, the app's folder here is unchanged, and no
// credential or secret reference reaches the sandbox or what the person
// reads. Each fault planted is seen to fail its check.
func TestDaytonaRunsTheAppWithStagingsSettings(t *testing.T) {
	for _, plant := range []string{"", "credential-sent", "copy-settings-unpassed"} {
		t.Run("planted="+plant, func(t *testing.T) {
			p := newPreviewApp(t, "autumn", "summer")
			d := newDaytonaWorld(t, p.dir)
			before := folderSum(t, p.dir)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			said, err := p.preview(t, "--staging", "--daytona", "dev-box", "--port", strconv.Itoa(d.port))
			t.Cleanup(func() { p.preview(t, "--staging", "--daytona", "dev-box", "--stop") })
			if err != nil {
				t.Fatalf("%v\n%s", err, said)
			}
			reached := d.read("reached")
			failed := map[string]bool{
				"credential-sent":        strings.Contains(reached, "tok_9f8e7d6c5b4a") || strings.Contains(said, "tok_"),
				"copy-settings-unpassed": d.serves() != "banner=autumn",
			}
			for check, f := range failed {
				if f != (check == plant) {
					t.Errorf("%s failed: %v, with %q planted:\n%s\nreached the sandbox:\n%s", check, f, plant, said, reached)
				}
			}
			if strings.Contains(reached, "secret://") || folderSum(t, p.dir) != before || strings.Contains(said, "autumn") {
				t.Errorf("a secret reference reached the sandbox, the folder changed, or a value was printed:\n%s", said)
			}
			if plant == "" {
				t.Logf("what the person sees:\n%s", said)
				for _, want := range []string{
					"Running python3 app.py in Daytona sandbox dev-box, in shop, with staging's 1 setting (revision 4) as environment variables, on port",
					"2 settings kept out of the sandbox: credentials and secret references stay where they are.",
					"Nothing was written to the hub, and the sandbox has no ConfigHub key",
					"To open it: daytona preview-url dev-box --port",
					"To stop it: cub mini preview --staging --daytona dev-box --stop",
				} {
					if !strings.Contains(said, want) {
						t.Errorf("missing %q in:\n%s", want, said)
					}
				}
				stopped, err := p.preview(t, "--staging", "--daytona", "dev-box", "--stop")
				if err != nil || !strings.Contains(stopped, "is stopped. The sandbox itself is left as it is.") {
					t.Errorf("stop: %v %s", err, stopped)
				}
				for i := 0; i < 100 && d.serves() != ""; i++ {
					time.Sleep(100 * time.Millisecond)
				}
				if d.serves() != "" {
					t.Errorf("the app still answers after it was stopped")
				}
			}
		})
	}
}

// A sandbox Daytona does not describe by the name given, or one not
// started, runs nothing. Planted, the check is seen to be what refuses.
func TestDaytonaRunsNothingInASandboxItCannotConfirm(t *testing.T) {
	for _, plant := range []string{"", "sandbox-unchecked"} {
		t.Run("planted="+plant, func(t *testing.T) {
			p := newPreviewApp(t, "autumn", "summer")
			d := newDaytonaWorld(t, p.dir)
			write(t, filepath.Join(d.state, "describe-as"), "someone-elses-box", 0o644)
			if plant != "" {
				defer delivery.Plant(plant)()
			}
			said, err := p.preview(t, "--staging", "--daytona", "dev-box", "--port", strconv.Itoa(d.port))
			t.Cleanup(func() {
				os.Remove(filepath.Join(d.state, "describe-as"))
				p.preview(t, "--staging", "--daytona", "dev-box", "--stop")
			})
			ran := strings.Contains(d.read("calls"), "exec")
			if plant == "" && (err == nil || !strings.Contains(err.Error(), "nothing was run: Daytona describes another sandbox than dev-box") || ran) {
				t.Errorf("an unconfirmed sandbox ran the app: %v\n%s", err, said)
			}
			if plant != "" && !ran {
				t.Errorf("with sandbox-unchecked planted nothing ran: %v", err)
			}
		})
	}
	p := newPreviewApp(t, "autumn", "summer")
	d := newDaytonaWorld(t, p.dir)
	write(t, filepath.Join(d.state, "sandboxes.json"), `{"dev-box":{"id":"x","name":"dev-box","state":"stopped"}}`, 0o644)
	if _, err := p.preview(t, "--staging", "--daytona", "dev-box"); err == nil || !strings.Contains(err.Error(), "is stopped, not started; start it with daytona start dev-box") || strings.Contains(d.read("calls"), "exec") {
		t.Errorf("a stopped sandbox: %v", err)
	}
}

// Only staging runs in a sandbox: production's settings go to production's
// host when the person approves. Nothing reaches Daytona otherwise.
func TestDaytonaRunsStagingOnly(t *testing.T) {
	p := newPreviewApp(t, "autumn", "summer")
	d := newDaytonaWorld(t, p.dir)
	for _, args := range [][]string{{"--production", "--daytona", "dev-box"}, {"--daytona", "dev-box"}, {"--staging", "--sandbox-dir", "shop"}} {
		if _, err := p.preview(t, args...); err == nil {
			t.Errorf("%v ran", args)
		}
	}
	if d.read("calls") != "" {
		t.Errorf("Daytona was asked:\n%s", d.read("calls"))
	}
}

// A sandbox with no copy of the app's folder says how to put it there.
func TestDaytonaSaysWhereTheAppGoes(t *testing.T) {
	p := newPreviewApp(t, "autumn", "summer")
	d := newDaytonaWorld(t, p.dir)
	os.RemoveAll(filepath.Join(d.state, "home", "shop"))
	_, err := p.preview(t, "--staging", "--daytona", "dev-box")
	if err == nil || !strings.Contains(err.Error(), "nothing was run: the sandbox dev-box has no folder shop. Put the app there as you do for your agent's work, for example with git clone, or name its folder with --sandbox-dir") {
		t.Errorf("no folder: %v", err)
	}
}
