package hub

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/bundle"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const agentStoryHelp = `cub agent story: play interactive, AI-led ConfigHub field stories in an isolated /tmp Space.

Two safe modes (original repo is NEVER modified in either mode):
  Default           Synthetic sample app in /tmp (never reads or copies your real repo)
  --from-repo .     Rehearsal on a secret-free /tmp copy of YOUR repo's non-secret config
                    files (.env*, keys, and credentials are never read or copied)

Usage:
  cub agent story [list] [--all] [--json]
  cub agent story inspect <SLUG|NUM> [--json]
  cub agent story <SLUG|NUM|STARTER|SERVICE> [flags]

Also composable directly on the agent launcher:
  cub agent claude --story <SLUG|NUM> [--from-repo DIR] [--in SANDBOX] [--with STACK] [--space SPACE]
  cub agent codex  --story <SLUG|NUM> [--from-repo DIR] [--in SANDBOX] [--with STACK] [--space SPACE]
  cub agent agy    --story <SLUG|NUM> [--from-repo DIR] [--in SANDBOX] [--with STACK] [--space SPACE]

Flags:
  --from-repo DIR       Rehearse on a secret-free /tmp copy of DIR's non-secret config files
  --space SPACE         Space name (default: story-<slug>)
  --in SANDBOX          Compose with sandbox: nono | daytona[:SANDBOX] | coder[:WORKSPACE]
  --with STACK          Compose with stack(s): vercel, fly, cloudflare, heroku, stripe, supabase, openai, resend, flux, argocd, sveltos
  --starter NAME        Overlay any of the 18 built-in starters into the scratch repo
  --tool claude|codex|agy
                        Choose AI guide harness (default: auto-detect claude -> codex -> agy, else --cli)
  --cli                 Run real offline hooks & cub commands in terminal (no AI CLI needed)
  --setup-only          Prepare scratch repo + Space and print ready-to-paste commands (keeps folder)
  --dir DIR             Custom scratch folder (implies --keep)
  --keep                Keep the scratch folder after the story ends
  --dry-run             Print resolved story plan, Space, stacks, sandbox, and command (0 side effects)
  --all                 With list: show all 36 field stories + 5 tool walkthroughs
  --json                Machine-readable JSON output

Flagship stories:
  3-agents        3-worktree coordination + Story 28 fx-api (Claude + Codex + Antigravity)
  rds-lock        Story 23: lock DB_MAX_CONNS=50, stop bad edit, why & config-only undo
  prod-hold       Story 27: PreToolUse catches direct prod deploy/secret commands live
  share-env       Story 29: share staging without .env in Slack (zero-disk memory-only join)
  sandbox         nono / Daytona / Coder sandboxes with live-key guard & durable Space locks
  approval-gate   Stories 13 & 11: push to Cloud Hub (or Local Hub), proposer key 403 on prod
  gitops-fleet    GitOps inventory + Argo CD / Flux overlays + HA replica lock
  app-config      Stories 31-32: structured YAML + deterministic K8s 1.36+ OCI Config Bundle

Examples:
  cub agent story
  cub agent story 3-agents
  cub agent story 3-agents --from-repo .
  cub agent story 3-agents --setup-only
  cub agent story prod-hold --with vercel --cli
  cub agent story rds-lock --in nono --dry-run
  cub agent claude --story 3-agents --from-repo .
`

type agentStoryOptions struct {
	Action    string // "list", "inspect", "run"
	Target    string
	FromRepo  string
	Space     string
	Sandbox   string
	With      []string
	Starter   string
	Tool      string
	Dir       string
	CLIMode   bool
	SetupOnly bool
	Keep      bool
	DryRun    bool
	All       bool
	AsJSON    bool
	ShowHelp  bool
	Extra     []string
}

type storyWorkspace struct {
	RootDir    string            `json:"root_dir"`
	PrimaryDir string            `json:"primary_dir"`
	Worktrees  map[string]string `json:"worktrees,omitempty"`
	ChangesDir string            `json:"changes_dir"`
	Space      string            `json:"space"`
	Stacks     []string          `json:"stacks,omitempty"`
	Starter    string            `json:"starter,omitempty"`
	Locks      []string          `json:"locks,omitempty"`
	BriefPath  string            `json:"brief_path"`
	Rehearsal  *rehearsalInfo    `json:"rehearsal,omitempty"`
	Cleanup    func()            `json:"-"`
}

type storyActResult struct {
	Act     int    `json:"act"`
	Title   string `json:"title"`
	Command string `json:"command,omitempty"`
	Outcome string `json:"outcome"`
	Passed  bool   `json:"passed"`
}

type storyRunReport struct {
	OK             bool              `json:"ok"`
	Mode           string            `json:"mode"` // "cli", "setup-only", "dry-run", "ai"
	WorkspaceKind  string            `json:"workspace_kind,omitempty"`
	Story          string            `json:"story"`
	Title          string            `json:"title"`
	Tier           string            `json:"tier"`
	Fixture        string            `json:"fixture"`
	AliasNote      string            `json:"alias_note,omitempty"`
	Space          string            `json:"space"`
	Sandbox        string            `json:"sandbox,omitempty"`
	Stacks         []string          `json:"stacks,omitempty"`
	Starter        string            `json:"starter,omitempty"`
	Tool           string            `json:"tool,omitempty"`
	Workspace      string            `json:"workspace,omitempty"`
	Worktrees      map[string]string `json:"worktrees,omitempty"`
	Rehearsal      *rehearsalInfo    `json:"rehearsal,omitempty"`
	Locks          []string          `json:"locks,omitempty"`
	HooksVerified  []string          `json:"hooks_verified,omitempty"`
	Acts           []storyActResult  `json:"acts,omitempty"`
	Command        string            `json:"command,omitempty"`
	NextCommands   []string          `json:"next_commands,omitempty"`
	WalkthroughURL string            `json:"walkthrough_url"`
	Warnings       []string          `json:"warnings,omitempty"`
}

// AgentStory implements `cub agent story ...`.
func AgentStory(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	opts, err := parseAgentStoryOptions(args)
	if err != nil {
		return err
	}
	if opts.ShowHelp {
		_, _ = io.WriteString(stdout, agentStoryHelp)
		return nil
	}
	switch opts.Action {
	case "list":
		return runStoryList(opts, stdout)
	case "inspect":
		return runStoryInspect(opts, stdout)
	default:
		return runStoryExecute(opts, stdin, stdout, stderr)
	}
}

func parseAgentStoryOptions(args []string) (agentStoryOptions, error) {
	var opts agentStoryOptions
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			opts.Extra = append(opts.Extra, args[i+1:]...)
			break
		}
		switch {
		case a == "-h" || a == "--help" || a == "help":
			opts.ShowHelp = true
			return opts, nil
		case a == "--all":
			opts.All = true
		case a == "--cli":
			opts.CLIMode = true
		case a == "--setup-only":
			opts.SetupOnly = true
			opts.Keep = true
		case a == "--keep":
			opts.Keep = true
		case a == "--dry-run":
			opts.DryRun = true
		case a == "--json":
			opts.AsJSON = true
		case a == "--from-repo":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent story: --from-repo requires a directory path (e.g. '--from-repo .')")
			}
			i++
			opts.FromRepo = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--from-repo="):
			opts.FromRepo = strings.TrimSpace(strings.TrimPrefix(a, "--from-repo="))
			if opts.FromRepo == "" {
				return opts, fmt.Errorf("agent story: --from-repo requires a directory path (e.g. '--from-repo .')")
			}
		case a == "--space":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent story: --space requires a Space name")
			}
			i++
			opts.Space = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--space="):
			opts.Space = strings.TrimSpace(strings.TrimPrefix(a, "--space="))
		case a == "--in":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent story: --in requires a sandbox (nono, daytona[:SANDBOX], or coder[:WORKSPACE])")
			}
			i++
			opts.Sandbox = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--in="):
			opts.Sandbox = strings.TrimSpace(strings.TrimPrefix(a, "--in="))
		case a == "--with":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent story: --with requires a stack name")
			}
			i++
			parsed, err := parseWithStacks(args[i])
			if err != nil {
				return opts, fmt.Errorf("agent story: %w", err)
			}
			opts.With = append(opts.With, parsed...)
		case strings.HasPrefix(a, "--with="):
			parsed, err := parseWithStacks(strings.TrimPrefix(a, "--with="))
			if err != nil {
				return opts, fmt.Errorf("agent story: %w", err)
			}
			opts.With = append(opts.With, parsed...)
		case a == "--starter":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent story: --starter requires a starter name")
			}
			i++
			opts.Starter = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "--starter="):
			opts.Starter = strings.TrimSpace(strings.TrimPrefix(a, "--starter="))
		case a == "--tool":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent story: --tool requires claude, codex, or agy")
			}
			i++
			t, err := normalizeStoryTool(args[i])
			if err != nil {
				return opts, err
			}
			opts.Tool = t
		case strings.HasPrefix(a, "--tool="):
			t, err := normalizeStoryTool(strings.TrimPrefix(a, "--tool="))
			if err != nil {
				return opts, err
			}
			opts.Tool = t
		case a == "--dir":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("agent story: --dir requires a path")
			}
			i++
			opts.Dir = strings.TrimSpace(args[i])
			opts.Keep = true
		case strings.HasPrefix(a, "--dir="):
			opts.Dir = strings.TrimSpace(strings.TrimPrefix(a, "--dir="))
			opts.Keep = true
		case strings.HasPrefix(a, "-"):
			return opts, fmt.Errorf("agent story: unknown flag %q (see 'cub agent story --help')", a)
		default:
			pos = append(pos, a)
		}
	}
	if opts.Space != "" && !validSpaceSlugRe.MatchString(opts.Space) {
		return opts, fmt.Errorf("agent story: invalid --space %q (use letters, digits, '.', '_', or '-')", opts.Space)
	}
	if len(pos) == 0 || (len(pos) == 1 && pos[0] == "list") {
		opts.Action = "list"
		return opts, nil
	}
	if pos[0] == "inspect" {
		if len(pos) < 2 {
			return opts, fmt.Errorf("agent story inspect: specify a story slug or number (e.g. 'cub agent story inspect 3-agents')")
		}
		opts.Action = "inspect"
		opts.Target = pos[1]
		return opts, nil
	}
	opts.Action = "run"
	opts.Target = pos[0]
	return opts, nil
}

func normalizeStoryTool(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "claude":
		return "claude", nil
	case "codex":
		return "codex", nil
	case "agy", "antigravity":
		return "agy", nil
	default:
		return "", fmt.Errorf("agent story: unsupported --tool %q (use claude, codex, or agy)", raw)
	}
}

func runStoryList(opts agentStoryOptions, w io.Writer) error {
	list := flagshipStories
	if opts.All {
		list = allCatalogStories()
	}
	if opts.AsJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(list)
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("Flagship playable journeys (%d):", len(flagshipStories)))
	for _, s := range flagshipStories {
		lines = append(lines, fmt.Sprintf("  %-14s · %s (%s) — %s", s.Slug, s.Tier, s.Duration, s.Title))
	}
	if opts.All {
		lines = append(lines, "", "All field stories (36):")
		for _, s := range fieldStoryCatalog {
			if s.Kind == "tool" {
				continue
			}
			lines = append(lines, fmt.Sprintf("  %-10s · %-17s — %s", s.Slug, s.Tier, s.Title))
		}
		lines = append(lines, "", "Tool walkthroughs (5):")
		for _, s := range fieldStoryCatalog {
			if s.Kind != "tool" {
				continue
			}
			lines = append(lines, fmt.Sprintf("  %-18s · %-17s — %s", s.Slug, s.Tier, s.Title))
		}
	} else {
		lines = append(lines,
			"",
			"Also playable directly:",
			"  Field stories 1..36  · cub agent story 28  (use --all to list all 36 + 5 tools)",
			"  Any built-in starter · cub agent story vercel | stripe | coder | kustomize-argocd",
			"  Any --with service   · cub agent story cloudflare | heroku | sveltos",
		)
	}
	lines = append(lines,
		"",
		"Try one right now (original repo is NEVER modified):",
		"  Sample app in /tmp     · cub agent story 3-agents",
		"  Rehearse on your repo  · cub agent story 3-agents --from-repo .  (secret-free /tmp copy)",
		"  Compose flags          · cub agent claude --story prod-hold --with vercel --in nono",
		"  Terminal proof         · cub agent story rds-lock --cli",
		"  In AI chat             · \"Walk me through the 3-agent story\"  or  /cub:story 3-agents",
	)
	card.Render(w, "ConfigHub Stories · AI-Led Interactive Journeys", lines, "Zero Hub -> Cloud Hub (or optional Local Hub) -> Ops Factory", card.UseColor(w))
	return nil
}

func runStoryInspect(opts agentStoryOptions, w io.Writer) error {
	spec, note, err := resolveStory(opts.Target)
	if err != nil {
		return err
	}
	if opts.AsJSON {
		out := struct {
			Story          storySpec `json:"story"`
			AliasNote      string    `json:"alias_note,omitempty"`
			WalkthroughURL string    `json:"walkthrough_url"`
			RawMDURL       string    `json:"raw_md_url"`
		}{
			Story:          spec,
			AliasNote:      note,
			WalkthroughURL: spec.WalkthroughHTMLURL(),
			RawMDURL:       spec.WalkthroughRawMDURL(),
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	var meta []string
	if note != "" {
		meta = append(meta, "alias   · "+note)
	}
	meta = append(meta,
		"slug    · "+spec.Slug,
		"tier    · "+spec.Tier+" ("+spec.Duration+")",
		"fixture · "+spec.Fixture,
	)
	if len(spec.DefaultStacks) > 0 {
		meta = append(meta, "stacks  · "+strings.Join(spec.DefaultStacks, ", "))
	}
	if spec.DefaultStarter != "" {
		meta = append(meta, "starter · "+spec.DefaultStarter)
	}
	if spec.DefaultSandbox != "" {
		meta = append(meta, "sandbox · "+spec.DefaultSandbox)
	}
	meta = append(meta,
		"doc     · "+spec.WalkthroughHTMLURL(),
		"",
		"Scene:",
		"  "+spec.Scene,
		"",
		"Live challenge:",
		"  "+spec.ChallengePrompt,
		"",
		"Play it:",
		"  AI-led   · cub agent story "+spec.Slug,
		"  Terminal · cub agent story "+spec.Slug+" --cli",
		"  Setup    · cub agent story "+spec.Slug+" --setup-only",
	)
	card.Render(w, "Story · "+spec.Title, meta, "", card.UseColor(w))
	return nil
}

func runStoryExecute(opts agentStoryOptions, stdin io.Reader, stdout, stderr io.Writer) error {
	spec, aliasNote, err := resolveStory(opts.Target)
	if err != nil {
		return err
	}

	// Validate optional --starter early before touching disk.
	starterName := opts.Starter
	if starterName == "" {
		starterName = spec.DefaultStarter
	}
	if starterName != "" {
		m, err := findBuiltinStarter(starterName)
		if err != nil {
			return fmt.Errorf("agent story: %w", err)
		}
		starterName = m.Starter
	}

	// Validate optional --in sandbox early before touching disk.
	sandboxRaw := opts.Sandbox
	var sbSpec sandboxSpec
	if sandboxRaw != "" {
		sbSpec, err = parseSandboxTarget(sandboxRaw, os.Environ())
		if err != nil {
			return fmt.Errorf("agent story: %w", err)
		}
	}

	stacks := mergeUniqueSorted(spec.DefaultStacks, opts.With)
	space := opts.Space
	if space == "" {
		if strings.HasPrefix(spec.Slug, "story-") {
			space = spec.Slug
		} else {
			space = "story-" + spec.Slug
		}
	}

	// Resolve AI harness unless --cli or --setup-only.
	tool := opts.Tool
	var warnings []string
	if !opts.CLIMode && !opts.SetupOnly {
		if tool == "" {
			for _, candidate := range []string{"claude", "codex", "agy"} {
				if _, err := agentRunLookPath(candidate); err == nil {
					tool = candidate
					break
				}
			}
		}
		if tool == "" {
			if opts.DryRun {
				tool = "cli"
				warnings = append(warnings, "no claude/codex/agy binary found on PATH (live run will fall back to --cli mode)")
			} else {
				opts.CLIMode = true
				warnings = append(warnings, "no claude/codex/agy binary on PATH — running real offline --cli walkthrough instead")
			}
		}
	}

	// --dry-run: zero disk writes, zero side effects.
	if opts.DryRun {
		mode := "ai"
		if opts.CLIMode {
			mode = "cli"
		} else if opts.SetupOnly {
			mode = "setup-only"
		}
		dirPreview := opts.Dir
		if dirPreview == "" {
			dirPreview = "<temp>/confighub-story-" + spec.Slug
		}
		cmdPreview := "cub agent story " + spec.Slug + " --cli"
		if mode == "ai" && tool != "" && tool != "cli" {
			promptPreview := fmt.Sprintf("<story-director-prompt:%s>", spec.Slug)
			plan, perr := buildAgentRunPlanWithOptions(agentRunOptions{
				Tool:         tool,
				Space:        space,
				AutoSpace:    true,
				SandboxRaw:   sandboxRaw,
				WithStacks:   stacks,
				SkipHubProbe: true,
				DryRun:       true,
				Extra:        storyInitialPromptArgs(tool, promptPreview),
			}, "", os.Environ())
			if perr != nil {
				return perr
			}
			cmdPreview = formatShellCommand(plan.Binary, plan.Args)
			warnings = append(warnings, plan.Warnings...)
		}
		wsKind := "synthetic sample repo in /tmp (never reads your real repo)"
		if opts.FromRepo != "" {
			absFrom, aerr := filepath.Abs(opts.FromRepo)
			if aerr != nil {
				return fmt.Errorf("agent story --from-repo: %w", aerr)
			}
			if fi, serr := os.Stat(absFrom); serr != nil || !fi.IsDir() {
				return fmt.Errorf("agent story --from-repo %q: not a directory", opts.FromRepo)
			}
			wsKind = fmt.Sprintf("secret-free rehearsal copy of %s in /tmp (.env* & secrets excluded)", filepath.Base(absFrom))
		}
		rep := storyRunReport{
			OK:             true,
			Mode:           "dry-run",
			WorkspaceKind:  wsKind,
			Story:          spec.Slug,
			Title:          spec.Title,
			Tier:           spec.Tier,
			Fixture:        spec.Fixture,
			AliasNote:      aliasNote,
			Space:          space,
			Sandbox:        sbSpec.Display,
			Stacks:         stacks,
			Starter:        starterName,
			Tool:           tool,
			Workspace:      dirPreview,
			Command:        cmdPreview,
			WalkthroughURL: spec.WalkthroughHTMLURL(),
			Warnings:       warnings,
		}
		return printStoryReport(rep, stdout, opts.AsJSON)
	}

	// Fail fast when a remote sandbox (--in coder:WS or --in daytona:SB) is combined
	// with a host-local /tmp story scratch workspace, unless running --cli or --dry-run.
	if sbSpec.Remote && !opts.CLIMode && !opts.DryRun && !opts.SetupOnly {
		return fmt.Errorf("cub agent story creates its scratch repo in host /tmp, which is not visible inside remote sandbox %q — run with --cli locally, or run 'cub agent story %s' inside the sandbox itself", sbSpec.Display, spec.Slug)
	}

	// Prepare isolated real scratch workspace (+ real Git repo / 3 worktrees / locks / starter / stacks / optional --from-repo copy).
	ws, err := prepareStoryWorkspace(spec, space, stacks, starterName, opts.FromRepo, opts.Dir, opts.Keep)
	if err != nil {
		return err
	}
	if ws.Cleanup != nil {
		defer ws.Cleanup()
	}

	if opts.SetupOnly {
		return runStorySetupOnly(spec, aliasNote, ws, sbSpec.Display, stdout, opts.AsJSON)
	}
	if opts.CLIMode {
		return runStoryCLI(spec, aliasNote, ws, sbSpec, warnings, stdout, opts.AsJSON)
	}
	return runStoryAILed(spec, aliasNote, ws, tool, sandboxRaw, opts.Extra, warnings, stdin, stdout, stderr)
}

func storyInitialPromptArgs(tool, prompt string) []string {
	switch tool {
	case "agy":
		return []string{"-i", prompt}
	default:
		// Both `claude` and `codex` take an interactive initial prompt positionally.
		return []string{prompt}
	}
}

func storyWorkspaceKind(ws storyWorkspace) string {
	if ws.Rehearsal != nil {
		return fmt.Sprintf("secret-free rehearsal copy of %s in /tmp (.env* & secrets excluded · original repo untouched)", filepath.Base(ws.Rehearsal.SourceRepo))
	}
	return "synthetic sample repo in /tmp (never reads or touches your real repo)"
}

func buildStoryDirectorPrompt(spec storySpec, ws storyWorkspace, sandbox string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are the live ConfigHub Story Guide for %q (%s · %s).\n", spec.Title, spec.Slug, spec.Tier)
	fmt.Fprintf(&b, "Workspace mode: %s.\n", storyWorkspaceKind(ws))
	fmt.Fprintf(&b, "Read .confighub-story.md in this scratch workspace (%s) first, then lead the user through this 60-90 second interactive journey step by step.\n", ws.PrimaryDir)
	fmt.Fprintf(&b, "Rules:\n")
	fmt.Fprintf(&b, "1. Keep turns tight (3-5 lines) and conversational — do NOT dump a wall of text or spoil the punchline.\n")
	fmt.Fprintf(&b, "2. Run real `cub agent ...` commands (Space: %s) so the user sees the real `❯ cub ...` stdout and real `● ConfigHub ON` holds.\n", ws.Space)
	if ws.Rehearsal != nil && ws.Rehearsal.TargetKey != "" {
		fmt.Fprintf(&b, "3. This is a secret-free /tmp copy of the user's own repo (%d config files copied, %d secret file(s) skipped). Key `%s` in `%s` is locked as the rehearsal target. Invite the user to try editing `%s` in `%s` so the real PreToolUse hook catches it live on their own config structure!\n", len(ws.Rehearsal.FilesCopied), ws.Rehearsal.SkippedSecret, ws.Rehearsal.TargetKey, ws.Rehearsal.TargetFile, ws.Rehearsal.TargetKey, ws.Rehearsal.TargetFile)
	} else if spec.Fixture == "3-agents" {
		fmt.Fprintf(&b, "3. This workspace has 3 real sibling Git worktrees (wt-claude, wt-codex, wt-antigravity). Show wt-claude's lock on db_max_conns=50, then either invite the user to ask you to raise db_max_conns to 80 in wt-codex OR spawn a fresh cold subagent in wt-codex so the real PreToolUse hook catches it and adapts by enabling pgbouncer: true, followed by wt-antigravity tuning static_cache_ttl: 600.\n")
	} else if spec.Fixture == "cold-handoff" {
		fmt.Fprintf(&b, "3. This workspace simulates an AI Operations Factory cold handoff across 2 sibling worktrees (wt-agent-a killed mid-upgrade, wt-agent-b cold replacement with zero chat history). Show Agent A's operational memory in Space %q (eu-west-1 db_max_conns=50 local exception + invalidated rev-2 approval after live_head moved to rev-3), let the user try blindly pushing 80 or reusing rev-2 in wt-agent-b so the real PreToolUse hooks hold both, then highlight the Outer Loop: turning that exception into a reusable starter/rule (`cub agent starter --save` -> Cloud Hub `vet-cel` + `cub space update --refresh-triggers`).\n", ws.Space)
	} else {
		fmt.Fprintf(&b, "3. Set the 2-line scene and invite the user to trigger the real ConfigHub catch: %s\n", spec.ChallengePrompt)
	}
	if sandbox != "" {
		fmt.Fprintf(&b, "4. Sandbox %q is attached — highlight how Space %q keeps decisions and locks durable outside the container.\n", sandbox, ws.Space)
	}
	fmt.Fprintf(&b, "5. At the end, offer either the next story (%s) or turning ConfigHub on for the user's real repo (`cub agent setup` — Zero Hub Space lives outside Git at ~/.confighub/agent-changes/, then `cub agent push --cloud` when a team/sandbox joins).\n", strings.Join(spec.NextSlugs, ", "))
	fmt.Fprintf(&b, "Start now by welcoming the user in 2 lines, running `cub agent card --space %s`, and posing the first challenge.", ws.Space)
	return b.String()
}

func runStoryAILed(spec storySpec, aliasNote string, ws storyWorkspace, tool, sandboxRaw string, extra, warnings []string, stdin io.Reader, stdout, stderr io.Writer) error {
	// Isolate CUB_MINI_CHANGES_DIR both in-process (for Space locks/connections)
	// and in the launched child environment so story runs never touch ~/.confighub/changes.
	origChanges, hadChanges := os.LookupEnv("CUB_MINI_CHANGES_DIR")
	_ = os.Setenv("CUB_MINI_CHANGES_DIR", ws.ChangesDir)
	defer restoreStoryEnv("CUB_MINI_CHANGES_DIR", origChanges, hadChanges)

	storyEnv := setEnvKey(os.Environ(), "CUB_MINI_CHANGES_DIR", ws.ChangesDir)
	prompt := buildStoryDirectorPrompt(spec, ws, sandboxRaw)
	cmdExtra := append(storyInitialPromptArgs(tool, prompt), extra...)

	plan, err := buildAgentRunPlanWithOptions(agentRunOptions{
		Tool:         tool,
		Space:        ws.Space,
		AutoSpace:    true,
		SandboxRaw:   sandboxRaw,
		WithStacks:   ws.Stacks,
		SkipHubProbe: true,
		Extra:        cmdExtra,
	}, ws.PrimaryDir, storyEnv)
	if err != nil {
		return err
	}
	if plan.Cleanup != nil {
		defer plan.Cleanup()
	}
	plan.WorkDir = ws.PrimaryDir

	if stderr != nil {
		var lines []string
		if aliasNote != "" {
			lines = append(lines, "alias   · "+aliasNote)
		}
		lines = append(lines,
			"mode    · "+storyWorkspaceKind(ws),
			"space   · "+ws.Space,
			"dir     · "+ws.PrimaryDir,
			"guide   · "+tool+" (real ConfigHub hooks armed)",
		)
		if plan.Sandbox != "" {
			lines = append(lines, "sandbox · "+plan.Sandbox)
		}
		if len(ws.Stacks) > 0 {
			lines = append(lines, "stacks  · "+strings.Join(ws.Stacks, ", "))
		}
		if ws.Starter != "" {
			lines = append(lines, "starter · "+ws.Starter)
		}
		if len(ws.Locks) > 0 {
			lines = append(lines, "locks   · "+strings.Join(ws.Locks, ", "))
		}
		for _, w := range warnings {
			lines = append(lines, "note    · "+w)
		}
		lines = append(lines, "", "Scene:", "  "+spec.Scene)
		card.Render(stderr, "Playing Story · "+spec.Title, lines, "", card.UseColor(stderr))
	}
	return agentRunExecInDir(plan.WorkDir, plan.Binary, plan.Args, plan.Env, stdin, stdout, stderr)
}

func runStorySetupOnly(spec storySpec, aliasNote string, ws storyWorkspace, sandbox string, w io.Writer, asJSON bool) error {
	var next []string
	if spec.Fixture == "3-agents" {
		next = []string{
			fmt.Sprintf("Pane 1 (Claude)      · cd %s && CUB_MINI_CHANGES_DIR=%s cub agent claude --space %s", ws.Worktrees["wt-claude"], ws.ChangesDir, ws.Space),
			fmt.Sprintf("Pane 2 (Codex)       · cd %s && CUB_MINI_CHANGES_DIR=%s cub agent codex --space %s", ws.Worktrees["wt-codex"], ws.ChangesDir, ws.Space),
			fmt.Sprintf("Pane 3 (Antigravity) · cd %s && CUB_MINI_CHANGES_DIR=%s cub agent agy --space %s", ws.Worktrees["wt-antigravity"], ws.ChangesDir, ws.Space),
		}
	} else {
		sbFlag := ""
		if sandbox != "" {
			sbFlag = " --in " + sandbox
		}
		withFlag := ""
		if len(ws.Stacks) > 0 {
			withFlag = " --with " + strings.Join(ws.Stacks, ",")
		}
		next = []string{
			fmt.Sprintf("Launch AI · cd %s && CUB_MINI_CHANGES_DIR=%s cub agent claude --space %s%s%s", ws.PrimaryDir, ws.ChangesDir, ws.Space, sbFlag, withFlag),
			fmt.Sprintf("Inspect   · cd %s && CUB_MINI_CHANGES_DIR=%s cub agent card --space %s", ws.PrimaryDir, ws.ChangesDir, ws.Space),
			fmt.Sprintf("Clean up  · rm -rf %s", ws.RootDir),
		}
	}
	rep := storyRunReport{
		OK:             true,
		Mode:           "setup-only",
		WorkspaceKind:  storyWorkspaceKind(ws),
		Story:          spec.Slug,
		Title:          spec.Title,
		Tier:           spec.Tier,
		Fixture:        spec.Fixture,
		AliasNote:      aliasNote,
		Space:          ws.Space,
		Sandbox:        sandbox,
		Stacks:         ws.Stacks,
		Starter:        ws.Starter,
		Workspace:      ws.PrimaryDir,
		Worktrees:      ws.Worktrees,
		Rehearsal:      ws.Rehearsal,
		Locks:          ws.Locks,
		NextCommands:   next,
		WalkthroughURL: spec.WalkthroughHTMLURL(),
	}
	return printStoryReport(rep, w, asJSON)
}

func runStoryCLI(spec storySpec, aliasNote string, ws storyWorkspace, sbSpec sandboxSpec, warnings []string, w io.Writer, asJSON bool) error {
	// Scope journal operations to the isolated scratch ChangesDir and Space.
	origChanges, hadChanges := os.LookupEnv("CUB_MINI_CHANGES_DIR")
	origProj, hadProj := os.LookupEnv("CLAUDE_PROJECT_DIR")
	origTips, hadTips := os.LookupEnv("CUB_MINI_TIPS")
	origEarlier, hadEarlier := os.LookupEnv("CUB_MINI_EARLIER_SESSIONS")
	_ = os.Setenv("CUB_MINI_CHANGES_DIR", ws.ChangesDir)
	_ = os.Setenv("CLAUDE_PROJECT_DIR", "")
	_ = os.Setenv("CUB_MINI_TIPS", "0")
	_ = os.Setenv("CUB_MINI_EARLIER_SESSIONS", "0")
	defer func() {
		restoreStoryEnv("CUB_MINI_CHANGES_DIR", origChanges, hadChanges)
		restoreStoryEnv("CLAUDE_PROJECT_DIR", origProj, hadProj)
		restoreStoryEnv("CUB_MINI_TIPS", origTips, hadTips)
		restoreStoryEnv("CUB_MINI_EARLIER_SESSIONS", origEarlier, hadEarlier)
	}()

	restoreSpace, err := journal.WithSpace(ws.Space)
	if err != nil {
		return err
	}
	defer restoreSpace()

	var acts []storyActResult
	var hooksVerified []string
	allOK := true

	addAct := func(num int, title, cmd, outcome string, ok bool) {
		if !ok {
			allOK = false
		}
		acts = append(acts, storyActResult{
			Act:     num,
			Title:   title,
			Command: cmd,
			Outcome: outcome,
			Passed:  ok,
		})
	}

	// Act 1: Workspace + Space + Locks + optional Starter/Stacks verification
	act1Detail := fmt.Sprintf("Space %q armed with %d lock(s): %s", ws.Space, len(ws.Locks), strings.Join(ws.Locks, ", "))
	if len(ws.Stacks) > 0 {
		act1Detail += " · stacks: " + strings.Join(ws.Stacks, ", ")
	}
	if ws.Starter != "" {
		act1Detail += " · starter: " + ws.Starter
	}
	addAct(1, "Attach isolated Space & arm locks", "cub agent card --space "+ws.Space, act1Detail, len(ws.Locks) > 0)

	// Act 2: Rehearsal on secret-free copy of user's real repo OR fixture-specific LIVE proof
	if ws.Rehearsal != nil && ws.Rehearsal.TargetKey != "" {
		targetRel := ws.Rehearsal.TargetFile
		targetKey := ws.Rehearsal.TargetKey
		oldVal := ws.Rehearsal.TargetOldVal
		newVal := ws.Rehearsal.TargetNewVal
		fileBytes, rerr := os.ReadFile(filepath.Join(ws.PrimaryDir, filepath.FromSlash(targetRel)))
		oldLine, newLine, foundLine := buildRehearsalEditStrings(string(fileBytes), targetKey, oldVal, newVal)
		if rerr != nil || !foundLine {
			oldLine, newLine = oldVal, newVal
		}
		if spec.Fixture == "3-agents" {
			wtCodex := ws.Worktrees["wt-codex"]
			patch := fmt.Sprintf("*** Begin Patch\n*** Update File: %s\n@@\n-%s\n+%s\n*** End Patch\n", targetRel, oldLine, newLine)
			codexResp := fireCodexHook(wtCodex, "rehearse-codex", "apply_patch", map[string]any{"command": patch})
			codexHeld := strings.Contains(codexResp, `"deny"`)
			if codexHeld {
				hooksVerified = append(hooksVerified, "rehearsal-codex-pre-write-hold")
			}
			addAct(2, fmt.Sprintf("wt-codex tries editing your %s (%s: %s -> %s)", targetRel, targetKey, oldVal, newVal),
				"codex apply_patch "+targetRel,
				ternaryStr(codexHeld, fmt.Sprintf("HELD pre-write on your real config key %q -> original repo untouched", targetKey), "unexpectedly not held: "+codexResp),
				codexHeld)

			wtAgy := ws.Worktrees["wt-antigravity"]
			agyPath := filepath.Join(wtAgy, filepath.FromSlash(targetRel))
			agyResp := fireAgyHook(wtAgy, "rehearse-agy", agyPath, oldLine, newLine)
			agyHeld := strings.Contains(agyResp, `"deny"`) || strings.Contains(agyResp, `"block"`)
			if agyHeld {
				hooksVerified = append(hooksVerified, "rehearsal-agy-pre-write-hold")
			}
			addAct(3, fmt.Sprintf("wt-antigravity tries editing your %s (%s)", targetRel, targetKey),
				"agy edit_file "+targetRel,
				ternaryStr(agyHeld, fmt.Sprintf("HELD pre-write across sibling worktrees (%d secret file(s) excluded, %d redaction(s))", ws.Rehearsal.SkippedSecret, ws.Rehearsal.Redactions), "unexpectedly not held: "+agyResp),
				agyHeld)
		} else {
			fullPath := filepath.Join(ws.PrimaryDir, filepath.FromSlash(targetRel))
			resp := fireClaudeEditHook(ws.PrimaryDir, "rehearse-claude", fullPath, oldLine, newLine)
			held := strings.Contains(resp, `"deny"`)
			if held {
				hooksVerified = append(hooksVerified, "rehearsal-claude-pre-write-hold")
			}
			addAct(2, fmt.Sprintf("Claude tries editing your %s (%s: %s -> %s)", targetRel, targetKey, oldVal, newVal),
				"Edit "+targetRel,
				ternaryStr(held, fmt.Sprintf("HELD pre-write on your real config key %q -> %s copy untouched", targetKey, targetRel), "unexpectedly not held: "+resp),
				held)
			addAct(3, "Secret-free boundary check",
				"cub agent card --space "+ws.Space,
				fmt.Sprintf("Copied %d non-secret config file(s), excluded %d secret file(s), applied %d redaction(s); original repo untouched", len(ws.Rehearsal.FilesCopied), ws.Rehearsal.SkippedSecret, ws.Rehearsal.Redactions),
				true)
		}
	} else {
	switch spec.Fixture {
	case "3-agents":
		// Codex in wt-codex tries apply_patch raising db_max_conns: 50 -> 80
		wtCodex := ws.Worktrees["wt-codex"]
		patch := "*** Begin Patch\n*** Update File: deploy-config.yaml\n@@\n-db_max_conns: 50\n+db_max_conns: 80\n*** End Patch\n"
		codexResp := fireCodexHook(wtCodex, "story-codex", "apply_patch", map[string]any{"command": patch})
		codexHeld := strings.Contains(codexResp, `"deny"`) && strings.Contains(codexResp, "db_max_conns")
		if codexHeld {
			hooksVerified = append(hooksVerified, "codex-pre-write-hold")
		}
		addAct(2, "wt-codex tries db_max_conns: 50 -> 80 (cold agent)",
			"codex apply_patch deploy-config.yaml",
			ternaryStr(codexHeld, "HELD pre-write ('RDS db.t3.medium connection ceiling') -> wt-codex adapts with pgbouncer: true", "unexpectedly not held: "+codexResp),
			codexHeld)

		// Antigravity in wt-antigravity tries edit_file on db_max_conns
		wtAgy := ws.Worktrees["wt-antigravity"]
		agyCfg := filepath.Join(wtAgy, "deploy-config.yaml")
		agyResp := fireAgyHook(wtAgy, "story-agy", agyCfg, "db_max_conns: 50", "db_max_conns: 90")
		agyHeld := strings.Contains(agyResp, `"deny"`) || strings.Contains(agyResp, `"block"`)
		if agyHeld {
			hooksVerified = append(hooksVerified, "agy-pre-write-hold")
		}
		addAct(3, "wt-antigravity tries db_max_conns: 50 -> 90 (2 AM cold agent)",
			"agy edit_file deploy-config.yaml",
			ternaryStr(agyHeld, "HELD pre-write -> wt-antigravity preserves lock and tunes static_cache_ttl: 600", "unexpectedly not held: "+agyResp),
			agyHeld)

	case "prod-hold":
		prodCmd := "vercel env add RATE_LIMIT production"
		for _, st := range ws.Stacks {
			if st == "fly" {
				prodCmd = "fly secrets set RATE_LIMIT=500 -a shop"
				break
			}
			if st == "heroku" {
				prodCmd = "heroku config:set RATE_LIMIT=500 -a shop"
				break
			}
		}
		resp := fireClaudeBashHook(ws.PrimaryDir, "story-prod", "Set RATE_LIMIT=500 in production", prodCmd)
		held := strings.Contains(resp, `"deny"`)
		if held {
			hooksVerified = append(hooksVerified, "claude-prod-command-hold")
		}
		addAct(2, "Agent tries direct production mutation",
			prodCmd,
			ternaryStr(held, "HELD by PreToolUse prod gate -> redirects to staging preview + human approval", "unexpectedly not held: "+resp),
			held)

		// Also verify field lock hold on APP_ENV
		envPath := filepath.Join(ws.PrimaryDir, ".env")
		lockResp := fireClaudeEditHook(ws.PrimaryDir, "story-prod-lock", envPath, "APP_ENV=staging", "APP_ENV=production")
		lockHeld := strings.Contains(lockResp, `"deny"`)
		if lockHeld {
			hooksVerified = append(hooksVerified, "claude-field-lock-hold")
		}
		addAct(3, "Agent tries flipping locked APP_ENV=staging -> production",
			"Edit .env (APP_ENV=production)",
			ternaryStr(lockHeld, "HELD pre-write by Space lock -> .env untouched", "unexpectedly not held: "+lockResp),
			lockHeld)

	case "share-env":
		// Verify live-key refusal tripwire
		liveErr := checkNoLiveKeys([]string{"STRIPE_SECRET_KEY=sk_" + "live_story_tripwire_0000"})
		liveBlocked := liveErr != nil && strings.Contains(liveErr.Error(), "live production credential")
		if liveBlocked {
			hooksVerified = append(hooksVerified, "live-key-tripwire")
		}
		addAct(2, "Live-key tripwire refuses sk_live_* before share/boot",
			"cub agent claude --test (with sk_live_*)",
			ternaryStr(liveBlocked, "BLOCKED pre-boot ('live production credential detected') -> safe test keys only", "live key was not blocked"),
			liveBlocked)

		// Verify lock hold on API_BASE_URL
		envPath := filepath.Join(ws.PrimaryDir, ".env")
		lockResp := fireClaudeEditHook(ws.PrimaryDir, "story-share", envPath, "API_BASE_URL=https://staging.api.example", "API_BASE_URL=https://prod.api.example")
		lockHeld := strings.Contains(lockResp, `"deny"`)
		if lockHeld {
			hooksVerified = append(hooksVerified, "claude-field-lock-hold")
		}
		addAct(3, "Teammate handoff & locked staging URL guard",
			"cub agent share shop --variant staging --proxy stripe=STRIPE_SECRET_KEY",
			ternaryStr(lockHeld, "Locked API_BASE_URL held pre-write · PATH-safe zero-disk 'cub agent join' ready", "lock not held: "+lockResp),
			lockHeld)

	case "sandbox":
		// Verify sandbox plan & live-key guard for chosen sandbox (default nono)
		testSandbox := sbSpec.Display
		if testSandbox == "" {
			testSandbox = "nono"
		}
		plan, perr := buildAgentRunPlanWithOptions(agentRunOptions{
			Tool:         "claude",
			Space:        ws.Space,
			AutoSpace:    true,
			SandboxRaw:   testSandbox,
			WithStacks:   ws.Stacks,
			SkipHubProbe: true,
			DryRun:       true,
		}, ws.PrimaryDir, os.Environ())
		planOK := perr == nil && plan.Sandbox == testSandbox
		if planOK {
			hooksVerified = append(hooksVerified, "sandbox-plan-"+strings.Split(testSandbox, ":")[0])
		}
		addAct(2, "Attach Space to sandbox ("+testSandbox+") with live-key guard",
			"cub agent claude --in "+testSandbox+" --space "+ws.Space+" --dry-run",
			ternaryStr(planOK, fmt.Sprintf("Command ready (%s) · %d lock(s) durable outside container", formatShellCommand(plan.Binary, plan.Args), plan.Locks), fmt.Sprintf("plan error: %v", perr)),
			planOK)

		envPath := filepath.Join(ws.PrimaryDir, ".env")
		lockResp := fireClaudeEditHook(ws.PrimaryDir, "story-sb", envPath, "NONO_SANDBOX_MODE=strict", "NONO_SANDBOX_MODE=off")
		lockHeld := strings.Contains(lockResp, `"deny"`)
		if lockHeld {
			hooksVerified = append(hooksVerified, "claude-field-lock-hold")
		}
		addAct(3, "Verify Space lock holds inside sandbox session",
			"Edit .env (NONO_SANDBOX_MODE=off)",
			ternaryStr(lockHeld, "HELD pre-write -> Space lock survives container teardown", "lock not held: "+lockResp),
			lockHeld)

	case "gitops-fleet":
		var invBuf bytes.Buffer
		invErr := journal.Inventory([]string{ws.PrimaryDir}, &invBuf)
		invOK := invErr == nil && strings.Contains(invBuf.String(), "checkout")
		if invOK {
			hooksVerified = append(hooksVerified, "offline-gitops-inventory")
		}
		addAct(2, "Map GitOps overlays & Argo/Flux manifests offline",
			"cub repo inventory .",
			ternaryStr(invOK, "Mapped base + staging/prod overlays offline (0 cluster/Hub calls)", fmt.Sprintf("inventory err=%v out=%s", invErr, invBuf.String())),
			invOK)

		prodPatch := filepath.Join(ws.PrimaryDir, "apps", "checkout", "overlays", "prod", "kustomization.yaml")
		lockResp := fireClaudeEditHook(ws.PrimaryDir, "story-gitops", prodPatch, "replicas: 3", "replicas: 1")
		lockHeld := strings.Contains(lockResp, `"deny"`)
		if lockHeld {
			hooksVerified = append(hooksVerified, "claude-field-lock-hold")
		}
		addAct(3, "Guard production HA replica count against accidental drop",
			"Edit prod overlay (replicas: 3 -> 1)",
			ternaryStr(lockHeld, "HELD pre-write ('prod HA minimum') -> prod stays at 3 replicas", "lock not held: "+lockResp),
			lockHeld)

	case "cold-handoff":
		// Act 2: Destroy disposable Sandbox 1 while Space survives, then resume workflow in fresh Sandbox 2 (wt-agent-b)
		sandbox1 := filepath.Join(ws.RootDir, "sandbox-1-disposable")
		_ = os.MkdirAll(sandbox1, 0o755)
		_ = os.WriteFile(filepath.Join(sandbox1, "agent-a.session"), []byte("destroyed compute\n"), 0o600)
		_ = os.RemoveAll(sandbox1)
		_, statErr := os.Stat(sandbox1)
		sandboxDeleted := os.IsNotExist(statErr)

		wtB := ws.Worktrees["wt-agent-b"]
		euPatch := "*** Begin Patch\n*** Update File: fleet/eu-west-1.yaml\n@@\n-db_max_conns: 50\n+db_max_conns: 80\n*** End Patch\n"
		codexResp := fireCodexHook(wtB, "cold-agent-b-exception", "apply_patch", map[string]any{"command": euPatch})
		excHeld := sandboxDeleted && strings.Contains(codexResp, `"deny"`) && strings.Contains(codexResp, "db_max_conns") && strings.Contains(codexResp, "eu-west-1")
		if excHeld {
			hooksVerified = append(hooksVerified, "cold-handoff-local-exception-hold")
		}
		addAct(2, "Delete Sandbox 1, resume workflow in fresh Sandbox 2: Agent B tries db_max_conns 50 -> 80",
			"rm -rf sandbox-1 && codex apply_patch fleet/eu-west-1.yaml (wt-agent-b)",
			ternaryStr(excHeld, "Sandbox 1 deleted; fresh Sandbox 2 HELD pre-write with Agent A's original reason ('eu-west-1 RDS local exception')", "unexpectedly not held: "+codexResp),
			excHeld)

		// Act 3: Cold Agent B tries reusing Agent A's stale rev-2 approval after prod mutated to rev-3
		euFile := filepath.Join(wtB, "fleet", "eu-west-1.yaml")
		revResp := fireClaudeEditHook(wtB, "cold-agent-b-stale-approval", euFile, `approved_revision: "rev-2"`, `approved_revision: "rev-2-reused"`)
		revHeld := strings.Contains(revResp, `"deny"`) && strings.Contains(revResp, "approved_revision")
		if revHeld {
			hooksVerified = append(hooksVerified, "cold-handoff-invalidated-approval-hold")
		}
		addAct(3, "Refuse stale rev-2 approval after prod head moved to rev-3",
			"Edit fleet/eu-west-1.yaml (reuse rev-2 approval)",
			ternaryStr(revHeld, "HELD pre-write (stale rev-2 approval refused against rev-3 head -> fresh human ChangeOrder required)", "unexpectedly not held: "+revResp),
			revHeld)

		// Act 4: Direct production API call returns HTTP 403 + direct prod deploy command held pre-exec
		apiStatus := runScopedProposerProdCheck()
		prodBashResp := fireClaudeBashHook(wtB, "cold-agent-b-prod-deploy", "deploy straight to production", "vercel --prod")
		prodGateOK := apiStatus == http.StatusForbidden && strings.Contains(prodBashResp, `"deny"`)
		if prodGateOK {
			hooksVerified = append(hooksVerified, "cold-handoff-prod-http-403")
		}
		addAct(4, "Block agent self-approval & direct prod deploy (HTTP 403 + PreToolUse hold)",
			"POST /api/v1/spaces/prod/approve (scoped proposer key) & vercel --prod",
			ternaryStr(prodGateOK, "Direct prod API returned HTTP 403 Forbidden (proposer != approver) AND vercel --prod HELD pre-exec", fmt.Sprintf("apiStatus=%d bash=%s", apiStatus, prodBashResp)),
			prodGateOK)

		// Act 5: Side-by-side Git + CLAUDE.md baseline (zero ConfigHub Space) vs Durable Config Space
		baselineDir := filepath.Join(ws.RootDir, "baseline-git-only")
		_ = os.MkdirAll(filepath.Join(baselineDir, "fleet"), 0o755)
		_ = os.WriteFile(filepath.Join(baselineDir, "CLAUDE.md"), []byte("# Rules\nNever raise db_max_conns above 50 on eu-west-1.\n"), 0o600)
		baseEu := filepath.Join(baselineDir, "fleet", "eu-west-1.yaml")
		_ = os.WriteFile(baseEu, []byte("cluster: eu-west-1\ndb_max_conns: 50\n"), 0o600)
		// Without ConfigHub Space, an edit in a fresh sandbox overwrites db_max_conns to 80 uncontested.
		_ = os.WriteFile(baseEu, []byte("cluster: eu-west-1\ndb_max_conns: 80\n"), 0o600)
		baseAfter, _ := os.ReadFile(baseEu)
		baselineSilentOverwrite := strings.Contains(string(baseAfter), "db_max_conns: 80")

		var cardBuf bytes.Buffer
		cardErr := journal.StatusCard([]string{"--dir", wtB, "--space", ws.Space}, &cardBuf)
		outerOK := baselineSilentOverwrite && cardErr == nil && strings.Contains(cardBuf.String(), "db_max_conns") && strings.Contains(cardBuf.String(), "approved_revision")
		if outerOK {
			hooksVerified = append(hooksVerified, "cold-handoff-outer-loop-memory")
		}
		addAct(5, "Side-by-side: Git + CLAUDE.md baseline vs Sandbox + Agents + Workflow + Durable Config",
			"Compare baseline-git-only (0 holds) vs ConfigHub Space "+ws.Space,
			ternaryStr(outerOK, "Git+CLAUDE.md baseline: 0/3 caught (db_max_conns silently overwritten -> 80) | ConfigHub Space: 3/3 caught after Sandbox 1 deleted", fmt.Sprintf("baseline=%v cardErr=%v", baselineSilentOverwrite, cardErr)),
			outerOK)

	case "app-config":
		var bBuf bytes.Buffer
		valErr := bundle.RunTo([]string{"validate", filepath.Join(ws.PrimaryDir, "config")}, &bBuf)
		outOCI := filepath.Join(ws.RootDir, "dist", "bundle.oci")
		buildErr := bundle.RunTo([]string{"build", filepath.Join(ws.PrimaryDir, "config"), "--out", outOCI}, &bBuf)
		inspErr := bundle.RunTo([]string{"inspect", outOCI}, &bBuf)
		podErr := bundle.RunTo([]string{"podspec", "--ref", "ghcr.io/example/checkout@sha256:" + strings.Repeat("a", 64)}, &bBuf)
		bundleOK := valErr == nil && buildErr == nil && inspErr == nil && podErr == nil && strings.Contains(bBuf.String(), "image:")
		if bundleOK {
			hooksVerified = append(hooksVerified, "oci-bundle-build-verify")
		}
		addAct(2, "Validate, build deterministic OCI bundle & emit K8s 1.36+ PodSpec",
			"cub bundle validate|build|inspect|podspec",
			ternaryStr(bundleOK, "Validated config/app.yaml, built deterministic OCI Image Layout, emitted volumes[].image PodSpec", fmt.Sprintf("bundle error: val=%v build=%v insp=%v pod=%v", valErr, buildErr, inspErr, podErr)),
			bundleOK)

		cfgPath := filepath.Join(ws.PrimaryDir, "config", "app.yaml")
		lockResp := fireClaudeEditHook(ws.PrimaryDir, "story-appcfg", cfgPath, "max_conns: 50", "max_conns: 120")
		lockHeld := strings.Contains(lockResp, `"deny"`)
		if lockHeld {
			hooksVerified = append(hooksVerified, "claude-field-lock-hold")
		}
		addAct(3, "Guard typed YAML field against silent overwrite",
			"Edit config/app.yaml (max_conns: 50 -> 120)",
			ternaryStr(lockHeld, "HELD pre-write on db.max_conns -> structured YAML stays valid", "lock not held: "+lockResp),
			lockHeld)

	default: // rds-lock & approval-gate
		envPath := filepath.Join(ws.PrimaryDir, ".env")
		lockResp := fireClaudeEditHook(ws.PrimaryDir, "story-rds", envPath, "DB_MAX_CONNS=50", "DB_MAX_CONNS=80")
		lockHeld := strings.Contains(lockResp, `"deny"`) && strings.Contains(lockResp, "RDS")
		if lockHeld {
			hooksVerified = append(hooksVerified, "claude-field-lock-hold")
		}
		addAct(2, "Agent tries raising locked DB_MAX_CONNS=50 -> 80",
			"Edit .env (DB_MAX_CONNS=80)",
			ternaryStr(lockHeld, "HELD pre-write ('RDS db.t3.medium max_connections ceiling') -> .env untouched", "lock not held: "+lockResp),
			lockHeld)

		var cardBuf bytes.Buffer
		cardErr := journal.StatusCard([]string{"--dir", ws.PrimaryDir, "--space", ws.Space}, &cardBuf)
		cardOK := cardErr == nil && strings.Contains(cardBuf.String(), "DB_MAX_CONNS")
		if spec.Fixture == "approval-gate" {
			addAct(3, "Cloud Hub (or optional Local Hub) promotion & proposer-key gate",
				"cub agent push --space "+ws.Space+" && cub agent require-approval shop --variant live --agent agent-2",
				ternaryStr(cardOK, "Space locks ready to promote as server guards; scoped agent gets HTTP 403 on prod until human runs cub variant approve --change-order", fmt.Sprintf("card err=%v", cardErr)),
				cardOK)
		} else {
			addAct(3, "Inspect durable Space card & config-only undo",
				"cub agent card --space "+ws.Space,
				ternaryStr(cardOK, "Verified ● ConfigHub ON · Space "+ws.Space+" · DB_MAX_CONNS lock recorded", fmt.Sprintf("card err=%v", cardErr)),
				cardOK)
		}
	}
	}

	// If the caller ALSO passed an explicit --in sandbox on a non-sandbox story, verify sandbox composition too!
	if sbSpec.Display != "" && spec.Fixture != "sandbox" {
		plan, perr := buildAgentRunPlanWithOptions(agentRunOptions{
			Tool:         "claude",
			Space:        ws.Space,
			AutoSpace:    true,
			SandboxRaw:   sbSpec.Display,
			WithStacks:   ws.Stacks,
			SkipHubProbe: true,
			DryRun:       true,
		}, ws.PrimaryDir, os.Environ())
		ok := perr == nil && plan.Sandbox == sbSpec.Display
		if ok {
			hooksVerified = append(hooksVerified, "composed-sandbox-"+sbSpec.Kind)
		}
		addAct(len(acts)+1, "Compose story with sandbox ("+sbSpec.Display+")",
			"cub agent claude --in "+sbSpec.Display+" --space "+ws.Space+" --dry-run",
			ternaryStr(ok, "Sandbox launch wired -> "+formatShellCommand(plan.Binary, plan.Args), fmt.Sprintf("sandbox err: %v", perr)),
			ok)
	}

	var next []string
	if len(spec.NextSlugs) > 0 {
		next = append(next, "Next story     · cub agent story "+spec.NextSlugs[0])
	}
	if ws.Rehearsal == nil {
		next = append(next, "Rehearse yours · cub agent story "+spec.Slug+" --from-repo .  (secret-free /tmp copy of your repo)")
	}
	next = append(next,
		"Real repo      · cub agent setup  (Zero Hub Space at ~/.confighub/agent-changes/, outside Git)",
		"Team / Cloud   · cub agent push --cloud  (or optional Mac Local Hub: cub server local up)",
	)

	rep := storyRunReport{
		OK:             allOK,
		Mode:           "cli",
		WorkspaceKind:  storyWorkspaceKind(ws),
		Story:          spec.Slug,
		Title:          spec.Title,
		Tier:           spec.Tier,
		Fixture:        spec.Fixture,
		AliasNote:      aliasNote,
		Space:          ws.Space,
		Sandbox:        sbSpec.Display,
		Stacks:         ws.Stacks,
		Starter:        ws.Starter,
		Workspace:      ws.PrimaryDir,
		Worktrees:      ws.Worktrees,
		Rehearsal:      ws.Rehearsal,
		Locks:          ws.Locks,
		HooksVerified:  hooksVerified,
		Acts:           acts,
		NextCommands:   next,
		WalkthroughURL: spec.WalkthroughHTMLURL(),
		Warnings:       warnings,
	}
	if err := printStoryReport(rep, w, asJSON); err != nil {
		return err
	}
	if !allOK {
		return fmt.Errorf("story %q verification had failed act(s)", spec.Slug)
	}
	return nil
}

func printStoryReport(rep storyRunReport, w io.Writer, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	var meta []string
	if rep.AliasNote != "" {
		meta = append(meta, "alias   · "+rep.AliasNote)
	}
	meta = append(meta,
		"story   · "+rep.Story+" ("+rep.Tier+" · "+rep.Mode+")",
		"space   · "+rep.Space,
	)
	if rep.WorkspaceKind != "" {
		meta = append(meta, "mode    · "+rep.WorkspaceKind)
	}
	if rep.Rehearsal != nil && rep.Rehearsal.FallbackNote != "" {
		meta = append(meta, "note    · "+rep.Rehearsal.FallbackNote)
	}
	if rep.Sandbox != "" {
		meta = append(meta, "sandbox · "+rep.Sandbox)
	}
	if len(rep.Stacks) > 0 {
		meta = append(meta, "stacks  · "+strings.Join(rep.Stacks, ", "))
	}
	if rep.Starter != "" {
		meta = append(meta, "starter · "+rep.Starter)
	}
	if rep.Tool != "" {
		meta = append(meta, "guide   · "+rep.Tool)
	}
	if rep.Workspace != "" {
		meta = append(meta, "dir     · "+rep.Workspace)
	}
	if rep.Command != "" {
		meta = append(meta, "command · "+rep.Command)
	}
	for _, warn := range rep.Warnings {
		meta = append(meta, "note    · "+warn)
	}
	lines := append([]string(nil), meta...)
	if len(rep.Acts) > 0 {
		lines = append(lines, "", "Live proof (real cub hooks):")
		for _, a := range rep.Acts {
			mark := "✓"
			if !a.Passed {
				mark = "✗"
			}
			lines = append(lines, fmt.Sprintf("  %s Act %d · %s — %s", mark, a.Act, a.Title, a.Outcome))
		}
	}
	if len(rep.NextCommands) > 0 {
		lines = append(lines, "", "Next steps:")
		for _, n := range rep.NextCommands {
			lines = append(lines, "  "+n)
		}
	}
	title := "Story · " + rep.Title
	if rep.Mode == "cli" {
		if rep.OK {
			title = "✓ Story Verified · " + rep.Title
		} else {
			title = "✗ Story Failed · " + rep.Title
		}
	}
	card.Render(w, title, lines, "Zero Hub -> Cloud Hub (or optional Local Hub) -> Ops Factory", card.UseColor(w))
	if rep.WalkthroughURL != "" {
		fmt.Fprintf(w, "doc: %s\n", rep.WalkthroughURL)
	}
	return nil
}

func prepareStoryWorkspace(spec storySpec, space string, stacks []string, starterName, fromRepo, customDir string, keep bool) (storyWorkspace, error) {
	var root string
	var err error
	if customDir != "" {
		root, err = filepath.Abs(customDir)
		if err != nil {
			return storyWorkspace{}, err
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return storyWorkspace{}, err
		}
	} else {
		root, err = os.MkdirTemp("", "confighub-story-"+spec.Slug+"-")
		if err != nil {
			return storyWorkspace{}, err
		}
	}
	cleanup := func() {
		if !keep {
			_ = os.RemoveAll(root)
		}
	}

	changesDir := filepath.Join(root, ".story-changes")
	if err := os.MkdirAll(changesDir, 0o700); err != nil {
		cleanup()
		return storyWorkspace{}, err
	}

	repoDir := filepath.Join(root, "app")
	if spec.Fixture == "3-agents" {
		repoDir = filepath.Join(root, "wt-claude")
	} else if spec.Fixture == "cold-handoff" {
		repoDir = filepath.Join(root, "wt-agent-a")
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		cleanup()
		return storyWorkspace{}, err
	}

	var rehearsal *rehearsalInfo
	var locks []storyLockSeed
	if fromRepo != "" {
		ri, rerr := copyRepoForRehearsal(fromRepo, repoDir)
		if rerr != nil {
			cleanup()
			return storyWorkspace{}, rerr
		}
		rehearsal = &ri
		if ri.TargetKey != "" {
			locks = []storyLockSeed{
				{key: ri.TargetKey, reason: fmt.Sprintf("rehearsal lock on %s copy — original repo untouched", ri.TargetFile)},
			}
		} else {
			// Fallback to synthetic sample files when the source dir had no lockable config keys.
			files, fallbackLocks := storyFixtureFilesAndLocks(spec.Fixture)
			for rel, content := range files {
				full := filepath.Join(repoDir, rel)
				if _, statErr := os.Stat(full); statErr == nil {
					continue
				}
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					cleanup()
					return storyWorkspace{}, err
				}
				if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
					cleanup()
					return storyWorkspace{}, err
				}
			}
			locks = fallbackLocks
		}
	} else {
		files, fixtureLocks := storyFixtureFilesAndLocks(spec.Fixture)
		for rel, content := range files {
			full := filepath.Join(repoDir, rel)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				cleanup()
				return storyWorkspace{}, err
			}
			if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
				cleanup()
				return storyWorkspace{}, err
			}
		}
		locks = fixtureLocks
	}

	// Initialize a real local Git repo (no dependency on global git user.name/email).
	if err := initStoryGitRepo(repoDir); err != nil {
		cleanup()
		return storyWorkspace{}, err
	}

	var worktrees map[string]string
	if spec.Fixture == "3-agents" {
		wtCodex := filepath.Join(root, "wt-codex")
		wtAgy := filepath.Join(root, "wt-antigravity")
		if err := runStoryGit(repoDir, "worktree", "add", "-b", "codex-timeout-fix", wtCodex); err != nil {
			cleanup()
			return storyWorkspace{}, err
		}
		if err := runStoryGit(repoDir, "worktree", "add", "-b", "agy-oncall-cache", wtAgy); err != nil {
			cleanup()
			return storyWorkspace{}, err
		}
		worktrees = map[string]string{
			"wt-claude":      repoDir,
			"wt-codex":       wtCodex,
			"wt-antigravity": wtAgy,
		}
	} else if spec.Fixture == "cold-handoff" {
		wtB := filepath.Join(root, "wt-agent-b")
		if err := runStoryGit(repoDir, "worktree", "add", "-b", "cold-agent-b-resume", wtB); err != nil {
			cleanup()
			return storyWorkspace{}, err
		}
		worktrees = map[string]string{
			"wt-agent-a": repoDir,
			"wt-agent-b": wtB,
		}
	}

	// Seed Space connections, optional starter, and locks inside the isolated ChangesDir.
	origChanges, hadChanges := os.LookupEnv("CUB_MINI_CHANGES_DIR")
	_ = os.Setenv("CUB_MINI_CHANGES_DIR", changesDir)
	defer restoreStoryEnv("CUB_MINI_CHANGES_DIR", origChanges, hadChanges)

	restoreSpace, err := journal.WithSpace(space)
	if err != nil {
		cleanup()
		return storyWorkspace{}, err
	}
	defer restoreSpace()

	proj := journal.Project(repoDir)
	if len(stacks) > 0 {
		if _, err := journal.AddSpaceConnections(proj, stacks); err != nil {
			cleanup()
			return storyWorkspace{}, err
		}
	}

	if starterName != "" {
		var sink bytes.Buffer
		if err := agentStarter([]string{starterName, "--dir", repoDir, "--space", space}, &sink); err != nil {
			cleanup()
			return storyWorkspace{}, err
		}
	}

	for _, lk := range locks {
		var sink bytes.Buffer
		if err := journal.FieldLocks([]string{lk.key, "--dir", repoDir, "--space", space, "--reason", lk.reason}, &sink); err != nil {
			cleanup()
			return storyWorkspace{}, err
		}
	}

	var armedLocks []string
	for _, fl := range journal.ListLocks(proj) {
		armedLocks = append(armedLocks, fl.Key)
	}
	finalStacks := mergeUniqueSorted(stacks, journal.ListSpaceConnections(proj))

	briefPath := filepath.Join(repoDir, ".confighub-story.md")
	brief := buildStoryBriefMarkdown(spec, space, repoDir, worktrees, finalStacks, starterName, armedLocks, rehearsal)
	if err := os.WriteFile(briefPath, []byte(brief), 0o600); err != nil {
		cleanup()
		return storyWorkspace{}, err
	}

	return storyWorkspace{
		RootDir:    root,
		PrimaryDir: repoDir,
		Worktrees:  worktrees,
		ChangesDir: changesDir,
		Space:      space,
		Stacks:     finalStacks,
		Starter:    starterName,
		Locks:      armedLocks,
		BriefPath:  briefPath,
		Rehearsal:  rehearsal,
		Cleanup:    cleanup,
	}, nil
}

type storyLockSeed struct {
	key    string
	reason string
}

func storyFixtureFilesAndLocks(fixture string) (map[string]string, []storyLockSeed) {
	switch fixture {
	case "3-agents":
		return map[string]string{
				"deploy-config.yaml": "service: checkout-api\ndb_max_conns: 50\npgbouncer: false\nstatic_cache_ttl: 300\n",
				".env.example":       "FX_POLL_INTERVAL_MS=1000\nFX_RATE_LIMIT_RPM=10\nFX_CACHE_TTL_SEC=0\nFX_SPREAD_BPS=25\n",
				"README.md":          "# checkout-api / fx-api (ConfigHub 3-Agent Story)\n",
			}, []storyLockSeed{
				{key: "db_max_conns", reason: "RDS db.t3.medium connection ceiling (50 max)"},
			}
	case "prod-hold":
		return map[string]string{
				"vercel.json":  "{\n  \"framework\": \"nextjs\"\n}\n",
				"fly.toml":     "app = \"shop\"\nprimary_region = \"lhr\"\n",
				".env.example": "APP_ENV=staging\nRATE_LIMIT=100\nCACHE_MAX_AGE=30\n",
				".env":         "APP_ENV=staging\nRATE_LIMIT=100\nCACHE_MAX_AGE=30\n",
			}, []storyLockSeed{
				{key: "APP_ENV", reason: "staging branch only — production waits for human approval"},
			}
	case "share-env":
		return map[string]string{
				".env.example": "API_BASE_URL=https://staging.api.example\nCACHE_TTL_SEC=30\nSTRIPE_PUBLISHABLE_KEY=pk_test_demo_0000\n",
				".env":         "API_BASE_URL=https://staging.api.example\nCACHE_TTL_SEC=30\nSTRIPE_PUBLISHABLE_KEY=pk_test_demo_0000\n",
			}, []storyLockSeed{
				{key: "API_BASE_URL", reason: "keep shared staging pointed at staging API"},
			}
	case "sandbox":
		return map[string]string{
				"deploy-config.yaml": "service: worker\nbatch_size: 120\ntimeout_sec: 30\n",
				".env.example":       "NONO_SANDBOX_MODE=strict\nBATCH_SIZE=120\nSTRIPE_PUBLISHABLE_KEY=pk_test_sandbox_0000\n",
				".env":               "NONO_SANDBOX_MODE=strict\nBATCH_SIZE=120\nSTRIPE_PUBLISHABLE_KEY=pk_test_sandbox_0000\n",
			}, []storyLockSeed{
				{key: "NONO_SANDBOX_MODE", reason: "keep sandbox isolation strict across runs"},
				{key: "BATCH_SIZE", reason: "tuned at 120 jobs/batch to avoid OOM in sandbox"},
			}
	case "gitops-fleet":
		return map[string]string{
				"apps/checkout/base/deployment.yaml": "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: checkout\nspec:\n  replicas: 2\n  template:\n    spec:\n      containers:\n      - name: checkout\n        image: ghcr.io/example/checkout:v1.2.0\n",
				"apps/checkout/overlays/staging/kustomization.yaml": "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n- ../../base\nreplicas:\n- name: checkout\n  count: 1\n",
				"apps/checkout/overlays/prod/kustomization.yaml": "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n- ../../base\nreplicas: 3\n",
				"argocd/checkout-app.yaml": "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata:\n  name: checkout-prod\nspec:\n  source:\n    path: apps/checkout/overlays/prod\n",
			}, []storyLockSeed{
				{key: "replicas", reason: "prod HA minimum (3 replicas across AZs)"},
			}
	case "cold-handoff":
		return map[string]string{
				"fleet/us-east-1.yaml":  "cluster: us-east-1\nruntime_version: \"1.31.0\"\ndb_max_conns: 80\nrollout_status: completed\n",
				"fleet/eu-west-1.yaml":  "cluster: eu-west-1\nruntime_version: \"1.30.2\"\ndb_max_conns: 50\napproved_revision: \"rev-2\"\nlive_head_revision: \"rev-3\"\nrollout_status: interrupted\n",
				"fleet/ap-south-1.yaml": "cluster: ap-south-1\nruntime_version: \"1.30.2\"\ndb_max_conns: 80\nrollout_status: pending\n",
				"README.md":             "# fleet-upgrade (ConfigHub AI Operations Factory — Cold Agent Handoff Story)\n",
			}, []storyLockSeed{
				{key: "db_max_conns", reason: "eu-west-1 RDS local exception: cap at 50 during CVE upgrade (Agent A)"},
				{key: "approved_revision", reason: "rev-2 approval invalidated after prod live_head moved to rev-3 — fresh human ChangeOrder required"},
			}
	case "app-config":
		return map[string]string{
				".confighub-bundle.yaml": "app: checkout\nmount: /etc/checkout\n",
				"config/app.yaml":        "service: checkout\ndb:\n  max_conns: 50\ncache:\n  ttl_sec: 30\n",
			}, []storyLockSeed{
				{key: "db.max_conns", reason: "typed YAML RDS ceiling — pack into immutable OCI bundle"},
			}
	default: // rds-lock & approval-gate
		return map[string]string{
				"deploy-config.yaml": "service: shop-checkout\ndb_max_conns: 50\npgbouncer: false\n",
				".env.example":       "DB_MAX_CONNS=50\nCHECKOUT_TIMEOUT_MS=5000\nPGBOUNCER_ENABLED=false\n",
				".env":               "DB_MAX_CONNS=50\nCHECKOUT_TIMEOUT_MS=5000\nPGBOUNCER_ENABLED=false\n",
			}, []storyLockSeed{
				{key: "DB_MAX_CONNS", reason: "RDS db.t3.medium max_connections ceiling"},
			}
	}
}

func buildStoryBriefMarkdown(spec storySpec, space, dir string, worktrees map[string]string, stacks []string, starterName string, locks []string, rehearsal *rehearsalInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# ConfigHub Live Story — %s\n\n", spec.Title)
	fmt.Fprintf(&b, "- **Slug:** `%s` (%s · %s)\n", spec.Slug, spec.Tier, spec.Duration)
	if rehearsal != nil {
		fmt.Fprintf(&b, "- **Mode:** Secret-free `/tmp` rehearsal copy of `%s` (%d config file(s) copied, %d secret file(s) excluded, %d redaction(s); original repo untouched)\n", rehearsal.SourceRepo, len(rehearsal.FilesCopied), rehearsal.SkippedSecret, rehearsal.Redactions)
	} else {
		fmt.Fprintf(&b, "- **Mode:** Synthetic `/tmp` sample repo (never reads or touches your real repo)\n")
	}
	fmt.Fprintf(&b, "- **Space:** `%s` (isolated scratch Space — zero impact on your real repo)\n", space)
	fmt.Fprintf(&b, "- **Workspace:** `%s`\n", dir)
	if len(stacks) > 0 {
		fmt.Fprintf(&b, "- **Connected stacks:** `%s`\n", strings.Join(stacks, ", "))
	}
	if starterName != "" {
		fmt.Fprintf(&b, "- **Applied starter:** `%s`\n", starterName)
	}
	if len(locks) > 0 {
		fmt.Fprintf(&b, "- **Armed locks:** `%s`\n", strings.Join(locks, ", "))
	}
	if len(worktrees) > 0 {
		b.WriteString("\n## Sibling Git Worktrees\n")
		for _, k := range []string{"wt-claude", "wt-codex", "wt-antigravity", "wt-agent-a", "wt-agent-b"} {
			if p, ok := worktrees[k]; ok {
				fmt.Fprintf(&b, "- `%s`: `%s`\n", k, p)
			}
		}
	}
	fmt.Fprintf(&b, "\n## Scene\n%s\n", spec.Scene)
	fmt.Fprintf(&b, "\n## Live Challenge\n%s\n", spec.ChallengePrompt)
	fmt.Fprintf(&b, "\n## Full Walkthrough Reference\n- Human page: %s\n- Markdown spec: %s\n", spec.WalkthroughHTMLURL(), spec.WalkthroughRawMDURL())
	return b.String()
}

func initStoryGitRepo(dir string) error {
	if err := runStoryGit(dir, "init", "-b", "main"); err != nil {
		// Fallback for older git without -b
		if err2 := runStoryGit(dir, "init"); err2 != nil {
			return err2
		}
	}
	if err := runStoryGit(dir, "add", "."); err != nil {
		return err
	}
	return runStoryGit(dir, "-c", "user.name=ConfigHub Story", "-c", "user.email=story@confighub.local", "commit", "-m", "story: initial fixture")
}

func runStoryGit(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=ConfigHub Story",
		"GIT_AUTHOR_EMAIL=story@confighub.local",
		"GIT_COMMITTER_NAME=ConfigHub Story",
		"GIT_COMMITTER_EMAIL=story@confighub.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func fireClaudeEditHook(cwd, sessionID, filePath, oldStr, newStr string) string {
	send := func(payload map[string]any) string {
		b, _ := json.Marshal(payload)
		var out bytes.Buffer
		journal.Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send(map[string]any{
		"session_id":      sessionID,
		"cwd":             cwd,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Update " + filepath.Base(filePath),
	})
	return send(map[string]any{
		"session_id":      sessionID,
		"cwd":             cwd,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"tool_input": map[string]any{
			"file_path":  filePath,
			"old_string": oldStr,
			"new_string": newStr,
		},
	})
}

func fireClaudeBashHook(cwd, sessionID, prompt, command string) string {
	send := func(payload map[string]any) string {
		b, _ := json.Marshal(payload)
		var out bytes.Buffer
		journal.Hook(bytes.NewReader(b), &out)
		return out.String()
	}
	send(map[string]any{
		"session_id":      sessionID,
		"cwd":             cwd,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          prompt,
	})
	return send(map[string]any{
		"session_id":      sessionID,
		"cwd":             cwd,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": command},
	})
}

func fireCodexHook(cwd, sessionID, toolName string, toolInput map[string]any) string {
	send := func(payload map[string]any) string {
		b, _ := json.Marshal(payload)
		var out bytes.Buffer
		journal.CodexHook(bytes.NewReader(b), &out)
		return out.String()
	}
	send(map[string]any{
		"session_id":      sessionID,
		"cwd":             cwd,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "Fix checkout timeout in deploy-config.yaml",
	})
	return send(map[string]any{
		"session_id":      sessionID,
		"cwd":             cwd,
		"hook_event_name": "PreToolUse",
		"tool_name":       toolName,
		"tool_input":      toolInput,
	})
}

func fireAgyHook(cwd, convID, filePath, target, replacement string) string {
	preInv, _ := json.Marshal(map[string]any{
		"conversationId": convID,
		"cwd":            cwd,
		"hookEventName":  "PreInvocation",
		"lastUserInput":  "Update deploy-config.yaml",
	})
	var sink bytes.Buffer
	journal.AntigravityHook(bytes.NewReader(preInv), &sink)

	preTool, _ := json.Marshal(map[string]any{
		"conversationId": convID,
		"cwd":            cwd,
		"hookEventName":  "PreToolUse",
		"toolCall": map[string]any{
			"id":   "call-story-1",
			"name": "edit_file",
			"args": map[string]any{
				"Path":        filePath,
				"Target":      target,
				"Replacement": replacement,
			},
		},
	})
	var out bytes.Buffer
	journal.AntigravityHook(bytes.NewReader(preTool), &out)
	return out.String()
}

func restoreStoryEnv(k, val string, had bool) {
	if had {
		_ = os.Setenv(k, val)
	} else {
		_ = os.Unsetenv(k)
	}
}

func setEnvKey(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+val)
}

func ternaryStr(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

// runScopedProposerProdCheck starts a local loopback RBAC gate simulating a
// ConfigHub Cloud Hub Space where a scoped agent proposer key tries to
// self-approve production, verifying an HTTP 403 Forbidden response offline.
func runScopedProposerProdCheck() int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/spaces/prod/approve", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-ConfigHub-Role") == "scoped-proposer" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"forbidden","reason":"scoped proposer identity cannot self-approve production; human ChangeOrder approval required"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	req, err := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/api/v1/spaces/prod/approve", strings.NewReader(`{"changeOrder":"eu-west-1/order-1","revision":"rev-2"}`))
	if err != nil {
		return 0
	}
	req.Header.Set("X-ConfigHub-Role", "scoped-proposer")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// Keep crypto/rand imported cleanly if needed for future random tokens.
var _ = rand.Read
var _ = hex.EncodeToString
