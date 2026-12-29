package hub

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const agentConnectHelp = `cub agent connect: attach deploy/API stacks durably to this ConfigHub Space.

Usage:
  cub agent connect [STACK...] [--space SPACE] [--dir DIR] [--list] [--clear]

Supported stacks:
  Deploy:  vercel, fly, cloudflare, heroku
  APIs:    stripe, supabase, openai, resend
  GitOps:  flux, argocd, sveltos

Examples:
  cub agent connect vercel stripe
  cub agent connect --list
  cub agent claude --in nono            # inherits connected + auto-detected stacks
  cub agent claude --in nono --with vercel
`

const agentSandboxHelp = `cub agent sandbox: run any command inside a sandbox attached to a ConfigHub Space.

Usage:
  cub agent sandbox <nono|daytona[:SANDBOX]|coder[:WORKSPACE]> [flags] -- <command...>

Flags:
  --space SPACE   ConfigHub Space to attach (defaults to active Space or repo name)
  --with STACK    Stack(s) to attach for this run (repeatable or comma-separated)
  --allow-live    Allow live production keys (sk_live_*/rk_live_*/pk_live_*)
  --dry-run       Print resolved Space, sandbox command, and stacks without running

Examples:
  cub agent sandbox nono -- npm test
  cub agent sandbox nono --with vercel,stripe -- npm run dev
  cub agent sandbox daytona:dev-box --space shop-staging -- pytest
  cub agent sandbox coder:agent-2 --space shop-staging -- go test ./...
`

type sandboxSpec struct {
	Kind    string // "nono", "daytona", "coder"
	Target  string // remote sandbox/workspace name (daytona/coder)
	Binary  string // CLI binary name on local PATH
	Display string // concise human label (e.g. "nono", "daytona:dev-box", "coder:agent-2")
	Remote  bool   // true when the inner command executes in a remote sandbox/workspace
}

func parseSandboxTarget(raw string, baseEnv []string) (sandboxSpec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return sandboxSpec{}, fmt.Errorf("sandbox target is empty (supported: nono, daytona[:SANDBOX], coder[:WORKSPACE])")
	}
	kind, target, hasColon := strings.Cut(raw, ":")
	kind = strings.ToLower(strings.TrimSpace(kind))
	target = strings.TrimSpace(target)
	switch kind {
	case "nono":
		if hasColon && target != "" {
			return sandboxSpec{}, fmt.Errorf("sandbox %q: nono does not take a target suffix (use '--in nono')", raw)
		}
		return sandboxSpec{
			Kind:    "nono",
			Binary:  "nono",
			Display: "nono",
			Remote:  false,
		}, nil
	case "daytona":
		if target == "" {
			target = envLookup(baseEnv, "DAYTONA_SANDBOX")
		}
		if target == "" {
			return sandboxSpec{}, fmt.Errorf("sandbox 'daytona' requires a sandbox name (use 'daytona:SANDBOX' or set DAYTONA_SANDBOX)")
		}
		return sandboxSpec{
			Kind:    "daytona",
			Target:  target,
			Binary:  "daytona",
			Display: "daytona:" + target,
			Remote:  true,
		}, nil
	case "coder":
		if target == "" {
			target = envLookup(baseEnv, "CODER_WORKSPACE")
		}
		if target == "" {
			return sandboxSpec{}, fmt.Errorf("sandbox 'coder' requires a workspace name (use 'coder:WORKSPACE' or set CODER_WORKSPACE)")
		}
		return sandboxSpec{
			Kind:    "coder",
			Target:  target,
			Binary:  "coder",
			Display: "coder:" + target,
			Remote:  true,
		}, nil
	default:
		return sandboxSpec{}, fmt.Errorf("unsupported sandbox %q (supported: nono, daytona[:SANDBOX], coder[:WORKSPACE])", raw)
	}
}

func wrapSandboxArgs(spec sandboxSpec, innerBin string, innerArgs []string, remoteEnv map[string]string) []string {
	switch spec.Kind {
	case "nono":
		out := make([]string, 0, 4+len(innerArgs))
		out = append(out, "run", "--allow-cwd", "--", innerBin)
		out = append(out, innerArgs...)
		return out
	case "daytona":
		out := []string{"exec", spec.Target, "--"}
		return appendRemoteInner(out, innerBin, innerArgs, remoteEnv)
	case "coder":
		out := []string{"ssh", spec.Target, "--"}
		return appendRemoteInner(out, innerBin, innerArgs, remoteEnv)
	default:
		return append([]string{innerBin}, innerArgs...)
	}
}

func appendRemoteInner(prefix []string, innerBin string, innerArgs []string, remoteEnv map[string]string) []string {
	if len(remoteEnv) > 0 {
		prefix = append(prefix, "env")
		keys := make([]string, 0, len(remoteEnv))
		for k, v := range remoteEnv {
			if strings.TrimSpace(v) != "" {
				keys = append(keys, k)
			}
		}
		// deterministic order
		for i := 0; i < len(keys); i++ {
			for j := i + 1; j < len(keys); j++ {
				if keys[j] < keys[i] {
					keys[i], keys[j] = keys[j], keys[i]
				}
			}
		}
		for _, k := range keys {
			prefix = append(prefix, k+"="+remoteEnv[k])
		}
	}
	prefix = append(prefix, innerBin)
	prefix = append(prefix, innerArgs...)
	return prefix
}

func parseWithStacks(raw string) ([]string, error) {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		canon, err := journal.NormalizeStack(part)
		if err != nil {
			return nil, err
		}
		out = append(out, canon)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("--with requires at least one stack (supported: %s)", strings.Join(journal.SupportedStacks(), ", "))
	}
	return out, nil
}

func mergeUniqueSorted(slices ...[]string) []string {
	seen := map[string]bool{}
	for _, sl := range slices {
		for _, item := range sl {
			item = strings.TrimSpace(item)
			if item != "" {
				seen[item] = true
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for item := range seen {
		out = append(out, item)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// AgentConnect implements `cub agent connect [STACK...] [--space SPACE] [--dir DIR] [--list] [--clear]`.
func AgentConnect(args []string, stdout io.Writer) error {
	var space, dir string
	var listOnly, clearAll bool
	var rawStacks []string

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help" || a == "help":
			_, _ = io.WriteString(stdout, agentConnectHelp)
			return nil
		case a == "--list":
			listOnly = true
		case a == "--clear":
			clearAll = true
		case a == "--space":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return fmt.Errorf("agent connect: --space requires a Space name")
			}
			i++
			space = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--space="):
			space = strings.TrimSpace(strings.TrimPrefix(a, "--space="))
			if space == "" {
				return fmt.Errorf("agent connect: --space requires a Space name")
			}
		case a == "--dir":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return fmt.Errorf("agent connect: --dir requires a directory path")
			}
			i++
			dir = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--dir="):
			dir = strings.TrimSpace(strings.TrimPrefix(a, "--dir="))
			if dir == "" {
				return fmt.Errorf("agent connect: --dir requires a directory path")
			}
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("agent connect: unknown flag %q (run 'cub agent connect --help')", a)
		default:
			for _, part := range strings.Split(a, ",") {
				if p := strings.TrimSpace(part); p != "" {
					rawStacks = append(rawStacks, p)
				}
			}
		}
	}

	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	if space == "" {
		space = journal.DefaultSpaceName(dir, os.Environ())
	}
	restore, err := journal.WithSpace(space)
	if err != nil {
		return err
	}
	defer restore()

	proj := journal.Project(dir)
	if clearAll {
		if err := journal.ClearSpaceConnections(proj); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Cleared connected stacks for space %q.\n", space)
		return nil
	}

	if len(rawStacks) > 0 && !listOnly {
		connected, err := journal.AddSpaceConnections(proj, rawStacks)
		if err != nil {
			return err
		}
		detected := journal.DetectRepoStacks(dir)
		locks := len(journal.ListLocks(proj))
		fmt.Fprintf(stdout, "Space:     %s\n", space)
		fmt.Fprintf(stdout, "Connected: %s\n", strings.Join(connected, ", "))
		if len(detected) > 0 {
			fmt.Fprintf(stdout, "Detected:  %s (from repo files/.env keys)\n", strings.Join(detected, ", "))
		}
		fmt.Fprintf(stdout, "Locks:     %d\n", locks)
		fmt.Fprintf(stdout, "Next:      cub agent claude --space %s   (or add --in nono | --in coder:WS | --in daytona:SB)\n", space)
		return nil
	}

	connected := journal.ListSpaceConnections(proj)
	detected := journal.DetectRepoStacks(dir)
	locks := len(journal.ListLocks(proj))
	fmt.Fprintf(stdout, "Space:     %s\n", space)
	if len(connected) > 0 {
		fmt.Fprintf(stdout, "Connected: %s\n", strings.Join(connected, ", "))
	} else {
		fmt.Fprintf(stdout, "Connected: (none — run 'cub agent connect vercel stripe')\n")
	}
	if len(detected) > 0 {
		fmt.Fprintf(stdout, "Detected:  %s (from repo files/.env keys)\n", strings.Join(detected, ", "))
	} else {
		fmt.Fprintf(stdout, "Detected:  (none)\n")
	}
	fmt.Fprintf(stdout, "Locks:     %d\n", locks)
	return nil
}

// AgentSandbox implements `cub agent sandbox <nono|daytona[:SANDBOX]|coder[:WORKSPACE]> [flags] -- <cmd...>`.
func AgentSandbox(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		_, _ = io.WriteString(stdout, agentSandboxHelp)
		return nil
	}
	var target, space string
	var withStacks []string
	var allowLive, dryRun bool
	var cmdArgs []string

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			cmdArgs = append(cmdArgs, args[i+1:]...)
			break
		}
		switch {
		case a == "-h" || a == "--help" || a == "help":
			_, _ = io.WriteString(stdout, agentSandboxHelp)
			return nil
		case a == "--dry-run":
			dryRun = true
		case a == "--allow-live":
			allowLive = true
		case a == "--space":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return fmt.Errorf("agent sandbox: --space requires a Space name")
			}
			i++
			space = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--space="):
			space = strings.TrimSpace(strings.TrimPrefix(a, "--space="))
			if space == "" {
				return fmt.Errorf("agent sandbox: --space requires a Space name")
			}
		case a == "--with":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return fmt.Errorf("agent sandbox: --with requires a stack name")
			}
			i++
			parsed, err := parseWithStacks(args[i])
			if err != nil {
				return fmt.Errorf("agent sandbox: %w", err)
			}
			withStacks = append(withStacks, parsed...)
		case strings.HasPrefix(a, "--with="):
			parsed, err := parseWithStacks(strings.TrimPrefix(a, "--with="))
			if err != nil {
				return fmt.Errorf("agent sandbox: %w", err)
			}
			withStacks = append(withStacks, parsed...)
		case target == "" && !strings.HasPrefix(a, "-"):
			target = a
		case target != "" && !strings.HasPrefix(a, "-"):
			cmdArgs = append(cmdArgs, args[i:]...)
			i = len(args)
		default:
			return fmt.Errorf("agent sandbox: unknown flag %q (pass command after '--')", a)
		}
	}

	if target == "" {
		return fmt.Errorf("agent sandbox: specify a sandbox ('nono', 'daytona:SANDBOX', or 'coder:WORKSPACE')")
	}
	if len(cmdArgs) == 0 {
		return fmt.Errorf("agent sandbox: specify a command after '--' (e.g. cub agent sandbox nono -- npm test)")
	}

	baseEnv := os.Environ()
	spec, err := parseSandboxTarget(target, baseEnv)
	if err != nil {
		return fmt.Errorf("agent sandbox: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if space == "" {
		space = journal.DefaultSpaceName(cwd, baseEnv)
	}
	restore, err := journal.WithSpace(space)
	if err != nil {
		return err
	}
	defer restore()

	if !allowLive {
		if err := checkNoLiveKeysInDir(cwd, baseEnv); err != nil {
			return fmt.Errorf("agent sandbox refused: %w (pass --allow-live to override)", err)
		}
	}

	proj := journal.Project(cwd)
	connected := journal.ListSpaceConnections(proj)
	detected := journal.DetectRepoStacks(cwd)
	allStacks := mergeUniqueSorted(connected, detected, withStacks)
	locks := len(journal.ListLocks(proj))

	var warnings []string
	sandboxBin, err := lookPathOrDryRun(spec.Binary, dryRun, &warnings)
	if err != nil {
		return fmt.Errorf("agent sandbox: %s", missingSandboxError(spec.Binary))
	}
	if spec.Kind == "nono" {
		warnings = append(warnings, "note: nono --allow-cwd still allows reading files inside the current folder (including .env) unless excluded")
	}

	sanitizedEnv := stripEnvKeys(baseEnv, agentRunStripKeys...)
	sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_SPACE="+space)
	if len(allStacks) > 0 {
		sanitizedEnv = append(sanitizedEnv, "CONFIGHUB_STACKS="+strings.Join(allStacks, ","))
	}

	var remoteEnv map[string]string
	if spec.Remote {
		remoteEnv = map[string]string{
			"CONFIGHUB_SPACE": space,
		}
		if len(allStacks) > 0 {
			remoteEnv["CONFIGHUB_STACKS"] = strings.Join(allStacks, ",")
		}
	}
	wrappedArgs := wrapSandboxArgs(spec, cmdArgs[0], cmdArgs[1:], remoteEnv)

	if dryRun {
		fmt.Fprintf(stdout, "space:   %s\n", space)
		fmt.Fprintf(stdout, "sandbox: %s\n", spec.Display)
		if len(allStacks) > 0 {
			fmt.Fprintf(stdout, "stacks:  %s\n", strings.Join(allStacks, ", "))
		}
		fmt.Fprintf(stdout, "locks:   %d\n", locks)
		fmt.Fprintf(stdout, "unset:   %s\n", strings.Join(agentRunStripKeys, ", "))
		fmt.Fprintf(stdout, "command: %s\n", formatShellCommand(sandboxBin, wrappedArgs))
		for _, w := range warnings {
			fmt.Fprintf(stdout, "warning: %s\n", w)
		}
		return nil
	}

	if stderr != nil {
		stackNote := ""
		if len(allStacks) > 0 {
			stackNote = " · stacks " + strings.Join(allStacks, ", ")
		}
		fmt.Fprintf(stderr, "%s · space %q · sandbox %s%s · %d lock(s) armed\n", card.BadgeOn(card.UseColor(stderr)), space, spec.Display, stackNote, locks)
	}
	return agentRunExec(sandboxBin, wrappedArgs, sanitizedEnv, stdin, stdout, stderr)
}

func missingSandboxError(bin string) string {
	switch bin {
	case "nono":
		return fmt.Sprintf("%q not found on PATH — install nono first (macOS: brew install nono-sh/tap/nono · Linux/Cargo: cargo install nono-cli · https://nono.sh); note that nono --allow-cwd still allows reading files in the current folder (including .env) unless excluded", bin)
	case "daytona":
		return fmt.Sprintf("%q not found on PATH — install the Daytona CLI first (https://www.daytona.io/docs)", bin)
	case "coder":
		return fmt.Sprintf("%q not found on PATH — install the Coder CLI first (https://coder.com/docs/install)", bin)
	default:
		return fmt.Sprintf("%q not found on PATH", bin)
	}
}
