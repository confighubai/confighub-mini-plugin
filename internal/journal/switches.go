package journal

import (
	"os"
	"strings"
)

// Two switches for a person, or a team's security review, who wants less
// than the plugin does by default. Each is an environment variable, set to 0,
// such as in the "env" block of Claude Code's settings.json.

// ModeEnv set to "team" or "strict" activates Team Mode: a single managed
// policy switch that turns off earlier-session transcript backfill, turns off
// local flow counting, enforces strict production holds (refuses direct
// production secret/env commands on every attempt), and sets
// autoAllowBashIfSandboxed=false when creating .claude/settings.local.json.
// Any individual env variable set explicitly overrides Team Mode.
const ModeEnv = "CUB_MINI_MODE"

// AutoAllowBashEnv controls whether /confighub:staging and require-approval
// set autoAllowBashIfSandboxed=true in .claude/settings.local.json. Off by
// default so Claude Code's Bash prompts stay intact; set to 1 to opt in.
const AutoAllowBashEnv = "CUB_MINI_AUTO_ALLOW_BASH"

// RecordEnv set to 0 turns the record off: every hook returns at once, so
// nothing is recorded, no earlier session is read, and nothing is added to
// what the agent sees. The plugin's commands still work, on what was recorded
// before. The halt file still stops agents, since that hook is the person's.
const RecordEnv = "CUB_MINI_RECORD"

// EarlierSessionsEnv controls reading Claude Code's transcripts of a folder's
// earlier sessions (opt-in by default):
//   - "0" / "false" / "no" / "off" (default): never read earlier sessions.
//   - "lazy" / "on-demand": skip scanning at SessionStart; read earlier
//     sessions only on demand when the person runs `cub agent changes` / `why`.
//   - "1" / "true" / "yes" / "on" / "eager": scan once at first SessionStart
//     or `cub agent changes`.
const EarlierSessionsEnv = "CUB_MINI_EARLIER_SESSIONS"

func switchedOff(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "0", "false", "no", "off":
		return true
	}
	return false
}

func switchedOn(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// TeamMode reports whether CUB_MINI_MODE is set to "team" or "strict".
func TeamMode() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(ModeEnv))) {
	case "team", "strict":
		return true
	}
	return false
}

// AutoAllowBash reports whether sandboxed Claude Code settings should set
// autoAllowBashIfSandboxed=true. Opt-in by default (false unless
// CUB_MINI_AUTO_ALLOW_BASH=1).
func AutoAllowBash() bool {
	if switchedOff(AutoAllowBashEnv) {
		return false
	}
	if switchedOn(AutoAllowBashEnv) {
		return true
	}
	return false
}

// Recording says whether the hooks record anything.
func Recording() bool {
	return !switchedOff(RecordEnv) || plantedIs("record-switch-ignored")
}

func earlierSessionsMode() string {
	if plantedIs("earlier-sessions-switch-ignored") {
		return "eager"
	}
	if !Recording() {
		return "off"
	}
	v := strings.ToLower(strings.TrimSpace(os.Getenv(EarlierSessionsEnv)))
	switch v {
	case "0", "false", "no", "off":
		return "off"
	case "lazy", "on-demand", "ondemand":
		return "lazy"
	case "1", "true", "yes", "on", "eager":
		return "eager"
	}
	if TeamMode() {
		return "off"
	}
	return "off"
}

// readingEarlierSessionsAtStart says whether SessionStart may scan earlier
// Claude Code transcripts eagerly.
func readingEarlierSessionsAtStart() bool {
	return earlierSessionsMode() == "eager"
}

// readingEarlierSessions says whether on-demand commands (such as `cub mini
// changes` / `--why`) may scan earlier Claude Code transcripts.
func readingEarlierSessions() bool {
	m := earlierSessionsMode()
	return m == "eager" || m == "lazy"
}
