// Package portable implements the local, redistributable sample application.
// Its runtime and app state live outside the immutable distribution directory.
package hub

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type M = map[string]any

const Format = 1
const NodeImage = "kindest/node:v1.35.0"
const RegistryImage = "registry:2"

type Manifest struct {
	Format   int               `json:"format"`
	Platform string            `json:"platform"`
	HubBuild string            `json:"hubBuild"`
	Files    map[string]string `json:"files"`
}
type Runtime struct {
	Format       int `json:"format"`
	Build, ID    string
	API, OCI, PG int
	Root         string
	created      bool // set only when this call creates the descriptor under the runtime lock
}
type State struct {
	Format                                                           int `json:"format"`
	ID, Package, Runtime, Space, Provider, Worker, Registry, Cluster string
	GitPort, RegistryPort, AppPort                                   int
	Images                                                           map[string]string
	Initialized, TargetReady                                         bool
	BundleSHA256                                                     string `json:"bundleSHA256,omitempty"`
	TargetOwner                                                      string `json:"targetOwner,omitempty"`
	TargetOwnerID                                                    string `json:"targetOwnerID,omitempty"`
}
type App struct {
	Root, Package string
	State         State
	Manifest      Manifest
	JSON          bool
	// Owner, when set, is the cub configuration that holds the administrator's
	// key and is signed in when the hub starts, as "cub server install" does.
	// When empty the hub keeps a credential directory of its own.
	Owner, OwnerKey string
	// UseContext makes the hub's context the person's current one.
	UseContext bool
}

func must[T any](v T, e error) T { check(e); return v }
func check(e error) {
	if e != nil {
		panic(e)
	}
}
func require(ok bool, f string, a ...any) {
	if !ok {
		panic(fmt.Errorf(f, a...))
	}
}
func exists(p string) bool { _, e := os.Stat(p); return e == nil }
func read(p string) []byte { return must(os.ReadFile(p)) }
func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func randomID() string {
	b := make([]byte, 6)
	_, e := rand.Read(b)
	check(e)
	return hex.EncodeToString(b)
}
func save(p string, v any) {
	b := must(json.MarshalIndent(v, "", "  "))
	write(p, append(b, '\n'), 0600)
}
func load[T any](p string) T { var v T; check(json.Unmarshal(read(p), &v)); return v }
func write(p string, b []byte, mode os.FileMode) {
	check(os.MkdirAll(filepath.Dir(p), 0700))
	tmp := must(os.CreateTemp(filepath.Dir(p), ".new-*"))
	name := tmp.Name()
	defer os.Remove(name)
	check(tmp.Chmod(mode))
	_, e := tmp.Write(b)
	check(e)
	check(tmp.Close())
	check(os.Rename(name, p))
}
func abs(p string) string { return must(filepath.Abs(p)) }

// Resolve existing ancestors too, so an absent directory below a symlink
// cannot bypass private-state placement checks.
func realPath(p string) string {
	p = abs(p)
	if exists(p) {
		return must(filepath.EvalSymlinks(p))
	}
	return filepath.Join(realPath(filepath.Dir(p)), filepath.Base(p))
}
func beneath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
func privateRoot(p string) string {
	p = realPath(p)
	home := realPath(must(os.UserHomeDir()))
	require(beneath(home, p), "%s is not under your home folder, and a hub's private files must be: set CUB_CONFIG to a folder under your home", p)
	return p
}
func (a *App) path(p ...string) string { return filepath.Join(append([]string{a.Root}, p...)...) }
func (a *App) bin(name string) string  { return filepath.Join(a.Package, "bin", name) }
func environment(extra map[string]string) []string {
	result := []string{"PATH=/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8"}
	for k, v := range extra {
		result = append(result, k+"="+v)
	}
	return result
}
func (a *App) run(dir string, env map[string]string, input []byte, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	c.Dir = dir
	c.Env = environment(env)
	c.Stdin = bytes.NewReader(input)
	var out, stderr bytes.Buffer
	c.Stdout = &out
	c.Stderr = &stderr
	if e := c.Run(); e != nil {
		name := filepath.Base(args[0])
		logPath := a.path("last-error-" + name + ".log")
		write(logPath, stderr.Bytes(), 0600)
		output := stderr.String()
		var hint string
		if name == "initdb" && strings.Contains(output, "shmget(") &&
			(strings.Contains(output, "Operation not permitted") || strings.Contains(output, "Permission denied")) {
			hint = ". This shell blocked PostgreSQL shared memory. If you are in a sandboxed agent session, run the same command in your own terminal, then return to the agent"
		}
		panic(fmt.Errorf("%s failed: %w (details: %s)%s", name, e, logPath, hint))
	}
	return out.String()
}
func attempt(fn func()) (err error) {
	// A reader that stops early, as in `cub mini adopt ... | head`, must not
	// kill a command part way through what it changes: with SIGPIPE ignored a
	// write to the closed pipe fails and the command carries on to its end.
	signal.Ignore(syscall.SIGPIPE)
	defer func() {
		if v := recover(); v != nil {
			if e, ok := v.(error); ok {
				err = e
			} else {
				err = fmt.Errorf("%v", v)
			}
		}
	}()
	fn()
	return
}

var selectedPorts = map[int]bool{}

func freePort() int {
	// The package supports macOS, whose ephemeral client range starts at
	// 49152. Selecting a port from that range minutes before binding let an
	// outgoing install connection take it. Keep service ports below it and
	// check the wildcard bind used by the Git server as well as loopback.
	var last error
	for i := 0; i < 100; i++ {
		var b [2]byte
		_, e := rand.Read(b[:])
		check(e)
		p := 20000 + int(binary.BigEndian.Uint16(b[:]))%20000
		if selectedPorts[p] {
			continue
		}
		// macOS lets the wildcard bind succeed while another program holds
		// the port on loopback alone, which is where every hub listens.
		lo, e := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", p))
		if e != nil {
			last = e
			continue
		}
		check(lo.Close())
		l, e := net.Listen("tcp4", fmt.Sprintf(":%d", p))
		if e != nil {
			last = e
			continue
		}
		check(l.Close())
		selectedPorts[p] = true
		return p
	}
	// A hundred ports all refused is rarely a hundred ports in use; what the
	// last refusal said, such as too many open files, is the reason.
	panic(fmt.Errorf("no available local service port in 20000 to 39999 after 100 tries; the last said: %v", last))
}
func alive(p int) bool {
	c, e := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", p), time.Second)
	if e != nil {
		return false
	}
	c.Close()
	return true
}
func wait(label string, timeout, interval time.Duration, fn func() error) {
	deadline := time.Now().Add(timeout)
	var e error
	for time.Now().Before(deadline) {
		if e = fn(); e == nil {
			return
		}
		time.Sleep(min(interval, time.Until(deadline)))
	}
	panic(fmt.Errorf("%s: %w", label, e))
}
func getJSON(url string) (M, error) {
	c := http.Client{Timeout: 3 * time.Second}
	r, e := c.Get(url)
	if e != nil {
		return nil, e
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", r.StatusCode)
	}
	var v M
	e = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&v)
	return v, e
}
func lock(p string) func() {
	check(os.MkdirAll(filepath.Dir(p), 0700))
	f := must(os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600))
	check(syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }
}
func (a *App) start(root, name string, env map[string]string, args ...string) {
	pidFile := filepath.Join(root, name+".pid")
	if exists(pidFile) {
		// After a crash or a restart the recorded PID may now be another
		// program's. Only a process started from this hub's folder is its own.
		pid := load[int](pidFile)
		if command, ok := processCommand(pid); ok && processRunning(pid) && strings.Contains(command, root) {
			panic(fmt.Errorf("%s PID %d exists but endpoint is unavailable; inspect its private log", name, pid))
		}
	}
	f := must(os.OpenFile(filepath.Join(root, name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600))
	defer f.Close()
	c := exec.Command(args[0], args[1:]...)
	c.Dir = root
	c.Env = environment(env)
	c.Stdout = f
	c.Stderr = f
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	check(c.Start())
	save(pidFile, c.Process.Pid)
	check(c.Process.Release())
}

// stopDeadline is how long a stop waits for a process to end before saying
// it has not.
var stopDeadline = 30 * time.Second

// stopProcess stops a process of the hub's and returns only once it has
// ended. One it cannot end, as when a sandbox keeps the signal from it, is
// said with its PID and the command that ends it from outside, and its PID
// file is kept: nothing says it stopped when it did not. A hub server that
// runs with no PID file, as an earlier stop inside a sandbox left them, is
// found by what it was started as, and stopped too.
func stopProcess(root, name string) {
	p := filepath.Join(root, name+".pid")
	var pids []int
	if exists(p) {
		pids = append(pids, load[int](p))
	} else if name == "hub" {
		pids = serverPIDs(root)
	}
	for _, pid := range pids {
		endProcess(root, name, pid)
	}
	if exists(p) {
		check(os.Remove(p))
	}
}

// serverPIDs are the hub servers running from root: started as
// ROOT/bin/confighub serve.
func serverPIDs(root string) []int {
	// The kernel names a program by its real path, /private/var for /var.
	programs := []string{filepath.Join(root, "bin", "confighub"), filepath.Join(realPath(root), "bin", "confighub")}
	var out []int
	for _, pid := range processes() {
		if pid == os.Getpid() || !processRunning(pid) {
			continue
		}
		command, ok := processCommand(pid)
		if !ok {
			continue
		}
		for _, program := range programs {
			if strings.HasPrefix(command, program+" ") && strings.Contains(command, program+" serve") {
				out = append(out, pid)
				break
			}
		}
	}
	return out
}

// endProcess asks one process of the hub's to stop and waits, to a
// deadline, for it to end.
func endProcess(root, name string, pid int) {
	if !processRunning(pid) {
		return
	}
	command, known := processCommand(pid)
	require(known, "%s (PID %d) may still be running, and what that process is cannot be read here, so it was not stopped. From a terminal outside any sandbox: kill %d", name, pid, pid)
	require(strings.Contains(command, root) || strings.Contains(command, realPath(root)), "refusing to stop unrelated PID %d", pid)
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		panic(fmt.Errorf("%s (PID %d) is still running: it could not be asked to stop here (%v). From a terminal outside any sandbox: kill %d", name, pid, err, pid))
	}
	deadline := time.Now().Add(stopDeadline)
	for processRunning(pid) {
		if time.Now().After(deadline) {
			panic(fmt.Errorf("%s (PID %d) is still running %s after it was asked to stop. From a terminal outside any sandbox: kill %d", name, pid, stopDeadline, pid))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// psCommand and psRunning ask /bin/ps, where the kernel could not be read.
func psCommand(pid int) (string, bool) {
	out, e := exec.Command("/bin/ps", "-p", fmt.Sprint(pid), "-o", "command=").Output()
	if e != nil {
		// ps exits 1 for a PID that is not there; one that cannot run at all,
		// as in a sandbox, has learned nothing.
		var exit *exec.ExitError
		return "", errors.As(e, &exit)
	}
	return strings.TrimSpace(string(out)), true
}

func psRunning(pid int) bool {
	out, _ := exec.Command("/bin/ps", "-p", fmt.Sprint(pid), "-o", "stat=").Output()
	s := strings.TrimSpace(string(out))
	return s != "" && !strings.HasPrefix(s, "Z")
}
func copyTree(src, dst string) {
	info := must(os.Lstat(src))
	if info.Mode()&os.ModeSymlink != 0 {
		check(os.MkdirAll(filepath.Dir(dst), 0700))
		check(os.Symlink(must(os.Readlink(src)), dst))
		return
	}
	if !info.IsDir() {
		write(dst, read(src), info.Mode().Perm())
		return
	}
	check(os.MkdirAll(dst, 0700))
	for _, e := range must(os.ReadDir(src)) {
		copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()))
	}
}

// linkTree is copyTree for a package's runtime, by hard links where it can. A
// hub's runtime has to outlive its package, and a link does, with no second copy
// of a few hundred megabytes; nothing writes to these files in place. Across
// disks it copies.
func linkTree(src, dst string) {
	info := must(os.Lstat(src))
	if info.IsDir() {
		check(os.MkdirAll(dst, 0700))
		for _, e := range must(os.ReadDir(src)) {
			linkTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()))
		}
		return
	}
	if info.Mode()&os.ModeSymlink == 0 {
		check(os.MkdirAll(filepath.Dir(dst), 0700))
		// On macOS a file is cloned: its own file, sharing the disk until one
		// changes. A hard link would be one file under many names, in every
		// cub configuration that uses the package, and macOS may answer
		// "where is this program" with any of them, such as another hub's
		// half-filled runtime; dyld then looks there for the libraries
		// PostgreSQL loads beside itself, and PostgreSQL does not start.
		if cloneFile(src, dst) == nil || os.Link(src, dst) == nil {
			return
		}
	}
	copyTree(src, dst)
}

func object(v any) M {
	if v == nil {
		return M{}
	}
	return v.(map[string]any)
}
func array(v any) []any {
	if v == nil {
		return nil
	}
	return v.([]any)
}
func at(v any, keys ...string) any {
	for _, k := range keys {
		v = object(v)[k]
	}
	return v
}
func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
func (a *App) save() { save(a.path("state.json"), a.State) }
