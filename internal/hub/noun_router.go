package hub

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// RouteKind classifies a top-level CLI invocation.
type RouteKind int

const (
	RouteTopHelp RouteKind = iota
	RouteNounHelp
	RouteMini
	RouteShim
	RouteCoreCub
	RouteUnknown
	RouteVersion
)

// Version is the embedded plugin CLI version; release builds may override it
// via -ldflags "-X github.com/confighubai/confighub-mini-plugin/internal/hub.Version=v0.99.110".
var Version = "v0.99.110"

// NounRoute is the resolved dispatch target for top-level CLI arguments.
type NounRoute struct {
	Kind     RouteKind
	Noun     string
	Help     string
	MiniArgs []string
	ShimArgs []string
	CoreArgs []string
}

// CoreHubGuidance is printed when a core-cub hub command is run on the
// standalone plugin binary with no real cub binary installed.
const CoreHubGuidance = "Requires the full cub binary (you have the <7 MB Zero Hub plugin). Run interactively to auto-download, or install once: curl -fsSL https://hub.confighub.com/cub/install.sh | sh (then `cub server local up` for Local Hub or `cub auth login` for Cloud Hub)."

const (
	cubInstallGuidance = `install cub (curl -fsSL https://hub.confighub.com/cub/install.sh | sh — see https://docs.confighub.com)`
	noHubGuidance      = `sign in to Cloud Hub with "cub auth login" or start an optional offline Local Hub with "cub server local up"`
)

// TopLevelHelp is the concise ~25-line Zero Hub / Local Hub / Cloud Hub
// overview printed by `<bin> --help` (while `<bin> mini --help` prints the
// full backwards-compatible reference).
const TopLevelHelp = `cub: ConfigHub CLI — Zero Hub -> Cloud Hub (or optional offline Local Hub).

Agents Tier (Zero Hub · MIT · <7 MB · offline):
  cub agent   setup | story | card | starter | connect | lock | why | claude | codex | agy | share | join | push
  cub bundle  init | validate | build | inspect | podspec   (K8s 1.36+ Image Volumes preview)

Graduate from Zero Hub to a Hub (auto-downloads full cub on first use):
  cub agent push                 Interactive bridge: sign in to Cloud Hub or start optional Local Hub
  cub agent push --cloud --yes   Sign in to Cloud Hub (cub auth login) and promote this Space
  cub agent push --local --yes   Start optional offline Local Hub (Apple Silicon Mac) and promote this Space

Hub & Fleet (Cloud Hub & Local Hub):
  cub auth login                                 (Cloud Hub — teams, sandboxes, Linux & macOS)
  cub server local up | down | status | open     (Optional offline Local Hub — Apple Silicon Mac)
  cub space | unit | variant | changeorder | release | audit | draft | helm | argo
  cub changeorder list  |  cub variant approve [--change-order BASE/ORDER | --tui | --gui | --web]

Help:
  cub agent --help | cub bundle --help
`

var nounHelps = map[string]string{
	"env": `cub env: share, boot, and preview app environments (Zero Hub + Local/Cloud Hub).

Zero Hub:
  cub env share APP [flags]        Share non-secret env + sealed test key or brokered proxy (share-env)
  cub env join URL [flags] -- CMD  Join an invite and decrypt test keys strictly in memory (env-join)
  cub env exec [flags] -- CMD      Boot a command or sandbox with typed connections & live-key guard
  cub env shell [flags]            Emit POSIX exports and arm EXIT/TERM diff capture

Local / Cloud Hub:
  cub env preview [flags]          Run the app with staging, production, or try settings
  cub env keep-preview [flags]     Attach this app to a local hub and save an isolated preview
  cub env try APP NAME [flags]     Create or update a named try copy
  cub env tries [APP]              List named try copies
`,
	"bundle": `cub bundle: build, validate, inspect, and mount immutable OCI config bundles (Zero Hub).

Commands:
  cub bundle init [--dir DIR] [--app NAME] [--mount PATH] [--validate-cmd CMD]
                                   Create a starter config bundle directory and .confighub-bundle.yaml
  cub bundle validate [DIR]        Fail-closed syntax check (JSON/YAML), secret scan, and validate_cmd
  cub bundle build [DIR] --out DIR Build a deterministic, byte-identical OCI Image Layout
  cub bundle inspect OCI_DIR       Verify every blob SHA-256 digest and diff_id and list files
  cub bundle podspec --ref REF     Emit a PSS-hardened Kubernetes 1.36+ volumes[].image PodSpec
`,
	"agent": `cub agent: Free OSS Agents Tier — durable operational memory, locks, sandboxes & Hub graduation.

Start & try (Zero Hub — 100% offline, no server, no account):
  cub agent scan [--limit N]       Read-only Git history scan for config flip-flops (A->B->A) & churn hotspots
  cub agent story [SLUG|list]      Play a 60s live ConfigHub story in /tmp (--from-repo . rehearses your repo)
  cub agent card [--guide]         Check ● ON/OFF status, Space scope, active locks, and repo guide
  cub agent test [--json]          Run a 2-second offline pre-write hold self-test (0 repo files touched)

Protect & remember (Zero Hub):
  cub agent lock KEY [flags]       Lock a setting KEY against agent overwrites (--reason, --unlock, --list)
  cub agent why KEY [flags]        Explain every recorded change to KEY (--vercel production|preview)
  cub agent changes [flags]        Show recorded edits & reasons (--card, --export-md, --verify)
  cub agent undo [TARGET]          Config-only undo without resetting source code (--dry-run)

Run, starters & sandboxes (Zero Hub):
  cub agent claude [flags]         Start Claude Code in this Space (--in nono|coder:WS|daytona:SB, --with STACK)
  cub agent codex  [flags]         Start Codex CLI in this Space (--in, --with, --space, --test)
  cub agent agy    [flags]         Start Antigravity in this Space (--in, --with, --space, --test)
  cub agent starter [NAME|list]    Apply or save secret-free starters (--save -> confighub.starter.yaml | apply)
  cub agent connect [STACK...]     Attach stacks (vercel, stripe, fly, cloudflare, flux...) to this Space
  cub agent sandbox TARGET -- CMD  Run any command in nono, daytona:SB, or coder:WS with live-key guard

Share & graduate (Zero -> Local / Cloud Hub):
  cub agent share APP [flags]      Share staging env + brokered/sealed test keys in memory (zero .env on disk)
  cub agent join URL -- CMD        Join a shared test environment strictly in memory
  cub agent preview [flags]        Run app with staging, production, try, or --from-live Friday settings
  cub agent push [flags]           Promote Space operational memory & locks to Cloud Hub (--cloud) or Local Hub (--local)
  cub agent pull-locks [flags]     Sync field locks from a Cloud Hub Space into local <7 ms hook cache (Coder/Daytona)

GitOps & live delivery (Zero / Local / Cloud Hub):
  cub agent inventory [DIR]        Map Kustomize overlays, Helm releases, Argo/Flux apps & env diffs offline
  cub agent drift [flags]          Read-only Kubernetes managedFields drift report
  cub agent adopt DIR [flags]      Adopt an app into a Hub (base + staging + approval-gated production)
  cub agent deliver APP [flags]    Deliver approved production config 1:1 to Vercel, Fly, Heroku, Unikraft (--compare)
  cub agent rollback APP [flags]   Roll back an approved production change with a recorded --reason

Safety, setup & Hub keys:
  cub agent halt [--agent NAME]    Stop all active agent sessions at their next tool call (cub agent resume clears)
  cub agent resume                 Clear the local halt marker so agent sessions can run again
  cub agent setup [--remove]       Wire or cleanly remove hooks + skills across Claude, Codex, and Antigravity
  cub agent status [flags]         Inspect active agent ID, session marker, profile, and ledger (--json)
  cub agent permissions [flags]    Audit and narrow wide Claude Code permission allowlists
  cub agent checks [LEVEL]         Watch/throttle mutating MCP tool calls (off|log|warn|repeats|ask)
  cub agent mcp                    Start zero-server read-only local stdio MCP server (Cursor/Windsurf)
  cub agent require-approval ...   Gate a variant on human approval and mint a scoped --agent proposer key
  cub agent reach|revoke NAME      Inspect or immediately revoke a scoped Hub agent key (auth bootstraps Ed25519)
`,
	"repo": `cub repo: inspect, adopt, review, deliver, and promote repository config (Zero -> Local/Cloud).

Zero Hub:
  cub repo attach [flags]          Auto-detect stack (Vercel, Fly, Stripe, nono, Rex) & write optional drop-ins
  cub repo inventory [DIR]         Map overlays, Helm releases, Argo Apps, and env diffs offline
  cub repo review [flags]          Value-by-value config diff with recorded reasons (--markdown, --json)
  cub repo drift [flags]           Read-only Kubernetes managedFields drift report
  cub repo starter-export [flags]  Export a clean, secret-free starter bundle from this folder

Local / Cloud Hub:
  cub repo adopt DIR [flags]       Adopt an app into a hub (staging + live)
  cub repo set APP KEY=VAL ...     Set and keep a value with --change-desc WHY
  cub repo upload PATH [flags]     Upload or propose file changes as a Component
  cub repo deliver APP [flags]     Deliver approved production settings to Fly, Vercel, Heroku, Unikraft
  cub repo rollback SPACE ...      Roll back production cleanly with a recorded reason
  cub repo status [APP]            Show hub vs Git deployment status
  cub repo copies [APP]            List copies of an app
  cub repo check APP [flags]       Run a configured check on a copy
  cub repo upgrade APP [flags]     Take a newer starter or base version keeping your changes
  cub repo receipts APP [flags]    Explain revisions or print setup report (--setup)
  cub repo record-pr [flags]       Record a PR config review attestation in the hub
  cub repo starter propose ...     Propose a new starter version
  cub repo need | provide | needs  Declare, register, and inspect typed service needs
  cub repo deploy-from-hub ...     Switch Argo CD or Flux to pull a copy from the hub
  cub repo back-to-git ...         Write a copy back to Git and restore Git deployment
  cub repo promote SPACE ...       Promote a Space and publish its Release
`,
	"secret": `cub secret: secret inventory (ESO/CSI via confighub/cub-secret) and local-dev owner-only secret Spaces.

Kubernetes / ESO & Secrets Store CSI Driver (recommended, zero plaintext in ConfigHub):
  cub plugin install secret
  cub secret list [--target TARGET] [-o wide]
                                   List ESO ExternalSecret & CSI SecretProviderClass (AWS/Vault) keys

Local-dev owner-only Space helpers (legacy local dev):
  cub secret set APP KEY[=VAL] --variant V --change-desc WHY
                                   Store a secret in APP-V-secrets (reads stdin if =VAL omitted)
  cub secret list APP --variant V  List secret names and readers (never prints values)
  cub secret files APP --variant V --dir DIR
                                   Write secrets as owner-only files on the runtime machine
  cub secret pull COMPONENT --variant V --dir DIR
                                   Pull approved config files to a host (pull)
  cub secret pull-key [flags]      Mint a read-only pull key for a host (pull-key)
`,
	"inbox": `cub inbox (compatibility alias; prefer core cub changeorder / cub variant approve):

Preferred core cub commands:
  cub changeorder list
  cub variant approve --change-order BASE/ORDER [--note WHY]
  cub variant approve --change-order BASE/ORDER --reject --note WHY

Compatibility aliases:
  cub inbox list [flags]           List pending change orders (--card, --commands, --all, -o json)
  cub inbox approve [TARGET]       Approve and promote a waiting change order (--yes, --note WHY)
  cub inbox refuse [TARGET] --reason WHY
                                   Refuse a waiting change order with a reason the agent reads
  cub inbox review SPACE/ORDER ... Interactively review named change orders in your terminal
`,
	"local": `cub local: manage a Local Hub (via official cub-server) and bridge to a Cloud Hub (Local <-> Cloud).

Commands:
  cub local start [flags]          Start (or install) Local Hub via official "cub server local up"
  cub local stop [flags]           Stop the Local Hub processes via "cub server local down" (keeps data)
  cub local status [APP]           Show Local Hub status via "cub server local status"
  cub local open                   Open the Local Hub Web UI signed in via "cub server local open"
  cub local uninstall --delete-data
                                   Stop Local Hub and delete its data via "cub server local down --purge"
  cub local staging [FOLDER]       Give an app local staging + approval-gated production
  cub local start-from [APP]       Start a new app from an existing hub app's shared settings
  cub local shim [flags]           Symlink ~/.local/bin/cub only if no real cub exists on $PATH
  cub local push [COMPONENT...]    Promote Local Hub apps up to Cloud Hub (copy + connect)
  cub local copy [flags]           Copy Components between hubs, files, OCI refs, or directories
  cub local to-hub [flags]         Copy local agent change records into a Local or Cloud Hub
  cub local connect [flags]        Link a Local Hub to a parent Cloud Hub
  cub local offer [flags]          Offer local changes up to a parent Cloud Hub
  cub local offers [flags]         List, take, or decline offers in a parent hub
  cub local key NAME               Create an Ed25519 key pair in CUB_CONFIG/keys/NAME.jwk
  cub local handover --to-key FILE Transfer local hub ownership to another administrator key
`,
}

const agentWhyHelp = `cub agent why KEY [--dir DIR] [--card] [--repo] [--vercel ENV]
  Show every recorded change to KEY (such as replicas or RATE_LIMIT) and why.
  Alias for: cub mini changes --why KEY
`

// nounVerbs maps each of the 7 canonical nouns to its verb -> legacy mini subcommand.
// Verbs with special expansion ("bundle", "secret", "agent why", "local shim") are
// handled explicitly in ResolveNoun.
var nounVerbs = map[string]map[string]string{
	"env": {
		"share":        "share-env",
		"join":         "env-join",
		"exec":         "exec",
		"shell":        "shell",
		"preview":      "preview",
		"keep-preview": "keep-preview",
		"try":          "try",
		"tries":        "tries",
	},
	"bundle": {
		"init":     "init",
		"validate": "validate",
		"build":    "build",
		"inspect":  "inspect",
		"podspec":  "podspec",
	},
	"agent": {
		"claude":           "agent-run",
		"codex":            "agent-run",
		"agy":              "agent-run",
		"connect":          "agent-connect",
		"starter":          "agent-starter",
		"story":            "agent-story",
		"sandbox":          "agent-sandbox",
		"share":            "share-env",
		"join":             "env-join",
		"preview":          "preview",
		"push":             "to-hub",
		"pull-locks":       "pull-locks",
		"why":              "why",
		"status":           "agent-status",
		"changes":          "changes",
		"lock":             "lock",
		"unlock":           "unlock",
		"undo":             "undo",
		"halt":             "halt",
		"resume":           "resume",
		"scan":             "scan",
		"card":             "card",
		"inventory":        "inventory",
		"drift":            "drift",
		"adopt":            "adopt",
		"deliver":          "deliver",
		"rollback":         "rollback",
		"permissions":      "permissions",
		"checks":           "checks",
		"require-approval": "require-approval",
		"run":              "agent-run",
		"reach":            "reach",
		"revoke":           "revoke-agent",
		"auth":             "agent-auth",
		"mcp":              "mcp",
		"setup":            "agent-setup",
		"test":             "agent-test",
		"hook":             "hook",
		"ask":              "ask",
	},
	"repo": {
		"attach":          "attach",
		"inventory":       "inventory",
		"review":          "review",
		"adopt":           "adopt",
		"deliver":         "deliver",
		"rollback":        "rollback",
		"upload":          "upload",
		"set":             "set",
		"status":          "status",
		"copies":          "copies",
		"check":           "check",
		"drift":           "drift",
		"upgrade":         "upgrade",
		"receipts":        "receipts",
		"record-pr":       "record-pr",
		"starter":         "starter",
		"starter-export":  "starter-export",
		"need":            "need",
		"provide":         "provide",
		"needs":           "needs",
		"deploy-from-hub": "deploy-from-hub",
		"back-to-git":     "back-to-git",
		"promote":         "promote",
	},
	"secret": {
		"set":      "set",
		"list":     "list",
		"files":    "files",
		"pull":     "pull",
		"pull-key": "pull-key",
	},
	"inbox": {
		"list":    "waiting",
		"approve": "approve",
		"refuse":  "refuse",
		"review":  "review-orders",
	},
	"local": {
		"start":      "install",
		"stop":       "stop",
		"status":     "status",
		"open":       "open",
		"uninstall":  "uninstall",
		"push":       "local-push",
		"connect":    "connect",
		"offer":      "offer",
		"offers":     "offers",
		"copy":       "copy",
		"to-hub":     "to-hub",
		"staging":    "staging",
		"start-from": "start-from",
		"key":        "key",
		"handover":   "handover",
		"get":        "get",
		"shim":       "shim",
	},
}

// coreCubCommands are commands belonging to full `cub` (Local or Remote Hub).
var coreCubCommands = map[string]bool{
	"space":          true,
	"unit":           true,
	"variant":        true,
	"release":        true,
	"audit":          true,
	"draft":          true,
	"helm":           true,
	"argo":           true,
	"auth":           true,
	"context":        true,
	"worker":         true,
	"target":         true,
	"server":         true,
	"serviceaccount": true,
	"function":       true,
	"changeorder":    true,
	"changeset":      true,
	"plugin":         true,
	"cluster":        true,
	"link":           true,
	"tag":            true,
	"filter":         true,
	"view":           true,
	"trigger":        true,
	"invocation":     true,
	"organization":   true,
	"org":            true,
	"user":           true,
	"group":          true,
	"run":            true,
	"login":          true,
	"logout":         true,
	"version":        true,
}

// CanonicalNouns returns the 6 canonical CLI noun groups in stage order.
// ("inbox" remains registered in nounVerbs as a silent backwards-compatible alias.)
func CanonicalNouns() []string {
	return []string{"env", "bundle", "agent", "repo", "secret", "local"}
}

// NounHelp returns the per-noun help text for one of the 7 canonical nouns.
func NounHelp(noun string) (string, bool) {
	h, ok := nounHelps[noun]
	return h, ok
}

func isHelpArg(s string) bool {
	return s == "--help" || s == "-h" || s == "help"
}

func agentCommandDidYouMean(verb string) string {
	switch strings.ToLower(strings.TrimSpace(verb)) {
	case "init", "install", "on", "enable", "start":
		return `"cub agent setup" (or "cub agent claude")`
	case "diff", "log", "history", "show":
		return `"cub agent changes" (or "cub agent why <KEY>")`
	case "reset", "revert":
		return `"cub agent undo --dry-run"`
	case "off", "disable", "stop", "pause", "kill":
		return `"cub agent halt"`
	case "unhalt", "unpause", "continue":
		return `"cub agent resume"`
	case "locks":
		return `"cub agent lock --list"`
	case "export", "pr":
		return `"cub agent changes --export-md -"`
	case "stories", "demo", "play", "tour":
		return `"cub agent story"`
	case "starters", "template", "templates":
		return `"cub agent starter"`
	case "sync", "promote", "cloud":
		return `"cub agent push"`
	case "env", "send":
		return `"cub agent share"`
	default:
		return ""
	}
}

func hasInteractiveApproveFlag(args []string) bool {
	for _, a := range args {
		switch a {
		case "--tui", "--gui", "--web":
			return true
		}
	}
	return false
}

// ResolveNoun translates top-level CLI args into a NounRoute.
// It supports:
//   - empty / --help / -h / help -> concise 7-noun TopLevelHelp
//   - mini ... -> 100% backwards-compatible mini dispatch
//   - <noun> [help|--help|-h] -> per-noun help
//   - <noun> <verb> ... -> translated miniArgs (or local shim)
//   - core cub commands -> transparent forward or 1-line guidance
func ResolveNoun(args []string) (NounRoute, error) {
	if len(args) == 0 || isHelpArg(args[0]) {
		if len(args) >= 2 && args[0] == "help" {
			if h, ok := nounHelps[args[1]]; ok {
				return NounRoute{Kind: RouteNounHelp, Noun: args[1], Help: h}, nil
			}
			if args[1] == "mini" {
				return NounRoute{Kind: RouteMini, MiniArgs: []string{"--help"}}, nil
			}
		}
		return NounRoute{Kind: RouteTopHelp, Help: TopLevelHelp}, nil
	}

	first := args[0]
	if first == "--version" || first == "-v" {
		return NounRoute{Kind: RouteVersion, Help: "confighub-plugin " + Version + "\n"}, nil
	}
	if first == "mini" {
		return NounRoute{Kind: RouteMini, MiniArgs: append([]string(nil), args[1:]...)}, nil
	}
	if first == "attach" {
		return NounRoute{Kind: RouteMini, Noun: "repo", MiniArgs: append([]string{"attach"}, args[1:]...)}, nil
	}
	if first == "variant" && len(args) >= 2 && args[1] == "approve" && hasInteractiveApproveFlag(args[2:]) {
		return NounRoute{Kind: RouteMini, Noun: "variant", MiniArgs: append([]string{"approve"}, args[2:]...)}, nil
	}

	if verbs, isNoun := nounVerbs[first]; isNoun {
		if len(args) < 2 || isHelpArg(args[1]) {
			return NounRoute{Kind: RouteNounHelp, Noun: first, Help: nounHelps[first]}, nil
		}
		verb := args[1]
		rest := args[2:]
		mapped, ok := verbs[verb]
		if !ok {
			if first == "agent" {
				if hint := agentCommandDidYouMean(verb); hint != "" {
					return NounRoute{}, fmt.Errorf("unknown \"cub agent\" command %q — did you mean %s? (run \"cub agent --help\")", verb, hint)
				}
			}
			return NounRoute{}, fmt.Errorf("unknown %q command %q; run \"cub %s --help\"", "cub "+first, verb, first)
		}

		switch first {
		case "bundle":
			return NounRoute{
				Kind:     RouteMini,
				Noun:     first,
				MiniArgs: append([]string{"bundle", mapped}, rest...),
			}, nil
		case "secret":
			if mapped == "pull" || mapped == "pull-key" {
				return NounRoute{
					Kind:     RouteMini,
					Noun:     first,
					MiniArgs: append([]string{mapped}, rest...),
				}, nil
			}
			return NounRoute{
				Kind:     RouteMini,
				Noun:     first,
				MiniArgs: append([]string{"secret", mapped}, rest...),
			}, nil
		case "agent":
			if verb == "why" {
				return resolveAgentWhy(rest)
			}
			if verb == "unlock" {
				if len(rest) == 0 || isHelpArg(rest[0]) {
					return NounRoute{
						Kind:     RouteNounHelp,
						Noun:     first,
						Help:     "cub agent unlock KEY [--dir DIR] [--space SPACE]\n  Lift a previously locked setting KEY so agents may edit it again.\n  Alias for: cub agent lock --unlock KEY\n",
					}, nil
				}
				return NounRoute{
					Kind:     RouteMini,
					Noun:     first,
					MiniArgs: append([]string{"lock", "--unlock"}, rest...),
				}, nil
			}
			if verb == "claude" || verb == "codex" || verb == "agy" {
				miniArgs := make([]string, 0, 3+len(rest))
				miniArgs = append(miniArgs, "agent-run", "--auto-space", verb)
				miniArgs = append(miniArgs, rest...)
				return NounRoute{
					Kind:     RouteMini,
					Noun:     first,
					MiniArgs: miniArgs,
				}, nil
			}
			return NounRoute{
				Kind:     RouteMini,
				Noun:     first,
				MiniArgs: append([]string{mapped}, rest...),
			}, nil
		case "local":
			if verb == "shim" {
				return NounRoute{
					Kind:     RouteShim,
					Noun:     first,
					ShimArgs: append([]string(nil), rest...),
				}, nil
			}
			return NounRoute{
				Kind:     RouteMini,
				Noun:     first,
				MiniArgs: append([]string{mapped}, rest...),
			}, nil
		default:
			return NounRoute{
				Kind:     RouteMini,
				Noun:     first,
				MiniArgs: append([]string{mapped}, rest...),
			}, nil
		}
	}

	if coreCubCommands[first] {
		return NounRoute{
			Kind:     RouteCoreCub,
			CoreArgs: append([]string(nil), args...),
		}, nil
	}

	return NounRoute{Kind: RouteUnknown}, fmt.Errorf("unknown command %q; run \"cub --help\" to see available commands", first)
}

// changesValueFlags are flags on `changes` that take a following argument
// when not written with `=`.
var changesValueFlags = map[string]bool{
	"dir":             true,
	"session":         true,
	"hub-suggestions": true,
	"arrival":         true,
	"arrival-fetch":   true,
	"mode":            true,
	"limit":           true,
	"prices":          true,
	"why":             true,
	"vercel":          true,
	"export-md":       true,
	"export-html":     true,
	"upload-diff":     true,
	"ttl":             true,
}

func resolveAgentWhy(rest []string) (NounRoute, error) {
	if len(rest) == 0 {
		return NounRoute{}, fmt.Errorf("name the setting: cub agent why KEY [--dir DIR] [--card] [--repo]")
	}
	if len(rest) == 1 && isHelpArg(rest[0]) {
		return NounRoute{Kind: RouteNounHelp, Noun: "agent", Help: agentWhyHelp}, nil
	}
	for _, a := range rest {
		if a == "--help" || a == "-h" {
			return NounRoute{Kind: RouteNounHelp, Noun: "agent", Help: agentWhyHelp}, nil
		}
		if a == "--why" || strings.HasPrefix(a, "--why=") || a == "-why" || strings.HasPrefix(a, "-why=") {
			return NounRoute{
				Kind:     RouteMini,
				Noun:     "agent",
				MiniArgs: append([]string{"changes"}, rest...),
			}, nil
		}
	}

	var key string
	var other []string
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if afterDoubleDash {
			if key == "" {
				key = a
			} else {
				other = append(other, a)
			}
			continue
		}
		if a == "--" {
			afterDoubleDash = true
			continue
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			other = append(other, a)
			if !strings.Contains(a, "=") {
				name := strings.TrimLeft(a, "-")
				if changesValueFlags[name] && i+1 < len(rest) {
					i++
					other = append(other, rest[i])
				}
			}
			continue
		}
		if key == "" {
			key = a
		} else {
			other = append(other, a)
		}
	}
	if key == "" {
		return NounRoute{}, fmt.Errorf("name the setting: cub agent why KEY [--dir DIR] [--card] [--repo]")
	}
	miniArgs := make([]string, 0, 3+len(other))
	miniArgs = append(miniArgs, "changes", "--why", key)
	miniArgs = append(miniArgs, other...)
	return NounRoute{
		Kind:     RouteMini,
		Noun:     "agent",
		MiniArgs: miniArgs,
	}, nil
}

// RunPluginCLI is the top-level entrypoint for cmd/confighub-plugin.
func RunPluginCLI(args []string) error {
	return runCLI(args, Plugin, os.Stdout)
}

func runCLI(args []string, dispatch func([]string) error, out io.Writer) error {
	route, err := ResolveNoun(args)
	if err != nil {
		return err
	}
	switch route.Kind {
	case RouteTopHelp, RouteNounHelp:
		fmt.Fprint(out, route.Help)
		if len(os.Args) > 0 {
			if note := standaloneCubNote(os.Args[0], os.Getenv("PATH")); note != "" {
				fmt.Fprint(out, note)
			}
		}
		return nil
	case RouteVersion:
		fmt.Fprint(out, route.Help)
		return nil
	case RouteShim:
		return RunLocalShim(route.ShimArgs, out)
	case RouteCoreCub:
		return dispatchCoreCubTo(route.CoreArgs, out)
	case RouteMini:
		return dispatch(route.MiniArgs)
	default:
		return fmt.Errorf("unknown command %q; run \"cub --help\"", args[0])
	}
}

// dispatchCoreCub forwards core `cub` commands to an installed real `cub`
// binary when present (avoiding self-exec loops), or returns the 1-line
// Local/Remote Hub guidance message when no `cub` binary is installed.
func dispatchCoreCub(args []string) error {
	return dispatchCoreCubTo(args, os.Stdout)
}

func dispatchCoreCubTo(args []string, out io.Writer) error {
	self, _ := resolvedSelfExecutable()
	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cfg = filepath.Join(home, ".confighub")
		}
	}
	if len(args) > 0 && args[0] == "server" && os.Getenv("CUB_NO_LOCAL_HUB") == "1" {
		// Allow stopping/uninstalling an existing local hub, but refuse starting/installing one.
		allowTeardown := len(args) >= 3 && args[1] == "local" && (args[2] == "stop" || args[2] == "uninstall")
		if !allowTeardown {
			return errors.New("Local Hub is disabled in this environment (CUB_NO_LOCAL_HUB=1); use Cloud Hub instead (cub auth login && cub agent push --cloud)")
		}
	}
	if cubBin := findRealCub(self, os.Getenv("PATH"), cfg); cubBin != "" {
		return execCoreCub(cubBin, args)
	}
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintf(out, "cub %s (Zero Hub MIT plugin)\n", Version)
		return nil
	}
	// Progressive installation: when a user runs `cub server ...`, `cub auth ...`,
	// `cub secret ...`, or another full-Hub command on a fresh <7 MB install,
	// progressively install real `cub` (+ server/secret plugin) in an interactive
	// human terminal, clean up the bootstrap shim, and exec the command seamlessly.
	needServer := len(args) > 0 && args[0] == "server"
	needSecret := len(args) > 0 && args[0] == "secret"
	if cubBin, err := ensureOpenSourceTools(cfg, needServer, needSecret, out); err == nil && cubBin != "" {
		removeBootstrapShimIfOwned(self)
		return execCoreCub(cubBin, args)
	} else if err != nil {
		return err
	}
	return errors.New(CoreHubGuidance)
}

var execCoreCub = func(cubBin string, args []string) error {
	return syscall.Exec(cubBin, append([]string{cubBin}, args...), os.Environ())
}

// removeBootstrapShimIfOwned cleans up ~/.local/bin/cub only when it is a
// symlink pointing directly at our plugin binary (never touching a real cub).
func removeBootstrapShimIfOwned(selfPath string) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || selfPath == "" {
		return
	}
	target := filepath.Join(home, ".local", "bin", "cub")
	fi, err := os.Lstat(target)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return
	}
	if sameExecutable(target, selfPath) {
		_ = os.Remove(target)
	}
}

func resolvedSelfExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real, nil
	}
	return filepath.Abs(exe)
}

// standaloneCubNote returns a 1-line orientation hint when help is printed by
// the standalone confighub binary on a machine where "cub" is not on PATH yet.
// All help lines stay canonical "cub ...", while fresh Homebrew/Codex users
// immediately see how to run Zero Hub commands without hitting "cub: not found".
func standaloneCubNote(argv0, pathEnv string) string {
	base := filepath.Base(argv0)
	if !strings.HasPrefix(base, "confighub") || strings.HasSuffix(base, ".test") {
		return ""
	}
	if hasCubOnPath(pathEnv) {
		return ""
	}
	return fmt.Sprintf("\nNote: \"cub\" is not on PATH yet — run \"%s agent setup\" (and add ~/.local/bin to PATH) to enable \"cub\" everywhere.\n", base)
}

func hasCubOnPath(pathEnv string) bool {
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		if runnable(filepath.Join(dir, "cub")) {
			return true
		}
	}
	return false
}

// findRealCub locates a genuine `cub` executable on pathEnv or in an installed
// confighub-mini package under cfg, skipping any binary that resolves to selfPath.
func findRealCub(selfPath, pathEnv, cfg string) string {
	// 1. Check $PATH for a real cub binary distinct from selfPath.
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, "cub")
		if !runnable(cand) {
			continue
		}
		if sameExecutable(cand, selfPath) {
			continue
		}
		return cand
	}
	// 2. Check sibling bin/cub (when running from an unpacked confighub-mini package).
	if selfPath != "" {
		sib := filepath.Join(filepath.Dir(selfPath), "cub")
		if runnable(sib) && !sameExecutable(sib, selfPath) {
			return sib
		}
	}
	// 3. Check standard CUB_CONFIG/bin/cub and installed confighub-mini package in CUB_CONFIG.
	if cfg != "" {
		if cfgCub := filepath.Join(cfg, "bin", "cub"); runnable(cfgCub) && !sameExecutable(cfgCub, selfPath) {
			return cfgCub
		}
		if app := installedProgram(cfg); app != "" {
			pkgCub := filepath.Join(filepath.Dir(app), "cub")
			if runnable(pkgCub) && !sameExecutable(pkgCub, selfPath) {
				return pkgCub
			}
		}
	}
	return ""
}

// findCubBinary locates a real `cub` binary for hub-client commands, checking
// $PATH, sibling/CUB_CONFIG locations, and standard install paths
// (~/.local/bin/cub, /opt/homebrew/bin/cub, /usr/local/bin/cub) when PATH is
// populated, while never returning self.
func findCubBinary(cfg string) string {
	self, _ := resolvedSelfExecutable()
	pathEnv := os.Getenv("PATH")
	if cubBin := findRealCub(self, pathEnv, cfg); cubBin != "" {
		return cubBin
	}
	if pathEnv == "" || pathEnv == "/nonexistent-empty-path" {
		return ""
	}
	var cands []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cands = append(cands, filepath.Join(home, ".local", "bin", "cub"))
	}
	cands = append(cands, "/opt/homebrew/bin/cub", "/usr/local/bin/cub")
	for _, cand := range cands {
		if runnable(cand) && !sameExecutable(cand, self) {
			return cand
		}
	}
	return ""
}

// cubServerInstalled reports whether the official confighub/cub-server plugin
// is already installed under cfg/plugins/server.
func cubServerInstalled(cfg string) bool {
	if cfg == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(cfg, "plugins", "server"))
	return err == nil
}

// cubServerLocalArgs maps Local Hub lifecycle commands to Jesper's official
// confighub/cub-server plugin ("cub server local <subcmd> [flags]").
// Returns (nil, false, nil) when args[0] is not a Local Hub lifecycle verb.
func cubServerLocalArgs(args []string) ([]string, bool, error) {
	if len(args) == 0 {
		return nil, false, nil
	}
	switch args[0] {
	case "install", "start":
		return append([]string{"up"}, args[1:]...), true, nil
	case "stop":
		return append([]string{"down"}, args[1:]...), true, nil
	case "status":
		// "cub repo status APP" passes an app name positional arg, whereas
		// "cub local status" takes no positional arg (only flags like -o json).
		for i := 1; i < len(args); i++ {
			a := args[i]
			if a == "-o" || a == "--output" || a == "--format" {
				i++
				continue
			}
			if !strings.HasPrefix(a, "-") {
				return nil, false, nil
			}
		}
		return append([]string{"status"}, args[1:]...), true, nil
	case "open":
		return append([]string{"open"}, args[1:]...), true, nil
	case "uninstall":
		deleteData := false
		var rest []string
		for _, a := range args[1:] {
			if a == "--delete-data" || a == "--purge" {
				deleteData = true
				continue
			}
			if a == "-h" || a == "--help" || a == "help" {
				return []string{"down", "--help"}, true, nil
			}
			rest = append(rest, a)
		}
		if !deleteData {
			return nil, true, fmt.Errorf("cub local uninstall deletes the local hub and its data; pass --delete-data (delegates to \"cub server local down --purge\")")
		}
		return append([]string{"down", "--purge"}, rest...), true, nil
	default:
		return nil, false, nil
	}
}

// ensureCubServerPlugin locates real `cub` and installs `confighub/cub-server`
// if the `server` plugin is not already present under cfg/plugins/server.
func ensureCubServerPlugin(cfg string) (string, error) {
	cubBin := findCubBinary(cfg)
	if cubBin == "" {
		return "", nil
	}
	if !cubServerInstalled(cfg) {
		installCmd := exec.Command(cubBin, "plugin", "install", "server")
		installCmd.Env = append(withoutEnv(os.Environ(), "CUB_CONFIG"), "CUB_CONFIG="+cfg)
		installCmd.Stdout, installCmd.Stderr, installCmd.Stdin = os.Stdout, os.Stderr, os.Stdin
		if err := installCmd.Run(); err != nil {
			return "", fmt.Errorf("install confighub/cub-server: %w", err)
		}
	}
	return cubBin, nil
}

// execCubServerLocal delegates a Local Hub lifecycle command directly to the
// official confighub/cub-server plugin via syscall.Exec. Read-only and
// tear-down verbs (status, stop, uninstall, open) NEVER download or install
// confighub/cub-server if it is not already installed.
func execCubServerLocal(cfg string, args []string) {
	execCubServerLocalTo(cfg, args, os.Stdout)
}

func execCubServerLocalTo(cfg string, args []string, out io.Writer) {
	subArgs, ok, err := cubServerLocalArgs(args)
	if !ok {
		return
	}
	check(err)
	if os.Getenv("CUB_NO_LOCAL_HUB") == "1" && args[0] != "stop" && args[0] != "uninstall" {
		fail("Local Hub is disabled in this environment (CUB_NO_LOCAL_HUB=1); use Cloud Hub instead (cub auth login && cub agent push --cloud)")
	}
	cubBin := findCubBinary(cfg)
	installed := cubServerInstalled(cfg)

	switch args[0] {
	case "status":
		if !installed {
			if cubBin == "" {
				fmt.Fprintf(out, "Local Hub is not installed (cub CLI not found).\nTo install and start a Local Hub, %s, then run:\n  cub plugin install server && cub server local up\n", cubInstallGuidance)
				return
			}
			fmt.Fprintln(out, "Local Hub is not installed (confighub/cub-server plugin not found).")
			fmt.Fprintln(out, "Install and start it with: cub plugin install server && cub server local up")
			return
		}
	case "stop":
		if !installed {
			fmt.Fprintln(out, "No Local Hub is installed (confighub/cub-server plugin not found). Nothing to stop.")
			return
		}
	case "uninstall":
		if !installed {
			fmt.Fprintln(out, "No Local Hub is installed (confighub/cub-server plugin not found). Nothing to remove.")
			return
		}
	case "open":
		if !installed {
			if cubBin == "" {
				fail("cub local open requires a Local Hub: %s, then run \"cub plugin install server && cub server local up\"", cubInstallGuidance)
			}
			fail("Local Hub is not installed: run \"cub plugin install server && cub server local up\" first")
		}
	default:
		// install / start: ensure real `cub` + `confighub/cub-server` progressively
		// (asking "Install ConfigHub open source tools? [y/N]" on an interactive terminal).
		cubBin, err = ensureOpenSourceTools(cfg, true, false, out)
		check(err)
	}

	if cubBin == "" {
		fail("cub local %s uses the official confighub/cub-server plugin: %s, then run \"cub plugin install server && cub server local %s\"", args[0], cubInstallGuidance, strings.Join(subArgs, " "))
	}
	execArgs := append([]string{cubBin, "server", "local"}, subArgs...)
	check(syscall.Exec(cubBin, execArgs, os.Environ()))
}

func sameExecutable(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, errA := filepath.EvalSymlinks(a)
	if errA != nil {
		ra, _ = filepath.Abs(a)
	}
	rb, errB := filepath.EvalSymlinks(b)
	if errB != nil {
		rb, _ = filepath.Abs(b)
	}
	return ra != "" && ra == rb
}

// RunLocalShim implements `cub local shim`, safely symlinking ~/.local/bin/cub
// to this binary ONLY when no real `cub` binary exists on $PATH.
func RunLocalShim(args []string, w io.Writer) error {
	self, err := resolvedSelfExecutable()
	if err != nil {
		return fmt.Errorf("cannot locate current executable: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("cannot determine home directory: %w", err)
	}
	return runLocalShim(args, self, home, os.Getenv("PATH"), w)
}

func runLocalShim(args []string, selfPath, homeDir, pathEnv string, w io.Writer) error {
	flags := words.NewFlags("local shim")
	dir := flags.String("dir", filepath.Join(homeDir, ".local", "bin"), "directory to place the cub symlink")
	remove := flags.Bool("remove", false, "remove the cub symlink (only if it points to this plugin)")
	dryRun := flags.Bool("dry-run", false, "show what would change without modifying files")
	status := flags.Bool("status", false, "show whether cub on $PATH is a real binary, a shim, or missing")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	target := filepath.Join(*dir, "cub")
	realCub := findRealCub(selfPath, pathEnv, "")

	if *status {
		if realCub != "" {
			fmt.Fprintf(w, "cub: real binary at %s (no shim needed)\n", realCub)
			return nil
		}
		if fi, err := os.Lstat(target); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 && sameExecutable(target, selfPath) {
				fmt.Fprintf(w, "cub: shim at %s -> %s\n", target, selfPath)
				return nil
			}
			fmt.Fprintf(w, "cub: existing file at %s (not a ConfigHub plugin shim)\n", target)
			return nil
		}
		fmt.Fprintf(w, "cub: not found on $PATH (run \"cub local shim\" to link %s)\n", target)
		return nil
	}

	if *remove {
		fi, err := os.Lstat(target)
		if os.IsNotExist(err) {
			fmt.Fprintf(w, "No cub shim at %s.\n", target)
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink == 0 || !sameExecutable(target, selfPath) {
			return fmt.Errorf("refusing to remove %s: it is not a symlink to this ConfigHub binary", target)
		}
		if *dryRun {
			fmt.Fprintf(w, "Would remove shim %s -> %s\n", target, selfPath)
			return nil
		}
		if err := os.Remove(target); err != nil {
			return err
		}
		fmt.Fprintf(w, "Removed cub shim at %s.\n", target)
		return nil
	}

	// Never clobber a real cub binary on $PATH.
	if realCub != "" {
		fmt.Fprintf(w, "Real cub already installed at %s — leaving $PATH untouched.\n", realCub)
		return nil
	}

	// Check existing entry at target path even if dir is not yet in $PATH.
	if fi, err := os.Lstat(target); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 && sameExecutable(target, selfPath) {
			fmt.Fprintf(w, "cub shim already linked at %s -> %s\n", target, selfPath)
			return nil
		}
		return fmt.Errorf("refusing to overwrite existing %s (not a ConfigHub plugin shim)", target)
	} else if !os.IsNotExist(err) {
		return err
	}

	if *dryRun {
		fmt.Fprintf(w, "Would symlink %s -> %s\n", target, selfPath)
		return nil
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}
	if err := os.Symlink(selfPath, target); err != nil {
		return err
	}
	fmt.Fprintf(w, "Linked %s -> %s\n", target, selfPath)
	if !dirInPath(*dir, pathEnv) {
		fmt.Fprintf(w, "Add to PATH: export PATH=\"%s:$PATH\"\n", *dir)
	}
	return nil
}

func dirInPath(dir, pathEnv string) bool {
	want := filepath.Clean(dir)
	for _, p := range filepath.SplitList(pathEnv) {
		if p != "" && filepath.Clean(p) == want {
			return true
		}
	}
	return false
}
