package promote

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/previewapp"
)

// An unrelated HTTP response must never make a stale preview registration live.
func TestPreviewRejectsAnUnownedPort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "wrong app") }))
	defer srv.Close()
	r := previewRun{PID: os.Getpid(), Port: srv.Listener.Addr().(*net.TCPAddr).Port, Marker: "instance-unknown"}
	if _, err := r.check(t.TempDir()); err == nil {
		t.Fatal("offered an unrelated server as this app's preview")
	}
}
func TestPreviewRejectsShellStartScripts(t *testing.T) {
	folder := t.TempDir()
	os.WriteFile(filepath.Join(folder, "package.json"), []byte(`{"scripts":{"start":"node server.js && echo other"}}`), 0600)
	if _, err := previewapp.Entry(folder); err == nil {
		t.Fatal("interpreted an arbitrary npm shell script")
	}
}
func testPreviewRuntime(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"lsof", "node"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
}

func TestPreviewLaunchIsOwnedAndSurvivesItsLaunchingCall(t *testing.T) {
	testPreviewRuntime(t)
	app, state := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(app, "server.js"), []byte(`require("http").createServer((q,s)=>s.end(process.env.GREETING)).listen(0,"127.0.0.1")`), 0600)
	env := filepath.Join(app, "app.env")
	os.WriteFile(env, []byte("GREETING=hello\n"), 0600)
	r, err := startPreview(app, state, "server.js", env, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.stop(state) })
	url, err := r.check(state)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if strings.TrimSpace(string(b)) != "hello" {
		t.Fatal("wrong settings")
	}
	// Losing the inspection tool must not report success or signal the app.
	originalPath := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	if err := r.stop(state); err == nil {
		t.Fatal("claimed the preview was stopped without inspecting it")
	}
	t.Setenv("PATH", originalPath)
	if _, err := r.check(state); err != nil {
		t.Fatal(err)
	}
	if err := r.stop(state); err != nil {
		t.Fatal(err)
	}
	// Reusing the exact port must neither identify nor stop the replacement.
	replacement, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(r.Port)))
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	go http.Serve(replacement, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "replacement") }))
	if _, err := r.check(state); err == nil {
		t.Fatal("reported stopped app")
	}
}

func TestPreviewRefusesNonLoopbackListener(t *testing.T) {
	testPreviewRuntime(t)
	dir := t.TempDir()
	source := `const fs=require("node:fs");fs.writeFileSync("pid",String(process.pid));require("http").createServer((q,s)=>s.end("wrong")).listen(0,"0.0.0.0");`
	if err := os.WriteFile(filepath.Join(dir, "wrong.js"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(dir, "app.env")
	if err := os.WriteFile(env, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := startPreview(dir, t.TempDir(), "wrong.js", env, 1); err == nil || !strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("expected loopback refusal, got %v", err)
	}
	pid, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	number, _ := strconv.Atoi(string(pid))
	if number < 2 || syscall.Kill(number, 0) == nil {
		t.Fatal("non-loopback process left running")
	}
}

func TestPreviewUsesTheAttachedAppsScopedSession(t *testing.T) {
	base := t.TempDir()
	app, owner, scoped := filepath.Join(base, "app"), filepath.Join(base, "owner"), filepath.Join(base, "scoped")
	settings := filepath.Join(app, ".claude", "settings.local.json")
	for _, dir := range []string{filepath.Dir(settings), owner, scoped} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	settings, _ = filepath.EvalSymlinks(filepath.Dir(settings))
	settings = filepath.Join(settings, "settings.local.json")
	if err := os.WriteFile(settings, []byte(`{"env":{"CUB_CONFIG":`+strconv.Quote(scoped)+`,"CUB_CONTEXT":"pickup-agent"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scoped, "sessions-in"), []byte(settings+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, ".confighub-app"), []byte("pickup\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(app)
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")
	for _, pair := range [][2]string{{owner, "pickup-agent"}, {scoped, "owner"}} {
		t.Setenv("CUB_CONFIG", pair[0])
		t.Setenv("CUB_CONTEXT", pair[1])
		if err := Preview("unused", []string{"--status"}); err == nil || !strings.Contains(err.Error(), "run-codex") {
			t.Fatalf("wrong identity got %v", err)
		}
		if _, err := os.Stat(filepath.Join(pair[0], "local-previews")); !os.IsNotExist(err) {
			t.Fatal("created preview state with the wrong identity")
		}
	}
	// In Claude Code, never leak Codex/owner-launcher jargon.
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CUB_CONFIG", owner)
	t.Setenv("CUB_CONTEXT", "pickup-agent")
	if err := Preview("unused", []string{"--status"}); err == nil || !strings.Contains(err.Error(), "Claude Code") || strings.Contains(err.Error(), "run-codex") || strings.Contains(err.Error(), "owner launcher") {
		t.Fatalf("claude code wrong identity got %v", err)
	}
	t.Setenv("CLAUDECODE", "")
	alias := filepath.Join(base, "scoped-alias")
	if err := os.Symlink(scoped, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", alias)
	t.Setenv("CUB_CONTEXT", "pickup-agent")
	if err := Preview("unused", []string{"--status"}); err == nil || !strings.Contains(err.Error(), "no preview process is registered") || !strings.Contains(err.Error(), "cub mini preview") {
		t.Fatalf("matching scoped identity: %v", err)
	}
}

func TestPreviewHonorsAStopAtItsPrivateMarker(t *testing.T) {
	testPreviewRuntime(t)
	app, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(app, "server.js"), []byte(`require("http").createServer((q,s)=>s.end("preview")).listen(0,"127.0.0.1")`), 0600); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(app, "app.env")
	if err := os.WriteFile(env, nil, 0600); err != nil {
		t.Fatal(err)
	}
	r, err := startPreview(app, state, "server.js", env, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.stop(state) })
	if err := os.WriteFile(filepath.Join(state, r.Marker), []byte("S"), 0600); err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		owned, err := r.owned(state)
		if err != nil {
			t.Fatal(err)
		}
		if !owned {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("preview did not honor its scoped stop request")
}

func TestPreviewSettingsRequireAnIsolatedEdit(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--set", "GREETING=hello"}, "reason"},
		{[]string{"--set", "--variant=base", "--change-desc", "friendlier"}, "KEY=VALUE"},
		{[]string{"--set", "GREETING=hello", "--change-desc", "friendlier", "--status"}, "read or stop"},
		{[]string{"--change-desc", "unused"}, "--set"},
	} {
		err := Preview("unused", tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("preview %q: got %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestRegisteredPreviewStatusInOrdinarySession(t *testing.T) {
	testPreviewRuntime(t)
	app := t.TempDir()
	t.Chdir(app)
	app, err := filepath.EvalSymlinks(app)
	if err != nil {
		t.Fatal(err)
	}
	config := t.TempDir()
	t.Setenv("CUB_CONFIG", "")
	t.Setenv("CUB_CONTEXT", "")
	settings := filepath.Join(app, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"env":{"CUB_CONFIG":`+strconv.Quote(config)+`,"CUB_CONTEXT":"board-agent"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "sessions-in"), []byte(settings+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	note := journal.OutsideNoteIn(config, app)
	if err := os.MkdirAll(filepath.Dir(note), 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.WritePrivateAdoptedNote(note, journal.AdoptedNote{Name: "board"}); err != nil {
		t.Fatal(err)
	}
	if handled, err := RegisteredPreviewStatus(io.Discard); !handled || err == nil {
		t.Fatal("reported a preview before the first launch")
	}
	if _, err := os.Stat(filepath.Join(config, "local-previews")); !os.IsNotExist(err) {
		t.Fatalf("lookup created state: %v", err)
	}
	dir := previewDirectory(config, "board-agent", app, "board", "preview")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "server.js"), []byte(`require('node:http').createServer((q,s)=>s.end('Evening collection')).listen(0,'127.0.0.1')`), 0600); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(app, ".env")
	if err := os.WriteFile(envFile, nil, 0600); err != nil {
		t.Fatal(err)
	}
	child, err := startPreview(app, dir, "server.js", envFile, 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.stop(dir) })
	data, err := json.Marshal(child)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if handled, err := RegisteredPreviewStatus(&out); !handled || err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "127.0.0.1:"+strconv.Itoa(child.Port)+"/") || !strings.Contains(out.String(), "app revision 3") {
		t.Fatalf("wrong preview: %s", out.String())
	}
	// A new chat also finds named history previews alongside the legacy default.
	named := previewDirectory(config, "board-agent", app, "board", "live-r5")
	if err := os.MkdirAll(named, 0700); err != nil {
		t.Fatal(err)
	}
	history, err := startPreview(app, named, "server.js", envFile, 5)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = history.stop(named) })
	history.Name, history.LiveRevisionID = "live-r5", "revision-5"
	namedData, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(named, "run.json"), namedData, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if handled, err := RegisteredPreviewStatus(&out); !handled || err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "is running at") != 2 || !strings.Contains(out.String(), "saved production settings, app revision 5") {
		t.Fatalf("did not verify both previews: %s", out.String())
	}
	out.Reset()
	if err := runningPreviews(&out, config, "another-context", app, "board"); err == nil || out.Len() != 0 {
		t.Fatal("exposed a preview from another hub context")
	}
	if err := os.Remove(filepath.Join(config, "sessions-in")); err != nil {
		t.Fatal(err)
	}
	if handled, err := RegisteredPreviewStatus(io.Discard); handled || err != nil {
		t.Fatal("used a registration that does not belong to this folder")
	}
}
