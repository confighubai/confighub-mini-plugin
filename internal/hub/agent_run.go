package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const agentRunHelp = `cub agent run: launch Claude Code, Codex CLI, or Antigravity inside one progressive ConfigHub flow.

Usage:
  cub agent run claude [--space SPACE] [--agent NAME] [--test] [--dry-run] [-- <claude args...>]
  cub agent run codex  [--space SPACE] [--agent NAME] [--test] [--dry-run] [-- <codex args...>]
  cub agent run agy    [--space SPACE] [--agent NAME] [--test] [--dry-run] [-- <agy args...>]

Works progressively across Zero Hub, Local Hub, and Cloud Hub with zero global IDE/agent edits:
  - Zero Hub (no Hub profile yet): arms session-scoped hooks for this process only (--settings for Claude,
    ephemeral CODEX_HOME for Codex) — never edits ~/.claude or ~/.codex.
  - Local Hub & Cloud Hub: auto-discovers this folder's scoped proposer profile (or use --agent NAME)
    and optionally binds a durable ConfigHub Space (--space SPACE) across chats, worktrees, or sandboxes.
  - Strips inherited CUB_CONFIG, CUB_CONTEXT, CUB_TOKEN, VERCEL_TOKEN, FLY_API_TOKEN, and HEROKU_API_KEY
    so owner/prod credentials never leak into the agent session.
  - Stamps CONFIGHUB_AGENT, CONFIGHUB_SESSION_ID, and CONFIGHUB_SPACE (when set).
  - With --test, refuses launch if live production keys (sk_live_*, rk_live_*, pk_live_*) are present.
`

var (
	errNoScopedProfile = errors.New("no scoped agent profile found")
	validSpaceSlugRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

type agentRunPlan struct {
	Tool       string
	AgentName  string
	AgentDir   string
	Space      string
	SpaceState string
	Mode       string
	Binary     string
	Args       []string
	Env        []string
	UnsetKeys  []string
	ProfileRef string
	Cleanup    func()
}

var (
	agentRunLookPath = exec.LookPath
	agentRunExec     = runAgentCommand
	agentRunSelfExe  = os.Executable
)

func runAgentCommand(bin string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

// AgentRun implements `cub agent run <claude|codex|agy> [--space SPACE] [--agent NAME] [--test] [--dry-run] [-- <args...>]`.
func AgentRun(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	tool, agentName, space, testMode, dryRun, extra, showHelp, err := parseAgentRunArgs(args)
	if err != nil {
		return err
	}
	if showHelp {
		_, _ = io.WriteString(stdout, agentRunHelp)
		return nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	plan, err := buildAgentRunPlan(tool, agentName, space, cwd, os.Environ(), extra, testMode, dryRun)
	if err != nil {
		return err
	}
	if plan.Cleanup != nil {
		defer plan.Cleanup()
	}
	if dryRun {
		fmt.Fprintf(stdout, "agent:   %s\n", plan.AgentName)
		if plan.Mode != "" {
			fmt.Fprintf(stdout, "mode:    %s\n", plan.Mode)
		}
		if plan.Space != "" {
			if plan.SpaceState != "" {
				fmt.Fprintf(stdout, "space:   %s (%s)\n", plan.Space, plan.SpaceState)
			} else {
				fmt.Fprintf(stdout, "space:   %s\n", plan.Space)
			}
		}
		fmt.Fprintf(stdout, "profile: %s\n", plan.ProfileRef)
		fmt.Fprintf(stdout, "unset:   %s\n", strings.Join(plan.UnsetKeys, ", "))
		fmt.Fprintf(stdout, "command: %s\n", formatShellCommand(plan.Binary, plan.Args))
		return nil
	}
	if plan.Space != "" && stderr != nil {
		state := plan.SpaceState
		if state == "" {
			state = "local space · zero-hub"
		}
		fmt.Fprintf(stderr, "ConfigHub: space %q (%s) · durable .env/TOML/YAML/JSON context attached\n", plan.Space, state)
	}
	return agentRunExec(plan.Binary, plan.Args, plan.Env, stdin, stdout, stderr)
}

func parseAgentRunArgs(args []string) (tool, agentName, space string, testMode, dryRun bool, extra []string, showHelp bool, err error) {
	if len(args) == 0 {
		return "", "", "", false, false, nil, true, nil
	}
	isAgentRunFlag := func(a string) bool {
		return a == "--agent" || strings.HasPrefix(a, "--agent=") ||
			a == "--space" || strings.HasPrefix(a, "--space=") ||
			a == "--dry-run" || a == "--test" || a == "-h" || a == "--help"
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			extra = append(extra, args[i+1:]...)
			break
		}
		if tool != "" && !isAgentRunFlag(a) {
			// Pass any tool-specific flags (e.g. -p, exec, --model) directly through.
			extra = append(extra, args[i:]...)
			break
		}
		switch {
		case a == "-h" || a == "--help" || a == "help":
			return "", "", "", false, false, nil, true, nil
		case a == "--dry-run":
			dryRun = true
		case a == "--test":
			testMode = true
		case a == "--agent":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", "", "", false, false, nil, false, fmt.Errorf("agent run: --agent requires a name")
			}
			i++
			agentName = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--agent="):
			agentName = strings.TrimSpace(strings.TrimPrefix(a, "--agent="))
			if agentName == "" {
				return "", "", "", false, false, nil, false, fmt.Errorf("agent run: --agent requires a name")
			}
		case a == "--space":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", "", "", false, false, nil, false, fmt.Errorf("agent run: --space requires a Space name")
			}
			i++
			space = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--space="):
			space = strings.TrimSpace(strings.TrimPrefix(a, "--space="))
			if space == "" {
				return "", "", "", false, false, nil, false, fmt.Errorf("agent run: --space requires a Space name")
			}
		case tool == "" && (a == "claude" || a == "codex" || a == "agy" || a == "antigravity"):
			if a == "antigravity" {
				tool = "agy"
			} else {
				tool = a
			}
		case tool == "" && !strings.HasPrefix(a, "-"):
			return "", "", "", false, false, nil, false, fmt.Errorf("agent run: unsupported tool %q (use 'claude', 'codex', or 'agy')", a)
		default:
			return "", "", "", false, false, nil, false, fmt.Errorf("agent run: unknown flag %q (pass tool flags after '--')", a)
		}
	}
	if tool == "" {
		return "", "", "", false, false, nil, false, fmt.Errorf("agent run: specify 'claude', 'codex', or 'agy' (e.g. cub agent run claude)")
	}
	if space != "" && !validSpaceSlugRe.MatchString(space) {
		return "", "", "", false, false, nil, false, fmt.Errorf("agent run: invalid --space %q (use letters, digits, '.', '_', or '-')", space)
	}
	return tool, agentName, space, testMode, dryRun, extra, false, nil
}

var agentRunStripKeys = []string{
	"CUB_CONFIG",
	"CUB_CONTEXT",
	"CUB_TOKEN",
	"VERCEL_TOKEN",
	"FLY_API_TOKEN",
	"HEROKU_API_KEY",
}

func checkNoLiveKeys(env []string) error {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(v, "sk_live_") || strings.HasPrefix(v, "rk_live_") || strings.HasPrefix(v, "pk_live_") {
			return fmt.Errorf("agent run --test refused: live production credential detected in %s (unset it or use a test key)", k)
		}
	}
	return nil
}

func buildAgentRunPlan(tool, agentName, space, cwd string, baseEnv, extra []string, testMode, dryRun bool) (agentRunPlan, error) {
	if testMode {
		if err := checkNoLiveKeys(baseEnv); err != nil {
			return agentRunPlan{}, err
		}
	}
	sanitizedEnv := stripEnvKeys(baseEnv, agentRunStripKeys...)
	var agentDir, resolvedName string
	var err error
	agentDir, resolvedName, err = resolveScopedAgentDir(agentName, cwd, baseEnv)
	zeroHubMode := false
	if err != nil {
		// Fail closed whenever the caller explicitly asked for a named --agent
		// profile or multiple ambiguous profiles exist on disk.
		if agentName != "" || !errors.Is(err, errNoScopedProfile) {
			return agentRunPlan{}, err
		}
		zeroHubMode = true
		switch tool {
		case "agy":
			resolvedName = "antigravity"
		default:
			resolvedName = tool
		}
	}

	sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_AGENT="+resolvedName)
	if envLookup(sanitizedEnv, "CONFIGHUB_SESSION_ID") == "" {
		sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_SESSION_ID="+newAgentSessionID())
	}
	var spaceState string
	if space != "" {
		sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_SPACE="+space)
		spaceState = probeHubSpaceState(space, baseEnv)
	}
	selfBin, _ := agentRunSelfExe()
	if selfBin != "" {
		if resolved, rerr := filepath.EvalSymlinks(selfBin); rerr == nil {
			selfBin = resolved
		}
		sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_PLUGIN_PROGRAM="+selfBin)
	}

	mode := "scoped-profile"
	if zeroHubMode {
		mode = "zero-hub (session-scoped, no global edits)"
	}

	switch tool {
	case "claude":
		claudeBin, err := agentRunLookPath("claude")
		if err != nil {
			return agentRunPlan{}, fmt.Errorf("agent run claude: 'claude' not found on PATH")
		}
		if !zeroHubMode {
			settings := filepath.Join(agentDir, "claude-settings.json")
			if _, err := os.Stat(settings); err != nil {
				return agentRunPlan{}, fmt.Errorf("agent run claude: missing %s (create it with 'cub agent require-approval APP --variant live --agent %s')", settings, resolvedName)
			}
			cmdArgs := append([]string{"--settings", settings}, extra...)
			return agentRunPlan{
				Tool:       "claude",
				AgentName:  resolvedName,
				AgentDir:   agentDir,
				Space:      space,
				SpaceState: spaceState,
				Mode:       mode,
				Binary:     claudeBin,
				Args:       cmdArgs,
				Env:        sanitizedEnv,
				UnsetKeys:  append([]string(nil), agentRunStripKeys...),
				ProfileRef: settings,
			}, nil
		}
		settingsPath, cleanup, err := prepareSessionClaudeSettings(selfBin, space, dryRun)
		if err != nil {
			return agentRunPlan{}, err
		}
		cmdArgs := append([]string{"--settings", settingsPath}, extra...)
		return agentRunPlan{
			Tool:       "claude",
			AgentName:  resolvedName,
			Space:      space,
			SpaceState: spaceState,
			Mode:       mode,
			Binary:     claudeBin,
			Args:       cmdArgs,
			Env:        sanitizedEnv,
			UnsetKeys:  append([]string(nil), agentRunStripKeys...),
			ProfileRef: settingsPath,
			Cleanup:    cleanup,
		}, nil

	case "codex":
		if !zeroHubMode {
			launcher := filepath.Join(agentDir, "run-codex")
			if !runnable(launcher) {
				return agentRunPlan{}, fmt.Errorf("agent run codex: missing executable %s (create it with 'cub agent require-approval APP --variant live --agent %s')", launcher, resolvedName)
			}
			return agentRunPlan{
				Tool:       "codex",
				AgentName:  resolvedName,
				AgentDir:   agentDir,
				Space:      space,
				SpaceState: spaceState,
				Mode:       mode,
				Binary:     launcher,
				Args:       append([]string(nil), extra...),
				Env:        sanitizedEnv,
				UnsetKeys:  append([]string(nil), agentRunStripKeys...),
				ProfileRef: launcher,
			}, nil
		}
		codexBin, err := agentRunLookPath("codex")
		if err != nil {
			return agentRunPlan{}, fmt.Errorf("agent run codex: 'codex' not found on PATH")
		}
		codexHome, cleanup, err := prepareSessionCodexHome(selfBin, baseEnv, dryRun)
		if err != nil {
			return agentRunPlan{}, err
		}
		sanitizedEnv = stripEnvKeys(sanitizedEnv, "CODEX_HOME")
		sanitizedEnv = append(sanitizedEnv, "CODEX_HOME="+codexHome)
		return agentRunPlan{
			Tool:       "codex",
			AgentName:  resolvedName,
			Space:      space,
			SpaceState: spaceState,
			Mode:       mode,
			Binary:     codexBin,
			Args:       append([]string(nil), extra...),
			Env:        sanitizedEnv,
			UnsetKeys:  append([]string(nil), agentRunStripKeys...),
			ProfileRef: filepath.Join(codexHome, "hooks.json"),
			Cleanup:    cleanup,
		}, nil

	case "agy":
		agyBin, err := agentRunLookPath("agy")
		if err != nil {
			return agentRunPlan{}, fmt.Errorf("agent run agy: 'agy' not found on PATH")
		}
		profileRef := "zero-hub (sanitized env)"
		if agentDir != "" {
			profileRef = agentDir
			sanitizedEnv = append(sanitizedEnv, "CUB_CONFIG="+agentDir, "CUB_CONTEXT="+resolvedName)
		}
		return agentRunPlan{
			Tool:       "agy",
			AgentName:  resolvedName,
			AgentDir:   agentDir,
			Space:      space,
			SpaceState: spaceState,
			Mode:       mode,
			Binary:     agyBin,
			Args:       append([]string(nil), extra...),
			Env:        sanitizedEnv,
			UnsetKeys:  append([]string(nil), agentRunStripKeys...),
			ProfileRef: profileRef,
		}, nil

	default:
		return agentRunPlan{}, fmt.Errorf("agent run: unsupported tool %q", tool)
	}
}

func prepareSessionClaudeSettings(selfBin, space string, dryRun bool) (string, func(), error) {
	if dryRun {
		return "<session-temp>/claude-settings.json (ephemeral; ~/.claude untouched)", nil, nil
	}
	if selfBin == "" {
		selfBin = "confighub"
	}
	dir, err := os.MkdirTemp("", "confighub-claude-*")
	if err != nil {
		return "", nil, fmt.Errorf("agent run claude: create session dir: %w", err)
	}
	hookCmd := shellQuoteArg(selfBin) + " mini hook || true"
	mkHook := func(matcher string) []map[string]any {
		entry := map[string]any{
			"hooks": []map[string]any{
				{"type": "command", "command": hookCmd, "timeout": 10},
			},
		}
		if matcher != "" {
			entry["matcher"] = matcher
		}
		return []map[string]any{entry}
	}
	doc := map[string]any{
		"hooks": map[string]any{
			"SessionStart":     mkHook(""),
			"UserPromptSubmit": mkHook(""),
			"PreToolUse":       mkHook("Edit|Write|MultiEdit|NotebookEdit|Bash"),
			"PostToolUse":      mkHook("Edit|Write|MultiEdit|NotebookEdit|Bash"),
			"Stop":             mkHook(""),
		},
	}
	if space != "" {
		doc["env"] = map[string]string{"CONFIGHUB_SPACE": space}
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	settingsPath := filepath.Join(dir, "claude-settings.json")
	if err := os.WriteFile(settingsPath, append(raw, '\n'), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return settingsPath, func() { _ = os.RemoveAll(dir) }, nil
}

func prepareSessionCodexHome(selfBin string, baseEnv []string, dryRun bool) (string, func(), error) {
	if dryRun {
		return "<session-temp>/codex-home", nil, nil
	}
	if selfBin == "" {
		selfBin = "confighub"
	}
	dir, err := os.MkdirTemp("", "confighub-codex-*")
	if err != nil {
		return "", nil, fmt.Errorf("agent run codex: create session dir: %w", err)
	}
	// Symlink existing login/config files read-only without mutating user CODEX_HOME.
	srcHome := envLookup(baseEnv, "CODEX_HOME")
	if srcHome == "" {
		if home := envLookup(baseEnv, "HOME"); home != "" {
			srcHome = filepath.Join(home, ".codex")
		}
	}
	if srcHome != "" {
		for _, name := range []string{"auth.json", "config.toml"} {
			src := filepath.Join(srcHome, name)
			if _, serr := os.Stat(src); serr == nil {
				_ = os.Symlink(src, filepath.Join(dir, name))
			}
		}
	}
	hookCmd := shellQuoteArg(selfBin) + " mini hook --codex || true"
	mkHook := func(matcher string) []map[string]any {
		entry := map[string]any{
			"hooks": []map[string]any{
				{"type": "command", "command": hookCmd, "timeout": 10},
			},
		}
		if matcher != "" {
			entry["matcher"] = matcher
		}
		return []map[string]any{entry}
	}
	doc := map[string]any{
		"hooks": map[string]any{
			"SessionStart":     mkHook(""),
			"UserPromptSubmit": mkHook(""),
			"PreToolUse":       mkHook("Bash"),
			"PostToolUse":      mkHook("Bash"),
			"Stop":             mkHook(""),
		},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks.json"), append(raw, '\n'), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

func resolveScopedAgentDir(agentName, cwd string, baseEnv []string) (dir, name string, err error) {
	baseCfg := envLookup(baseEnv, "CUB_CONFIG")
	if baseCfg == "" {
		home := envLookup(baseEnv, "HOME")
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home != "" {
			baseCfg = filepath.Join(home, ".confighub")
		}
	}
	baseCfg = filepath.Clean(baseCfg)

	if agentName != "" {
		candidate := baseCfg + "-agent-" + agentName
		if st, serr := os.Stat(candidate); serr == nil && st.IsDir() {
			return candidate, agentName, nil
		}
		return "", "", fmt.Errorf("agent run: no scoped profile for agent %q at %s (run 'cub agent require-approval APP --variant live --agent %s')", agentName, candidate, agentName)
	}

	// 1. Check the folder's bound agent session (.claude/settings.local.json).
	if regCfg, regCtx := journal.RegisteredAgentSession(cwd); regCfg != "" {
		n := regCtx
		if n == "" {
			n = agentNameFromDir(regCfg)
		}
		return regCfg, n, nil
	}

	// 2. Fall back to scanning sibling <base>-agent-* profiles when unambiguous.
	matches, _ := filepath.Glob(baseCfg + "-agent-*")
	var valid []string
	for _, m := range matches {
		if st, serr := os.Stat(m); serr == nil && st.IsDir() {
			if exists(filepath.Join(m, "claude-settings.json")) || runnable(filepath.Join(m, "run-codex")) {
				valid = append(valid, m)
			}
		}
	}
	sort.Strings(valid)
	if len(valid) == 1 {
		return valid[0], agentNameFromDir(valid[0]), nil
	}
	if len(valid) > 1 {
		names := make([]string, 0, len(valid))
		for _, v := range valid {
			names = append(names, agentNameFromDir(v))
		}
		return "", "", fmt.Errorf("agent run: multiple scoped agent profiles found (%s); specify --agent NAME", strings.Join(names, ", "))
	}
	return "", "", fmt.Errorf("agent run: %w for this folder; run '/confighub:staging' or 'cub agent require-approval APP --variant live --agent bot'", errNoScopedProfile)
}

func agentNameFromDir(dir string) string {
	base := filepath.Base(filepath.Clean(dir))
	if _, after, ok := strings.Cut(base, "-agent-"); ok && after != "" {
		return after
	}
	return base
}

func envLookup(env []string, key string) string {
	prefix := key + "="
	val := ""
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			val = strings.TrimPrefix(kv, prefix)
		}
	}
	return strings.TrimSpace(val)
}

func stripEnvKeys(env []string, keys ...string) []string {
	drop := make(map[string]bool, len(keys))
	for _, k := range keys {
		drop[k] = true
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if drop[k] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func formatShellCommand(bin string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, shellQuoteArg(bin))
	for _, a := range args {
		parts = append(parts, shellQuoteArg(a))
	}
	return strings.Join(parts, " ")
}

func shellQuoteArg(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsAny(s, " \t\n'\"\\$`!&|;()<>*?[]{}~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var agentRunProbeSpace = defaultProbeHubSpaceState

func probeHubSpaceState(space string, baseEnv []string) string {
	if agentRunProbeSpace == nil {
		return "local space · zero-hub"
	}
	return agentRunProbeSpace(space, baseEnv)
}

func defaultProbeHubSpaceState(space string, baseEnv []string) string {
	cfg := envLookup(baseEnv, "CUB_CONFIG")
	if cfg == "" {
		if home := envLookup(baseEnv, "HOME"); home != "" {
			cfg = filepath.Join(home, ".confighub")
		}
	}
	cubBin := findCubBinary(cfg)
	if cubBin == "" {
		return "local space · zero-hub"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cubBin, "space", "get", space, "-o", "json")
	cmd.Env = baseEnv
	if err := cmd.Run(); err == nil {
		ctxName := envLookup(baseEnv, "CUB_CONTEXT")
		if ctxName == "" {
			ctxName = currentContextIn(cubBin, cfg)
		}
		if ctxName != "" {
			return "hub space · context " + ctxName
		}
		return "hub space"
	}
	return "local space · zero-hub"
}

func newAgentSessionID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("sess-%d", time.Now().UnixNano())
	}
	return "sess-" + hex.EncodeToString(b)
}
