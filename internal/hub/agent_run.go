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

	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const agentRunHelp = `cub agent claude | codex | agy | run: launch an AI coding agent inside a ConfigHub Space.

Usage:
  cub agent claude [--space SPACE] [--in SANDBOX] [--with STACK] [--story SLUG] [--from-repo DIR] [--test] [--dry-run] [-- <args...>]
  cub agent codex  [--space SPACE] [--in SANDBOX] [--with STACK] [--story SLUG] [--from-repo DIR] [--test] [--dry-run] [-- <args...>]
  cub agent agy    [--space SPACE] [--in SANDBOX] [--with STACK] [--story SLUG] [--from-repo DIR] [--test] [--dry-run] [-- <args...>]
  cub agent run <claude|codex|agy> [flags] [-- <args...>]

Sandboxes (--in):
  --in nono                 Wrap the agent in a local nono OS sandbox (nono run --allow-cwd -- ...)
  --in daytona[:SANDBOX]    Launch inside a Daytona sandbox (or DAYTONA_SANDBOX env var)
  --in coder[:WORKSPACE]    Launch inside a Coder workspace (or CODER_WORKSPACE env var)

Stacks (--with, or save durably with 'cub agent connect vercel stripe'):
  vercel, fly, cloudflare, heroku, stripe, supabase, openai, resend, flux, argocd, sveltos

Stories (--story, or 'cub agent story [list|<SLUG|1..36>]'):
  3-agents, rds-lock, prod-hold, share-env, sandbox, approval-gate, gitops-fleet, app-config

Works progressively across Zero Hub, Local Hub, and Cloud Hub with zero global IDE/agent edits:
  - Zero Hub (default): auto-binds a durable Space for .env/TOML/YAML/JSON memory + locks and arms
    session-scoped hooks (--settings for Claude, ephemeral CODEX_HOME for Codex).
  - Local Hub & Cloud Hub: auto-discovers this folder's scoped proposer profile (or use --agent NAME).
  - Strips inherited CUB_CONFIG, CUB_CONTEXT, CUB_TOKEN, VERCEL_TOKEN, FLY_API_TOKEN, and HEROKU_API_KEY.
  - Live production keys (sk_live_*, rk_live_*, pk_live_*) are refused with --test and automatically
    whenever --in or a payment/API --with stack is active (pass --allow-live to override).
`

var (
	errNoScopedProfile = errors.New("no scoped agent profile found")
	validSpaceSlugRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

type agentRunOptions struct {
	Tool         string
	AgentName    string
	Space        string
	AutoSpace    bool
	SandboxRaw   string
	WithStacks   []string
	Story        string
	FromRepo     string
	SkipHubProbe bool
	TestMode     bool
	AllowLive    bool
	DryRun       bool
	Extra        []string
	ShowHelp     bool
}

type agentRunPlan struct {
	Tool       string
	AgentName  string
	AgentDir   string
	WorkDir    string
	Space      string
	SpaceState string
	Sandbox    string
	Stacks     []string
	Locks      int
	Mode       string
	Binary     string
	Args       []string
	Env        []string
	UnsetKeys  []string
	ProfileRef string
	Warnings   []string
	Cleanup    func()
}

var (
	agentRunLookPath = exec.LookPath
	agentRunExec     = runAgentCommand
	agentRunSelfExe  = os.Executable
)

func runAgentCommand(bin string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return runAgentCommandInDir("", bin, args, env, stdin, stdout, stderr)
}

func runAgentCommandInDir(dir, bin string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.Command(bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func agentRunExecInDir(dir, bin string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if dir == "" {
		return agentRunExec(bin, args, env, stdin, stdout, stderr)
	}
	// If tests mocked agentRunExec, delegate to it while passing dir via PWD in env.
	if fmt.Sprintf("%p", agentRunExec) != fmt.Sprintf("%p", runAgentCommand) {
		return agentRunExec(bin, args, setEnvKey(env, "PWD", dir), stdin, stdout, stderr)
	}
	return runAgentCommandInDir(dir, bin, args, env, stdin, stdout, stderr)
}

// AgentRun implements `cub agent claude|codex|agy` and `cub agent run <claude|codex|agy>`.
func AgentRun(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	opts, err := parseAgentRunOptions(args)
	if err != nil {
		return err
	}
	if opts.ShowHelp {
		_, _ = io.WriteString(stdout, agentRunHelp)
		return nil
	}
	if opts.Story != "" {
		return runStoryExecute(agentStoryOptions{
			Action:   "run",
			Target:   opts.Story,
			FromRepo: opts.FromRepo,
			Space:    opts.Space,
			Sandbox:  opts.SandboxRaw,
			With:     opts.WithStacks,
			Tool:     opts.Tool,
			DryRun:   opts.DryRun,
			Extra:    opts.Extra,
		}, stdin, stdout, stderr)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	plan, err := buildAgentRunPlanWithOptions(opts, cwd, os.Environ())
	if err != nil {
		return err
	}
	if plan.Cleanup != nil {
		defer plan.Cleanup()
	}
	if opts.DryRun {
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
		if plan.Sandbox != "" {
			fmt.Fprintf(stdout, "sandbox: %s\n", plan.Sandbox)
		}
		if len(plan.Stacks) > 0 {
			fmt.Fprintf(stdout, "stacks:  %s\n", strings.Join(plan.Stacks, ", "))
		}
		if plan.Locks > 0 || plan.Space != "" {
			fmt.Fprintf(stdout, "locks:   %d\n", plan.Locks)
		}
		fmt.Fprintf(stdout, "profile: %s\n", plan.ProfileRef)
		fmt.Fprintf(stdout, "unset:   %s\n", strings.Join(plan.UnsetKeys, ", "))
		fmt.Fprintf(stdout, "command: %s\n", formatShellCommand(plan.Binary, plan.Args))
		for _, w := range plan.Warnings {
			fmt.Fprintf(stdout, "warning: %s\n", w)
		}
		return nil
	}
	if plan.Space != "" && stderr != nil {
		state := plan.SpaceState
		if state == "" {
			state = "local space · zero-hub"
		}
		var details []string
		if plan.Sandbox != "" {
			details = append(details, "sandbox "+plan.Sandbox)
		}
		if len(plan.Stacks) > 0 {
			details = append(details, "stacks "+strings.Join(plan.Stacks, ", "))
		}
		if strings.Contains(plan.Mode, "remote sandbox") {
			details = append(details, "Space env passed (hooks run when wired inside container)")
		} else if plan.Locks > 0 {
			details = append(details, fmt.Sprintf("%d lock(s) armed", plan.Locks))
		} else {
			details = append(details, "durable .env/TOML/YAML/JSON context attached")
		}
		fmt.Fprintf(stderr, "%s · space %q (%s) · %s\n", card.BadgeOn(card.UseColor(stderr)), plan.Space, state, strings.Join(details, " · "))
	}
	return agentRunExec(plan.Binary, plan.Args, plan.Env, stdin, stdout, stderr)
}

func parseAgentRunArgs(args []string) (tool, agentName, space string, testMode, dryRun bool, extra []string, showHelp bool, err error) {
	opts, err := parseAgentRunOptions(args)
	if err != nil {
		return "", "", "", false, false, nil, false, err
	}
	return opts.Tool, opts.AgentName, opts.Space, opts.TestMode, opts.DryRun, opts.Extra, opts.ShowHelp, nil
}

func parseAgentRunOptions(args []string) (agentRunOptions, error) {
	var opts agentRunOptions
	if len(args) == 0 {
		opts.ShowHelp = true
		return opts, nil
	}
	isAgentRunFlag := func(a string) bool {
		return a == "--agent" || strings.HasPrefix(a, "--agent=") ||
			a == "--space" || strings.HasPrefix(a, "--space=") ||
			a == "--in" || strings.HasPrefix(a, "--in=") ||
			a == "--with" || strings.HasPrefix(a, "--with=") ||
			a == "--story" || strings.HasPrefix(a, "--story=") ||
			a == "--from-repo" || strings.HasPrefix(a, "--from-repo=") ||
			a == "--auto-space" || a == "--allow-live" ||
			a == "--dry-run" || a == "--test" || a == "-h" || a == "--help"
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			opts.Extra = append(opts.Extra, args[i+1:]...)
			break
		}
		if opts.Tool != "" && !isAgentRunFlag(a) {
			// Pass any tool-specific flags (e.g. -p, exec, --model) directly through.
			opts.Extra = append(opts.Extra, args[i:]...)
			break
		}
		switch {
		case a == "-h" || a == "--help" || a == "help":
			opts.ShowHelp = true
			return opts, nil
		case a == "--dry-run":
			opts.DryRun = true
		case a == "--test":
			opts.TestMode = true
		case a == "--auto-space":
			opts.AutoSpace = true
		case a == "--allow-live":
			opts.AllowLive = true
		case a == "--agent":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent run: --agent requires a name")
			}
			i++
			opts.AgentName = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--agent="):
			opts.AgentName = strings.TrimSpace(strings.TrimPrefix(a, "--agent="))
			if opts.AgentName == "" {
				return opts, fmt.Errorf("agent run: --agent requires a name")
			}
		case a == "--space":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent run: --space requires a Space name")
			}
			i++
			opts.Space = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--space="):
			opts.Space = strings.TrimSpace(strings.TrimPrefix(a, "--space="))
			if opts.Space == "" {
				return opts, fmt.Errorf("agent run: --space requires a Space name")
			}
		case a == "--in":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent run: --in requires a sandbox (nono, daytona[:SANDBOX], or coder[:WORKSPACE])")
			}
			i++
			opts.SandboxRaw = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--in="):
			opts.SandboxRaw = strings.TrimSpace(strings.TrimPrefix(a, "--in="))
			if opts.SandboxRaw == "" {
				return opts, fmt.Errorf("agent run: --in requires a sandbox (nono, daytona[:SANDBOX], or coder[:WORKSPACE])")
			}
		case a == "--with":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent run: --with requires a stack name")
			}
			i++
			parsed, err := parseWithStacks(args[i])
			if err != nil {
				return opts, fmt.Errorf("agent run: %w", err)
			}
			opts.WithStacks = append(opts.WithStacks, parsed...)
		case strings.HasPrefix(a, "--with="):
			parsed, err := parseWithStacks(strings.TrimPrefix(a, "--with="))
			if err != nil {
				return opts, fmt.Errorf("agent run: %w", err)
			}
			opts.WithStacks = append(opts.WithStacks, parsed...)
		case a == "--story":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent run: --story requires a story slug or number (e.g. '3-agents')")
			}
			i++
			opts.Story = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--story="):
			opts.Story = strings.TrimSpace(strings.TrimPrefix(a, "--story="))
			if opts.Story == "" {
				return opts, fmt.Errorf("agent run: --story requires a story slug or number (e.g. '3-agents')")
			}
		case a == "--from-repo":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent run: --from-repo requires a directory path (e.g. '--from-repo .')")
			}
			i++
			opts.FromRepo = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--from-repo="):
			opts.FromRepo = strings.TrimSpace(strings.TrimPrefix(a, "--from-repo="))
			if opts.FromRepo == "" {
				return opts, fmt.Errorf("agent run: --from-repo requires a directory path (e.g. '--from-repo .')")
			}
		case opts.Tool == "" && (a == "claude" || a == "codex" || a == "agy" || a == "antigravity"):
			if a == "antigravity" {
				opts.Tool = "agy"
			} else {
				opts.Tool = a
			}
		case opts.Tool == "" && !strings.HasPrefix(a, "-"):
			return opts, fmt.Errorf("agent run: unsupported tool %q (use 'claude', 'codex', or 'agy')", a)
		default:
			return opts, fmt.Errorf("agent run: unknown flag %q (pass tool flags after '--')", a)
		}
	}
	if opts.Tool == "" {
		return opts, fmt.Errorf("agent run: specify 'claude', 'codex', or 'agy' (e.g. cub agent claude)")
	}
	if opts.Space != "" && !validSpaceSlugRe.MatchString(opts.Space) {
		return opts, fmt.Errorf("agent run: invalid --space %q (use letters, digits, '.', '_', or '-')", opts.Space)
	}
	return opts, nil
}

var agentRunStripKeys = []string{
	"CUB_CONFIG",
	"CUB_CONTEXT",
	"CUB_TOKEN",
	"VERCEL_TOKEN",
	"FLY_API_TOKEN",
	"HEROKU_API_KEY",
	"STRIPE_API_KEY",
	"STRIPE_SECRET_KEY",
	"STRIPE_WEBHOOK_SECRET",
}

func checkNoLiveKeys(env []string) error {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if hasLiveKeyPrefix(v) {
			return fmt.Errorf("agent run --test refused: live production credential detected in %s (unset it, use a test key, or pass --allow-live)", k)
		}
	}
	return nil
}

func hasLiveKeyPrefix(v string) bool {
	v = strings.TrimSpace(v)
	v = strings.Trim(v, `"'`)
	return strings.HasPrefix(v, "sk_live_") || strings.HasPrefix(v, "rk_live_") || strings.HasPrefix(v, "pk_live_") || strings.HasPrefix(v, "whsec_live_")
}

func checkNoLiveKeysInDir(cwd string, env []string) error {
	if err := checkNoLiveKeys(env); err != nil {
		return err
	}
	if cwd == "" {
		return nil
	}
	for _, fname := range []string{".env", ".env.local", ".env.production"} {
		data, err := os.ReadFile(filepath.Join(cwd, fname))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			if hasLiveKeyPrefix(v) {
				return fmt.Errorf("agent run --test refused: live production credential detected in %s (%s; unset it, use a test key, or pass --allow-live)", strings.TrimSpace(k), fname)
			}
		}
	}
	return nil
}

func lookPathOrDryRun(bin string, dryRun bool, warnings *[]string) (string, error) {
	p, err := agentRunLookPath(bin)
	if err == nil {
		return p, nil
	}
	if dryRun {
		*warnings = append(*warnings, fmt.Sprintf("%q not found on PATH (install before running live)", bin))
		return bin, nil
	}
	return "", err
}

func buildAgentRunPlan(tool, agentName, space, cwd string, baseEnv, extra []string, testMode, dryRun bool) (agentRunPlan, error) {
	return buildAgentRunPlanWithOptions(agentRunOptions{
		Tool:      tool,
		AgentName: agentName,
		Space:     space,
		TestMode:  testMode,
		DryRun:    dryRun,
		Extra:     extra,
	}, cwd, baseEnv)
}

func buildAgentRunPlanWithOptions(opts agentRunOptions, cwd string, baseEnv []string) (agentRunPlan, error) {
	tool := opts.Tool
	agentName := opts.AgentName
	space := opts.Space
	dryRun := opts.DryRun
	extra := opts.Extra

	var sbSpec sandboxSpec
	hasSandbox := false
	if opts.SandboxRaw != "" {
		var err error
		sbSpec, err = parseSandboxTarget(opts.SandboxRaw, baseEnv)
		if err != nil {
			return agentRunPlan{}, fmt.Errorf("agent run: %w", err)
		}
		hasSandbox = true
	}

	// Auto-resolve durable Space when called via `cub agent claude|codex|agy`
	// or when attaching a sandbox (--in) or stacks (--with).
	if space == "" && (opts.AutoSpace || hasSandbox || len(opts.WithStacks) > 0) {
		space = journal.DefaultSpaceName(cwd, baseEnv)
	}

	// Read Space connections + auto-detected repo stacks + active locks.
	var connectedStacks, detectedStacks []string
	var lockCount int
	if space != "" {
		if restore, err := journal.WithSpace(space); err == nil {
			proj := journal.Project(cwd)
			connectedStacks = journal.ListSpaceConnections(proj)
			lockCount = len(journal.ListLocks(proj))
			restore()
		}
	} else {
		proj := journal.Project(cwd)
		connectedStacks = journal.ListSpaceConnections(proj)
		lockCount = len(journal.ListLocks(proj))
	}
	detectedStacks = journal.DetectRepoStacks(cwd)
	allStacks := mergeUniqueSorted(connectedStacks, detectedStacks, opts.WithStacks)

	// Guard live production keys whenever --test is passed OR when launching
	// inside a sandbox (--in) or with a payment/API/deploy --with stack (unless --allow-live).
	needLiveGuard := opts.TestMode
	if !needLiveGuard && !opts.AllowLive {
		if hasSandbox {
			needLiveGuard = true
		} else {
			for _, st := range opts.WithStacks {
				if journal.IsLiveKeyRiskStack(st) {
					needLiveGuard = true
					break
				}
			}
		}
	}
	if needLiveGuard {
		if err := checkNoLiveKeysInDir(cwd, baseEnv); err != nil {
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

	sessionID := envLookup(sanitizedEnv, "CONFIGHUB_SESSION_ID")
	if sessionID == "" {
		sessionID = newAgentSessionID()
		sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_SESSION_ID="+sessionID)
	}
	sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_AGENT="+resolvedName)
	var spaceState string
	if space != "" {
		sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_SPACE="+space)
		if opts.SkipHubProbe {
			spaceState = "local space · zero-hub"
		} else {
			spaceState = probeHubSpaceState(space, baseEnv)
		}
	}
	if len(allStacks) > 0 {
		sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_STACKS="+strings.Join(allStacks, ","))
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

	var warnings []string

	// Remote sandboxes (daytona:<sandbox>, coder:<workspace>) execute the agent
	// binary inside the remote sandbox rather than using a host-local temp path.
	if hasSandbox && sbSpec.Remote {
		sbBin, err := lookPathOrDryRun(sbSpec.Binary, dryRun, &warnings)
		if err != nil {
			return agentRunPlan{}, fmt.Errorf("agent run: %s", missingSandboxError(sbSpec.Binary))
		}
		remoteEnv := map[string]string{
			"CONFIGHUB_AGENT":      resolvedName,
			"CONFIGHUB_SESSION_ID": sessionID,
		}
		if space != "" {
			remoteEnv["CONFIGHUB_SPACE"] = space
		}
		if len(allStacks) > 0 {
			remoteEnv["CONFIGHUB_STACKS"] = strings.Join(allStacks, ",")
		}
		wrappedArgs := wrapSandboxArgs(sbSpec, tool, extra, remoteEnv)
		warnings = append(warnings, fmt.Sprintf("remote sandbox %s executes %s inside the container — ensure 'cub agent setup' or .claude/settings.json is present in the container so pre-write hooks fire remotely", sbSpec.Display, tool))
		return agentRunPlan{
			Tool:       tool,
			AgentName:  resolvedName,
			AgentDir:   agentDir,
			Space:      space,
			SpaceState: spaceState,
			Sandbox:    sbSpec.Display,
			Stacks:     allStacks,
			Locks:      lockCount,
			Mode:       mode + " · remote sandbox",
			Binary:     sbBin,
			Args:       wrappedArgs,
			Env:        sanitizedEnv,
			UnsetKeys:  append([]string(nil), agentRunStripKeys...),
			ProfileRef: "remote sandbox (" + sbSpec.Display + ")",
			Warnings:   warnings,
		}, nil
	}

	var plan agentRunPlan
	switch tool {
	case "claude":
		claudeBin, err := lookPathOrDryRun("claude", dryRun, &warnings)
		if err != nil {
			return agentRunPlan{}, fmt.Errorf("agent run claude: 'claude' not found on PATH")
		}
		if !zeroHubMode {
			settings := filepath.Join(agentDir, "claude-settings.json")
			if _, err := os.Stat(settings); err != nil {
				return agentRunPlan{}, fmt.Errorf("agent run claude: missing %s (create it with 'cub agent require-approval APP --variant live --agent %s')", settings, resolvedName)
			}
			cmdArgs := append([]string{"--settings", settings}, extra...)
			plan = agentRunPlan{
				Tool:       "claude",
				AgentName:  resolvedName,
				AgentDir:   agentDir,
				Space:      space,
				SpaceState: spaceState,
				Stacks:     allStacks,
				Locks:      lockCount,
				Mode:       mode,
				Binary:     claudeBin,
				Args:       cmdArgs,
				Env:        sanitizedEnv,
				UnsetKeys:  append([]string(nil), agentRunStripKeys...),
				ProfileRef: settings,
			}
		} else {
			settingsPath, cleanup, err := prepareSessionClaudeSettings(selfBin, space, dryRun)
			if err != nil {
				return agentRunPlan{}, err
			}
			cmdArgs := append([]string{"--settings", settingsPath}, extra...)
			plan = agentRunPlan{
				Tool:       "claude",
				AgentName:  resolvedName,
				Space:      space,
				SpaceState: spaceState,
				Stacks:     allStacks,
				Locks:      lockCount,
				Mode:       mode,
				Binary:     claudeBin,
				Args:       cmdArgs,
				Env:        sanitizedEnv,
				UnsetKeys:  append([]string(nil), agentRunStripKeys...),
				ProfileRef: settingsPath,
				Cleanup:    cleanup,
			}
		}

	case "codex":
		if !zeroHubMode {
			launcher := filepath.Join(agentDir, "run-codex")
			if !runnable(launcher) {
				return agentRunPlan{}, fmt.Errorf("agent run codex: missing executable %s (create it with 'cub agent require-approval APP --variant live --agent %s')", launcher, resolvedName)
			}
			plan = agentRunPlan{
				Tool:       "codex",
				AgentName:  resolvedName,
				AgentDir:   agentDir,
				Space:      space,
				SpaceState: spaceState,
				Stacks:     allStacks,
				Locks:      lockCount,
				Mode:       mode,
				Binary:     launcher,
				Args:       append([]string(nil), extra...),
				Env:        sanitizedEnv,
				UnsetKeys:  append([]string(nil), agentRunStripKeys...),
				ProfileRef: launcher,
			}
		} else {
			codexBin, err := lookPathOrDryRun("codex", dryRun, &warnings)
			if err != nil {
				return agentRunPlan{}, fmt.Errorf("agent run codex: 'codex' not found on PATH")
			}
			codexHome, cleanup, err := prepareSessionCodexHome(selfBin, baseEnv, dryRun)
			if err != nil {
				return agentRunPlan{}, err
			}
			sanitizedEnv = stripEnvKeys(sanitizedEnv, "CODEX_HOME")
			sanitizedEnv = append(sanitizedEnv, "CODEX_HOME="+codexHome)
			plan = agentRunPlan{
				Tool:       "codex",
				AgentName:  resolvedName,
				Space:      space,
				SpaceState: spaceState,
				Stacks:     allStacks,
				Locks:      lockCount,
				Mode:       mode,
				Binary:     codexBin,
				Args:       append([]string(nil), extra...),
				Env:        sanitizedEnv,
				UnsetKeys:  append([]string(nil), agentRunStripKeys...),
				ProfileRef: filepath.Join(codexHome, "hooks.json"),
				Cleanup:    cleanup,
			}
		}

	case "agy":
		agyBin, err := lookPathOrDryRun("agy", dryRun, &warnings)
		if err != nil {
			return agentRunPlan{}, fmt.Errorf("agent run agy: 'agy' not found on PATH")
		}
		profileRef := "zero-hub (sanitized env)"
		if agentDir != "" {
			profileRef = agentDir
			sanitizedEnv = append(sanitizedEnv, "CUB_CONFIG="+agentDir, "CUB_CONTEXT="+resolvedName)
		}
		plan = agentRunPlan{
			Tool:       "agy",
			AgentName:  resolvedName,
			AgentDir:   agentDir,
			Space:      space,
			SpaceState: spaceState,
			Stacks:     allStacks,
			Locks:      lockCount,
			Mode:       mode,
			Binary:     agyBin,
			Args:       append([]string(nil), extra...),
			Env:        sanitizedEnv,
			UnsetKeys:  append([]string(nil), agentRunStripKeys...),
			ProfileRef: profileRef,
		}

	default:
		return agentRunPlan{}, fmt.Errorf("agent run: unsupported tool %q", tool)
	}

	if hasSandbox {
		sbBin, err := lookPathOrDryRun(sbSpec.Binary, dryRun, &warnings)
		if err != nil {
			if plan.Cleanup != nil {
				plan.Cleanup()
			}
			return agentRunPlan{}, fmt.Errorf("agent run: %s", missingSandboxError(sbSpec.Binary))
		}
		plan.Args = wrapSandboxArgs(sbSpec, plan.Binary, plan.Args, nil)
		plan.Binary = sbBin
		plan.Sandbox = sbSpec.Display
	}
	plan.Warnings = warnings
	return plan, nil
}

func prepareSessionClaudeSettings(selfBin, space string, dryRun bool) (string, func(), error) {
	if dryRun {
		return "<session-temp>/claude-settings.json", nil, nil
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
			"PreToolUse":       mkHook("^(Edit|Write|MultiEdit|NotebookEdit|Bash|mcp__.*)$"),
			"PostToolUse":      mkHook("^(Edit|Write|MultiEdit|NotebookEdit|Bash|Read|Grep|mcp__.*)$"),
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
			"PreToolUse":       mkHook("^(Bash|apply_patch|mcp__.*)$"),
			"PostToolUse":      mkHook("^(Bash|apply_patch|mcp__.*)$"),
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
	return "", "", fmt.Errorf("agent run: %w for this folder; run '/cub:staging' or 'cub agent require-approval APP --variant live --agent bot'", errNoScopedProfile)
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
