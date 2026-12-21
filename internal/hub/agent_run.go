package hub

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const agentRunHelp = `cub agent run: launch Claude Code, Codex CLI, or Antigravity with scoped isolation.

Usage:
  cub agent run claude [--agent NAME] [--test] [--dry-run] [-- <claude args...>]
  cub agent run codex  [--agent NAME] [--test] [--dry-run] [-- <codex args...>]
  cub agent run agy    [--agent NAME] [--test] [--dry-run] [-- <agy args...>]

Eliminates manual env-var wrapper gymnastics (env -u CUB_CONFIG -u CUB_CONTEXT claude --settings ...):
  - Auto-discovers this folder's scoped agent profile (or the sole profile on disk) when --agent is omitted.
  - Clears inherited CUB_CONFIG, CUB_CONTEXT, CUB_TOKEN, VERCEL_TOKEN, FLY_API_TOKEN, and HEROKU_API_KEY so owner/prod credentials never leak into the agent session.
  - Stamps CONFIGHUB_AGENT and CONFIGHUB_SESSION_ID so every config change attributes cleanly to this session.
  - With --test, refuses launch if live production keys (sk_live_*, rk_live_*) are present in the environment.
`

type agentRunPlan struct {
	Tool       string
	AgentName  string
	AgentDir   string
	Binary     string
	Args       []string
	Env        []string
	UnsetKeys  []string
	ProfileRef string
}

var (
	agentRunLookPath = exec.LookPath
	agentRunExec     = runAgentCommand
)

func runAgentCommand(bin string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

// AgentRun implements `cub agent run <claude|codex|agy> [--agent NAME] [--test] [--dry-run] [-- <args...>]`.
func AgentRun(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	tool, agentName, testMode, dryRun, extra, showHelp, err := parseAgentRunArgs(args)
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
	plan, err := buildAgentRunPlan(tool, agentName, cwd, os.Environ(), extra, testMode)
	if err != nil {
		return err
	}
	if dryRun {
		fmt.Fprintf(stdout, "agent:   %s\n", plan.AgentName)
		fmt.Fprintf(stdout, "profile: %s\n", plan.ProfileRef)
		fmt.Fprintf(stdout, "unset:   %s\n", strings.Join(plan.UnsetKeys, ", "))
		fmt.Fprintf(stdout, "command: %s\n", formatShellCommand(plan.Binary, plan.Args))
		return nil
	}
	return agentRunExec(plan.Binary, plan.Args, plan.Env, stdin, stdout, stderr)
}

func parseAgentRunArgs(args []string) (tool, agentName string, testMode, dryRun bool, extra []string, showHelp bool, err error) {
	if len(args) == 0 {
		return "", "", false, false, nil, true, nil
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			extra = append(extra, args[i+1:]...)
			break
		}
		if tool != "" && a != "--agent" && !strings.HasPrefix(a, "--agent=") && a != "--dry-run" && a != "--test" && a != "-h" && a != "--help" {
			// Pass any tool-specific flags (e.g. -p, exec, --model) directly through.
			extra = append(extra, args[i:]...)
			break
		}
		switch {
		case a == "-h" || a == "--help" || a == "help":
			return "", "", false, false, nil, true, nil
		case a == "--dry-run":
			dryRun = true
		case a == "--test":
			testMode = true
		case a == "--agent":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", "", false, false, nil, false, fmt.Errorf("agent run: --agent requires a name")
			}
			i++
			agentName = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--agent="):
			agentName = strings.TrimSpace(strings.TrimPrefix(a, "--agent="))
			if agentName == "" {
				return "", "", false, false, nil, false, fmt.Errorf("agent run: --agent requires a name")
			}
		case tool == "" && (a == "claude" || a == "codex" || a == "agy" || a == "antigravity"):
			if a == "antigravity" {
				tool = "agy"
			} else {
				tool = a
			}
		case tool == "" && !strings.HasPrefix(a, "-"):
			return "", "", false, false, nil, false, fmt.Errorf("agent run: unsupported tool %q (use 'claude', 'codex', or 'agy')", a)
		default:
			return "", "", false, false, nil, false, fmt.Errorf("agent run: unknown flag %q (pass tool flags after '--')", a)
		}
	}
	if tool == "" {
		return "", "", false, false, nil, false, fmt.Errorf("agent run: specify 'claude', 'codex', or 'agy' (e.g. cub agent run claude)")
	}
	return tool, agentName, testMode, dryRun, extra, false, nil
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

func buildAgentRunPlan(tool, agentName, cwd string, baseEnv, extra []string, testMode bool) (agentRunPlan, error) {
	if testMode {
		if err := checkNoLiveKeys(baseEnv); err != nil {
			return agentRunPlan{}, err
		}
	}
	sanitizedEnv := stripEnvKeys(baseEnv, agentRunStripKeys...)
	var agentDir, resolvedName string
	var err error
	if tool == "agy" {
		if d, n, rerr := resolveScopedAgentDir(agentName, cwd, baseEnv); rerr == nil {
			agentDir, resolvedName = d, n
		} else {
			resolvedName = agentName
			if resolvedName == "" {
				resolvedName = "antigravity"
			}
		}
	} else {
		agentDir, resolvedName, err = resolveScopedAgentDir(agentName, cwd, baseEnv)
		if err != nil {
			return agentRunPlan{}, err
		}
	}
	sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_AGENT="+resolvedName)
	if envLookup(sanitizedEnv, "CONFIGHUB_SESSION_ID") == "" {
		sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_SESSION_ID="+newAgentSessionID())
	}

	switch tool {
	case "claude":
		settings := filepath.Join(agentDir, "claude-settings.json")
		if _, err := os.Stat(settings); err != nil {
			return agentRunPlan{}, fmt.Errorf("agent run claude: missing %s (create it with 'cub agent require-approval APP --variant live --agent %s')", settings, resolvedName)
		}
		claudeBin, err := agentRunLookPath("claude")
		if err != nil {
			return agentRunPlan{}, fmt.Errorf("agent run claude: 'claude' not found on PATH")
		}
		cmdArgs := append([]string{"--settings", settings}, extra...)
		return agentRunPlan{
			Tool:       "claude",
			AgentName:  resolvedName,
			AgentDir:   agentDir,
			Binary:     claudeBin,
			Args:       cmdArgs,
			Env:        sanitizedEnv,
			UnsetKeys:  append([]string(nil), agentRunStripKeys...),
			ProfileRef: settings,
		}, nil

	case "codex":
		launcher := filepath.Join(agentDir, "run-codex")
		if !runnable(launcher) {
			return agentRunPlan{}, fmt.Errorf("agent run codex: missing executable %s (create it with 'cub agent require-approval APP --variant live --agent %s')", launcher, resolvedName)
		}
		return agentRunPlan{
			Tool:       "codex",
			AgentName:  resolvedName,
			AgentDir:   agentDir,
			Binary:     launcher,
			Args:       append([]string(nil), extra...),
			Env:        sanitizedEnv,
			UnsetKeys:  append([]string(nil), agentRunStripKeys...),
			ProfileRef: launcher,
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
	return "", "", fmt.Errorf("agent run: no scoped agent profile found for this folder; run '/confighub:staging' or 'cub agent require-approval APP --variant live --agent bot'")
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

func newAgentSessionID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("sess-%d", time.Now().UnixNano())
	}
	return "sess-" + hex.EncodeToString(b)
}
