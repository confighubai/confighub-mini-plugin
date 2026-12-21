package journal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// writeSessionEnv gives a new Claude Code session, through the file Claude
// Code names in CLAUDE_ENV_FILE at its start, what its commands need to work
// on the app in its folder through the hub, with nothing for the person to
// type:
//
//   - In a folder cub mini require-approval --agent set up for an agent, the
//     agent's cub configuration and context. The folder's own settings name
//     them too, but Claude Code lets a variable the session inherited win
//     over them, so a person who had set CUB_CONFIG for their own terminal
//     started a session that read their configuration, which the agent's
//     sandbox refuses. This makes the agent's sign-in the one its commands
//     use; it widens nothing.
//   - The folder of the package cub mini runs from, at the front of PATH, so
//     that cub is found. The package is under the person's cub configuration,
//     and nothing else put it on a new session's PATH. In an agent's folder it
//     goes first even when another cub is on the PATH: a cub under the
//     person's configuration is one the agent's sandbox cannot read.
//
// It writes nothing in a folder that is no app of a hub's.
// sessionHostname returns the machine name for default CONFIGHUB_AGENT tags
// without relying on shell $HOSTNAME (which macOS zsh often leaves unset).
var sessionHostname = os.Hostname

func writeSessionEnv(cwd string) {
	writeSessionEnvForSession(cwd, "")
}

func writeSessionEnvForSession(cwd, sessionID string) {
	file := os.Getenv("CLAUDE_ENV_FILE")
	if file == "" {
		return
	}
	lines := sessionExports(cwd, os.Getenv("CUB_CONFIG"), os.Getenv("PATH"))
	// The plugin's own program, for the session's shells: Claude Code sets
	// CLAUDE_PLUGIN_ROOT for the plugin's hooks only, and agents searched
	// ~/.claude/plugins for the program to run mini get.
	if root := os.Getenv("CLAUDE_PLUGIN_ROOT"); root != "" {
		if program := filepath.Join(root, "bin", "confighub"); runnable(program) {
			lines = append(lines, "export CONFIGHUB_PLUGIN_PROGRAM="+shellQuote(program))
		}
	}
	// Default return-address provenance for core `cub` (v0.11.31+): stamps
	// harness + machine + short session ID into revision/audit metadata without
	// overriding an explicit user-configured CONFIGHUB_AGENT.
	if strings.TrimSpace(os.Getenv("CONFIGHUB_AGENT")) == "" {
		host, _ := sessionHostname()
		if id := defaultAgentIdentity("claude", host, sessionID); id != "" {
			lines = append(lines, "export CONFIGHUB_AGENT="+shellQuote(id))
		}
	}
	if sid := strings.TrimSpace(sessionID); sid != "" && strings.TrimSpace(os.Getenv("CONFIGHUB_SESSION_ID")) == "" {
		lines = append(lines, "export CONFIGHUB_SESSION_ID="+shellQuote(sid))
	}
	if len(lines) == 0 {
		return
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		logError(err)
		return
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		logError(err)
	}
}

// defaultAgentIdentity builds a clean, shell-safe return-address identifier
// such as "claude-alexismac-550e8400" from the harness name, OS hostname, and
// session ID. It is informational provenance (for tracing a Hub revision back
// to the originating machine and session), not authentication.
func defaultAgentIdentity(harness, hostname, sessionID string) string {
	h := sanitizeIdentityToken(harness, 16)
	if h == "" {
		h = "agent"
	}
	host := hostname
	if short, _, ok := strings.Cut(host, "."); ok {
		host = short
	}
	host = sanitizeIdentityToken(host, 24)
	if host == "" {
		host = "local"
	}
	sid := shortSessionToken(sessionID, 8)
	if sid == "" {
		return h + "-" + host
	}
	return h + "-" + host + "-" + sid
}

func sanitizeIdentityToken(s string, maxLen int) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= maxLen {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func shortSessionToken(sessionID string, maxLen int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(sessionID)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			if b.Len() >= maxLen {
				break
			}
		}
	}
	return b.String()
}

// sessionExports is the shell lines writeSessionEnv writes, for a session in
// cwd that inherited the cub configuration config and the PATH path.
func sessionExports(cwd, config, path string) []string {
	var lines []string
	agentConfig, agentContext := RegisteredAgentSession(cwd)
	app := agentConfig != ""
	for _, d := range []string{cwd, Project(cwd)} {
		app = app || (d != "" && AdoptedName(d) != "")
	}
	if !app {
		return nil
	}
	if agentConfig != "" {
		config = agentConfig
		lines = append(lines, "export CUB_CONFIG="+shellQuote(agentConfig)+" CUB_CONTEXT="+shellQuote(agentContext))
	}
	if config == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return lines
		}
		config = filepath.Join(home, ".confighub")
	}
	if bin := packageBin(config); bin != "" && (agentConfig != "" || !onPath("cub", path)) {
		lines = append(lines, "export PATH="+shellQuote(bin)+`:"$PATH"`)
	}
	return lines
}

// RegisteredAgentSession is the agent's cub configuration and context that the folder's
// .claude/settings.local.json gives its sessions, when require-approval
// --agent wrote them there: the agent's configuration lists that file in its
// own record of the folders it set up. Settings that name a configuration
// which does not list the file are not taken.
func RegisteredAgentSession(cwd string) (string, string) {
	for _, d := range []string{cwd, Project(cwd)} {
		if d == "" {
			continue
		}
		settings := filepath.Join(d, ".claude", "settings.local.json")
		b, err := os.ReadFile(settings)
		if err != nil {
			continue
		}
		var doc struct {
			Env map[string]any `json:"env"`
		}
		if json.Unmarshal(b, &doc) != nil {
			continue
		}
		config, _ := doc.Env["CUB_CONFIG"].(string)
		context, _ := doc.Env["CUB_CONTEXT"].(string)
		if config == "" || context == "" {
			continue
		}
		listed, err := os.ReadFile(filepath.Join(config, "sessions-in"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(listed), "\n") {
			if strings.TrimSpace(line) == settings {
				return config, context
			}
		}
	}
	return "", ""
}

// packageBin is the folder of the package whose cub mini a cub configuration
// runs, which holds its cub: the one its mini plugin links to, or else the
// newest package installed under it.
func packageBin(config string) string {
	link := filepath.Join(config, "plugins", "mini", "bin", "confighub-mini-app")
	if target, err := os.Readlink(link); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(link), target)
		}
		if bin := filepath.Dir(target); exists(filepath.Join(bin, "cub")) {
			return bin
		}
	}
	found, _ := filepath.Glob(filepath.Join(config, "mini", "confighub-mini-*", "bin", "cub"))
	if len(found) == 0 {
		return ""
	}
	sort.Slice(found, func(i, j int) bool {
		return LaterVersion(packageVersion(found[j]), packageVersion(found[i]))
	})
	return filepath.Dir(found[len(found)-1])
}

// packageVersion is the version in a package's folder name, from the path of
// its cub.
func packageVersion(cub string) string {
	name := filepath.Base(filepath.Dir(filepath.Dir(cub)))
	name = strings.TrimPrefix(name, "confighub-mini-")
	for _, platform := range []string{"-darwin-arm64", "-darwin-amd64", "-linux-arm64", "-linux-amd64"} {
		name = strings.TrimSuffix(name, platform)
	}
	return name
}

// onPath says a program of that name is in one of the PATH's folders.
func onPath(name, path string) bool {
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			continue
		}
		if st, err := os.Stat(filepath.Join(d, name)); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

// shellQuote quotes a word for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// PersonCub is cub as the person runs it in a terminal of their own, for a
// command printed for them to copy. It is one of two short forms. A new
// terminal has no cub on its PATH after the plugin installed confighub mini,
// so where cub mini keeps a launcher in the person's configuration,
// ~/.confighub/mini/cub, which runs the package's cub with that
// configuration, it is that; otherwise it is plain cub. config is the cub
// configuration in use, the person's or an agent's beside it. Only from an
// agent's sandbox, where the person's configuration cannot be read to know
// which, is the package's own cub named by its full path.
func PersonCub(config string) string {
	home, _ := os.UserHomeDir()
	if config == "" {
		if home == "" {
			return "cub"
		}
		config = filepath.Join(home, ".confighub")
	}
	// In an agent's sandbox the person's configuration cannot be read, so
	// require-approval --agent leaves the person's command in the agent's.
	if b, err := os.ReadFile(filepath.Join(config, personCubFile)); err == nil {
		if said := strings.TrimSpace(string(b)); said != "" && !strings.ContainsAny(said, "\n;&|`$") {
			return said
		}
	}
	owner := ownerConfig(config)
	if runnable(Launcher(owner)) {
		return tildePath(Launcher(owner), home)
	}
	// With the person's configuration there to read and no launcher in it,
	// they run cub by name: that is how they set it up. The package's own
	// cub by its full path is a long line from a folder they did not know,
	// and a scripted owner refused it as no program of theirs.
	if st, err := os.Stat(owner); err == nil && st.IsDir() {
		if _, err := os.ReadDir(owner); err == nil {
			return "cub"
		}
	}
	// In an agent's session the sandbox keeps the person's configuration
	// from being read, so the package is found through the agent's own link
	// to it, which the agent's configuration holds; or as the program that
	// runs this, when that is the package's own.
	bin := packageBin(owner)
	if bin == "" {
		bin = packageBin(config)
	}
	if bin == "" {
		if exe, err := os.Executable(); err == nil && filepath.Base(exe) == "confighub-mini-app" && exists(filepath.Join(filepath.Dir(exe), "cub")) {
			bin = filepath.Dir(exe)
		}
	}
	if bin == "" {
		return "cub"
	}
	command := tildePath(filepath.Join(bin, "cub"), home)
	if home == "" || filepath.Clean(owner) != filepath.Join(home, ".confighub") {
		command = "CUB_CONFIG=" + tildePath(owner, home) + " " + command
	}
	return command
}

// ownerConfig is the person's cub configuration for an agent's beside it,
// which require-approval --agent names CONFIG-agent-NAME; any other is its own.
func ownerConfig(config string) string {
	config = filepath.Clean(config)
	base := filepath.Base(config)
	if i := strings.LastIndex(base, "-agent-"); i > 0 {
		// The person's configuration is not checked for: in the agent's
		// sandbox it cannot be read. The agent's holds its link to cub mini.
		if exists(filepath.Join(config, "plugins", "mini")) {
			return filepath.Join(filepath.Dir(config), base[:i])
		}
	}
	return config
}

// tildePath is a path as a shell takes it: under ~ where it is in the home
// folder, and quoted where it needs it.
func tildePath(path, home string) string {
	if home != "" {
		if rest, err := filepath.Rel(home, path); err == nil && rest != "." && !strings.HasPrefix(rest, "..") && !strings.ContainsAny(rest, " \t\n'\"\\$`!*?[](){}<>|&;#~") {
			return "~/" + rest
		}
	}
	if !strings.ContainsAny(path, " \t\n'\"\\$`!*?[](){}<>|&;#~") {
		return path
	}
	return shellQuote(path)
}

// personCubFile, in an agent's cub configuration, holds the command its
// person runs cub by, which the agent's sandbox keeps it from finding out.
const personCubFile = "person-cub"

// Launcher is where cub mini keeps the person's short cub: CONFIG/mini/cub,
// beside the packages cub mini get and /confighub:staging unpack. Not CONFIG/bin/cub,
// where ConfigHub's own installer puts cub itself.
func Launcher(config string) string { return filepath.Join(config, "mini", "cub") }

// launcherMark is in every launcher cub mini writes, and in no other file it
// would replace.
const launcherMark = "written by cub mini"

// WriteLauncher keeps CONFIG/mini/cub a script that runs cub, the package's,
// with CUB_CONFIG set to CONFIG, so that the command a person is handed is
// ~/.confighub/mini/cub mini approve APP-live and not the package's path. It
// is written again when the package changes, and left alone otherwise.
func WriteLauncher(config, cub string) error {
	config, err := filepath.Abs(config)
	if err != nil {
		return err
	}
	if cub, err = filepath.Abs(cub); err != nil {
		return err
	}
	script := "#!/bin/sh\n# cub with the cub configuration this file is in, " + launcherMark + ", so that a\n# terminal of your own runs it by one short path. It is written again on an update.\nCUB_CONFIG=" +
		shellQuote(config) + " exec " + shellQuote(cub) + " \"$@\"\n"
	path := Launcher(config)
	if b, err := os.ReadFile(path); err == nil && string(b) == script {
		return nil
	} else if err == nil && !strings.Contains(string(b), launcherMark) {
		// Someone else's file: it is left as it is.
		return nil
	} else if err != nil && !os.IsNotExist(err) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(script), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// WritePersonCub leaves in an agent's configuration the command its person
// runs cub by, for the commands the agent hands over.
func WritePersonCub(agentConfig, owner string) error {
	return os.WriteFile(filepath.Join(agentConfig, personCubFile), []byte(PersonCub(owner)+"\n"), 0o644)
}

// runnable says a file is there and may be run.
func runnable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}
