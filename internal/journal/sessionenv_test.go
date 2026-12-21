package journal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sessionWorld is a person's cub configuration with a package under it, an
// agent's configuration beside it whose cub mini links to that package, and
// an app's folder.
func sessionWorld(t *testing.T) (config, agent, pkgBin, app string) {
	t.Helper()
	base := t.TempDir()
	config = filepath.Join(base, "cfg")
	agent = config + "-agent-notes-agent"
	pkgBin = filepath.Join(config, "mini", "confighub-mini-0.10.7-mini.30-darwin-arm64", "bin")
	app = filepath.Join(base, "project")
	for _, d := range []string{pkgBin, filepath.Join(agent, "plugins", "mini", "bin"), filepath.Join(app, ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"cub", "confighub-mini-app"} {
		if err := os.WriteFile(filepath.Join(pkgBin, p), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(pkgBin, "confighub-mini-app"), filepath.Join(agent, "plugins", "mini", "bin", "confighub-mini-app")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, AdoptedFile), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	return config, agent, pkgBin, app
}

// agentSettingsIn writes the folder's settings as require-approval --agent
// does, and, when listed, the agent's record of the folder.
func agentSettingsIn(t *testing.T, app, agent string, listed bool) {
	t.Helper()
	settings := filepath.Join(app, ".claude", "settings.local.json")
	_ = os.MkdirAll(filepath.Dir(settings), 0o755)
	if err := os.WriteFile(settings, []byte(`{"env": {"CUB_CONFIG": "`+agent+`", "CUB_CONTEXT": "notes-agent"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if listed {
		if err := os.WriteFile(filepath.Join(agent, "sessions-in"), []byte(settings+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A new session in the folder require-approval set up for the agent runs cub
// as the agent, from the package, even when it inherited the person's own
// CUB_CONFIG and no cub on its PATH. In the run after a person said yes, a
// new session there found no cub in 4 of 8 worlds, and read the person's
// configuration, which its sandbox refuses, in the others.
func TestANewSessionInTheAgentsFolderRunsCubAsTheAgent(t *testing.T) {
	config, agent, bin, app := sessionWorld(t)
	agentSettingsIn(t, app, agent, true)
	got := strings.Join(sessionExports(app, config, "/usr/bin:/bin"), "\n")
	want := "export CUB_CONFIG='" + agent + "' CUB_CONTEXT='notes-agent'\nexport PATH='" + bin + `':"$PATH"`
	if got != want {
		t.Errorf("the session's exports are\n%s\nnot\n%s", got, want)
	}
	// Another cub on the PATH, such as one under the person's configuration
	// that the sandbox cannot read, does not take the package's place.
	other := filepath.Join(config, "bin")
	_ = os.MkdirAll(other, 0o755)
	_ = os.WriteFile(filepath.Join(other, "cub"), []byte("#!/bin/sh\n"), 0o755)
	if got := strings.Join(sessionExports(app, config, other+":/usr/bin"), "\n"); got != want {
		t.Errorf("with another cub on the PATH the exports are\n%s\nnot\n%s", got, want)
	}
}

// Settings that name a configuration which never set this folder up are not
// taken: the session keeps its own identity and gains only cub on the PATH.
func TestSettingsTheAgentDidNotWriteAreNotTaken(t *testing.T) {
	config, agent, bin, app := sessionWorld(t)
	agentSettingsIn(t, app, agent, false)
	got := strings.Join(sessionExports(app, config, "/usr/bin"), "\n")
	if want := "export PATH='" + bin + `':"$PATH"`; got != want {
		t.Errorf("the session's exports are\n%s\nnot\n%s", got, want)
	}
}

// In an app's folder with no agent set up, cub is put on the PATH only where
// none is; in a folder that is no app of a hub's, nothing is written.
func TestCubIsPutOnThePathOnlyInAnAppsFolderWithoutOne(t *testing.T) {
	config, _, bin, app := sessionWorld(t)
	if got := strings.Join(sessionExports(app, config, "/usr/bin"), "\n"); got != "export PATH='"+bin+`':"$PATH"` {
		t.Errorf("in the app's folder the exports are %q", got)
	}
	if got := sessionExports(app, config, bin); len(got) != 0 {
		t.Errorf("with cub on the PATH the exports are %q", got)
	}
	if got := sessionExports(t.TempDir(), config, "/usr/bin"); len(got) != 0 {
		t.Errorf("in a folder that is no app the exports are %q", got)
	}
}

// The hook writes the exports into the file Claude Code names at the start
// of a session, and the session's commands run them.
func TestTheSessionStartHookWritesTheExports(t *testing.T) {
	config, agent, bin, app := sessionWorld(t)
	agentSettingsIn(t, app, agent, true)
	file := filepath.Join(t.TempDir(), "env.sh")
	t.Setenv("CLAUDE_ENV_FILE", file)
	t.Setenv("CUB_CONFIG", config)
	t.Setenv("PATH", "/usr/bin:/bin")
	writeSessionEnv(app)
	b, _ := os.ReadFile(file)
	if !strings.Contains(string(b), "export PATH='"+bin+`':"$PATH"`) || !strings.Contains(string(b), "CUB_CONTEXT='notes-agent'") {
		t.Errorf("the session's env file holds %q", b)
	}
}

// A command printed for the person is one short form they can run: the
// launcher in their configuration, or, where there is none, plain cub. Never
// the package's own cub by its full path, with CUB_CONFIG before it: people
// called that long, and a scripted owner refused it as no program of theirs.
// From an agent's configuration it is still the person's.
func TestTheCommandForThePersonIsOneShortForm(t *testing.T) {
	config, agent, bin, _ := sessionWorld(t)
	_ = os.WriteFile(filepath.Join(config, "config.yaml"), nil, 0o600)
	home := filepath.Dir(config)
	t.Setenv("HOME", home)
	if got := PersonCub(config); got != "cub" {
		t.Errorf("with no launcher the person's cub is %q, not cub", got)
	}
	if got := PersonCub(agent); got != "cub" {
		t.Errorf("from the agent's configuration the person's cub is %q, not cub", got)
	}
	if err := WriteLauncher(config, filepath.Join(bin, "cub")); err != nil {
		t.Fatal(err)
	}
	if got, want := PersonCub(agent), "~/cfg/mini/cub"; got != want {
		t.Errorf("with the launcher the person's cub is %q, not %q", got, want)
	}
	if got := PersonCub(t.TempDir()); got != "cub" {
		t.Errorf("with no package the person's cub is %q, not cub", got)
	}
}

// The line at the end of a turn that names a change waiting for the person
// names the person's short cub, not the package's path.
func TestTheWaitingLineNamesThePersonsShortCub(t *testing.T) {
	send := tellingSession(t)
	config := os.Getenv("CUB_CONFIG")
	bin := filepath.Join(config, "mini", "confighub-mini-0.10.7-mini.30-darwin-arm64", "bin")
	_ = os.MkdirAll(bin, 0o755)
	_ = os.WriteFile(filepath.Join(bin, "cub"), []byte("#!/bin/sh\n"), 0o755)
	cub := PersonCub(config)
	send("one", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Release 1.1.0 to staging"})
	send("one", bash(`cub mini set api RELEASE=api-1.1.0 --variant base --unit api --change-desc "Release 1.1.0: answers /health for the load balancer"`))
	send("one", bash(`cub changeorder create --space api-base release-1-1-0 --in-scope-space api-staging --change-workflow workflows/api-staging-approval --description "Release 1.1.0 to staging: /health for the load balancer"`))
	line := systemMessage(t, send("one", map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Asked, with change order release-1-1-0."}))
	want := "in a terminal of your own: cub variant approve --change-order api-base/release-1-1-0 (it shows the change and asks first)."
	if cub != "cub" || !strings.HasSuffix(line, want) {
		t.Errorf("told\n%s\nnot ending\n%s", line, want)
	}
}

// In the agent's sandbox the person's configuration cannot be read, so the
// package is found through the agent's own link to it, and the command is
// still the person's. In a measured session the upload's approve line named
// plain cub there.
func TestTheCommandForThePersonIsFoundFromTheAgentsSandbox(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	owner := filepath.Join(home, "cfg")
	agent := owner + "-agent-notes-agent"
	pkg := filepath.Join(home, "elsewhere", "confighub-mini-0.10.7-mini.30-darwin-arm64", "bin")
	for _, d := range []string{pkg, filepath.Join(agent, "plugins", "mini", "bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"cub", "confighub-mini-app"} {
		_ = os.WriteFile(filepath.Join(pkg, p), []byte("#!/bin/sh\n"), 0o755)
	}
	_ = os.Symlink(filepath.Join(pkg, "confighub-mini-app"), filepath.Join(agent, "plugins", "mini", "bin", "confighub-mini-app"))
	// The person's configuration is not there to read, as in the sandbox.
	want := "CUB_CONFIG=~/cfg ~/elsewhere/confighub-mini-0.10.7-mini.30-darwin-arm64/bin/cub"
	if got := PersonCub(agent); got != want {
		t.Errorf("from the agent's sandbox the person's cub is %q, not %q", got, want)
	}
}

// With the launcher cub mini keeps in the person's configuration, the
// command handed to them is short: ~/.confighub/mini/cub, with no package path
// and no CUB_CONFIG before it, and the launcher runs the package's cub with
// that configuration. An agent's configuration holds its person's command.
func TestThePersonsCubIsTheShortLauncher(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	config := filepath.Join(home, ".confighub-walkthrough")
	bin := filepath.Join(home, "Downloads", "confighub-mini-0.11.1-mini.1-darwin-arm64", "bin")
	_ = os.MkdirAll(bin, 0o755)
	out := filepath.Join(home, "ran")
	_ = os.WriteFile(filepath.Join(bin, "cub"), []byte("#!/bin/sh\nprintf '%s %s' \"$CUB_CONFIG\" \"$*\" > "+out+"\n"), 0o755)
	if err := WriteLauncher(config, filepath.Join(bin, "cub")); err != nil {
		t.Fatal(err)
	}
	if got, want := PersonCub(config), "~/.confighub-walkthrough/mini/cub"; got != want {
		t.Errorf("the person's cub is %q, not %q", got, want)
	}
	if err := exec.Command(Launcher(config), "mini", "approve", "api-live").Run(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != config+" mini approve api-live" {
		t.Errorf("the launcher ran %q", b)
	}
	agent := config + "-agent-bot"
	_ = os.MkdirAll(filepath.Join(agent, "plugins", "mini"), 0o755)
	if err := WritePersonCub(agent, config); err != nil {
		t.Fatal(err)
	}
	// In the agent's sandbox the person's configuration cannot be read.
	_ = os.Chmod(config, 0)
	defer os.Chmod(config, 0o755)
	if got, want := PersonCub(agent), "~/.confighub-walkthrough/mini/cub"; got != want {
		t.Errorf("from the agent's configuration the person's cub is %q, not %q", got, want)
	}
}

// ConfigHub's own installer puts cub at ~/.confighub/bin/cub. The launcher
// lives elsewhere, and a file there that cub mini did not write is never
// replaced.
func TestTheLauncherReplacesNoOneElsesCub(t *testing.T) {
	config := t.TempDir()
	own := filepath.Join(config, "bin", "cub")
	_ = os.MkdirAll(filepath.Dir(own), 0o755)
	_ = os.WriteFile(own, []byte("the real cub"), 0o755)
	pkg := filepath.Join(t.TempDir(), "cub")
	_ = os.WriteFile(pkg, []byte("#!/bin/sh\n"), 0o755)
	if err := WriteLauncher(config, pkg); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(own); string(b) != "the real cub" {
		t.Errorf("ConfigHub's own cub was replaced: %q", b)
	}
	if Launcher(config) == own {
		t.Errorf("the launcher is where ConfigHub's installer puts cub")
	}
	_ = os.WriteFile(Launcher(config), []byte("someone else's"), 0o755)
	if err := WriteLauncher(config, pkg); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(Launcher(config)); string(b) != "someone else's" {
		t.Errorf("a file cub mini did not write was replaced: %q", b)
	}
}

// Every Claude Code session gets the plugin's program by its full path, as
// CONFIGHUB_PLUGIN_PROGRAM, in a new app's folder too, so that an agent
// never searches ~/.claude/plugins for it, as sessions on 0.85.0 did.
func TestEverySessionIsGivenThePluginsProgram(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "bin", "confighub")
	if err := os.MkdirAll(filepath.Dir(program), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PLUGIN_ROOT", root)
	t.Setenv("CUB_CONFIG", t.TempDir())
	file := filepath.Join(t.TempDir(), "env.sh")
	t.Setenv("CLAUDE_ENV_FILE", file)
	writeSessionEnv(t.TempDir())
	b, _ := os.ReadFile(file)
	if !strings.Contains(string(b), "export CONFIGHUB_PLUGIN_PROGRAM='"+program+"'") {
		t.Errorf("the session's env file holds %q", b)
	}
}

func TestSessionStartExportsDefaultConfigHubAgentReturnAddress(t *testing.T) {
	origHost := sessionHostname
	sessionHostname = func() (string, error) { return "Alexis-MacBook-Pro.local", nil }
	t.Cleanup(func() { sessionHostname = origHost })

	t.Setenv("CONFIGHUB_AGENT", "")
	t.Setenv("CONFIGHUB_SESSION_ID", "")
	t.Setenv("HOSTNAME", "") // macOS zsh often leaves $HOSTNAME unset
	t.Setenv("CUB_CONFIG", t.TempDir())
	file := filepath.Join(t.TempDir(), "env.sh")
	t.Setenv("CLAUDE_ENV_FILE", file)

	writeSessionEnvForSession(t.TempDir(), "550e8400-e29b-41d4-a716-446655440000")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	wantAgent := "export CONFIGHUB_AGENT='claude-alexis-macbook-pro-550e8400'"
	wantSession := "export CONFIGHUB_SESSION_ID='550e8400-e29b-41d4-a716-446655440000'"
	if !strings.Contains(got, wantAgent) {
		t.Errorf("env file missing %q, got:\n%s", wantAgent, got)
	}
	if !strings.Contains(got, wantSession) {
		t.Errorf("env file missing %q, got:\n%s", wantSession, got)
	}
}

func TestSessionStartPreservesExplicitConfigHubAgent(t *testing.T) {
	t.Setenv("CONFIGHUB_AGENT", "custom-release-bot")
	t.Setenv("CONFIGHUB_SESSION_ID", "custom-sid")
	t.Setenv("CUB_CONFIG", t.TempDir())
	file := filepath.Join(t.TempDir(), "env.sh")
	t.Setenv("CLAUDE_ENV_FILE", file)

	writeSessionEnvForSession(t.TempDir(), "550e8400-e29b-41d4-a716-446655440000")
	b, _ := os.ReadFile(file)
	if strings.Contains(string(b), "CONFIGHUB_AGENT=") || strings.Contains(string(b), "CONFIGHUB_SESSION_ID=") {
		t.Errorf("explicit CONFIGHUB_AGENT/CONFIGHUB_SESSION_ID must not be overwritten, got:\n%s", b)
	}
}

func TestDefaultAgentIdentityFormatting(t *testing.T) {
	cases := []struct {
		harness, host, sid, want string
	}{
		{"claude", "devbox.internal.example", "AbCd-1234-ef56", "claude-devbox-abcd1234"},
		{"claude", "", "deadbeef9999", "claude-local-deadbeef"},
		{"claude", "My_Weird Host!!", "", "claude-my-weird-host"},
	}
	for _, tc := range cases {
		if got := defaultAgentIdentity(tc.harness, tc.host, tc.sid); got != tc.want {
			t.Errorf("defaultAgentIdentity(%q,%q,%q) = %q, want %q", tc.harness, tc.host, tc.sid, got, tc.want)
		}
	}
}
