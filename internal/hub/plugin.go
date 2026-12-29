package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"

	"github.com/confighubai/confighub-mini-plugin/internal/bundle"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// Plugin runs "bin/confighub mini ARGS" (and all 7 canonical `cub <noun> <verb>`
// groups via RunPluginCLI): Zero Hub commands, hooks, and all MIT Go hub-client
// commands run directly in-process against any active Local Hub (managed by
// official confighub/cub-server) or Cloud Hub (`cub auth login`). Local Hub
// server lifecycle delegates exclusively to `cub server local`.
func Plugin(args []string) error {
	return attempt(func() {
		if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
			fmt.Print(miniHelp)
			return
		}
		if len(args) == 2 && args[0] == "preview" && args[1] == "--status" {
			if handled, err := promote.RegisteredPreviewStatus(os.Stdout); handled {
				check(err)
				return
			}
		}
		pkg := filepath.Dir(filepath.Dir(must(filepath.EvalSymlinks(must(os.Executable())))))
		if args[0] != "copy" && pluginCommand(pkg, args) {
			return
		}
		handToPackage(pkg, args)
	})
}

// pluginCommand runs the commands both programs carry, and says whether args
// named one.
func pluginCommand(pkg string, args []string) bool {
	switch args[0] {
	case "hook":
		// Called by Claude Code / Codex / Antigravity for each event. It needs
		// no hub, starts none, and never fails. Background sub-modes stay silent
		// when CUB_MINI_RECORD=0, while live PreToolUse calls still pass into
		// journal hooks so ~/.confighub/halt always stops agents.
		if len(args) == 4 && args[1] == "preview-download" {
			return true
		}
		if len(args) == 4 && args[1] == "keep" {
			if !journal.Recording() {
				return true
			}
			keepChanges(pkg, args[2], args[3])
			return true
		}
		if len(args) == 4 && args[1] == "cost" {
			if !journal.Recording() {
				return true
			}
			sendCost(args[2], args[3])
			return true
		}
		if len(args) == 5 && args[1] == "pr" {
			if !journal.Recording() {
				return true
			}
			journal.WritePR(args[2], args[3], args[4])
			return true
		}
		if len(args) == 2 && args[1] == "--agy" {
			journal.AntigravityHook(os.Stdin, os.Stdout)
			return true
		}
		agentHook(pkg, os.Stdin, os.Stdout, len(args) == 2 && args[1] == "--codex")
		return true
	case "changes":
		if handled, err := arrivalSetting(pkg, args[1:], os.Stdout); handled {
			check(err)
			return true
		}
		check(journal.Changes(args[1:], os.Stdout))
		return true
	case "card":
		check(journal.StatusCard(args[1:], os.Stdout))
		return true
	case "scan":
		check(journal.Scan(args[1:], os.Stdout))
		return true
	case "bundle":
		check(bundle.Run(args[1:]))
		return true
	case "lock":
		check(journal.FieldLocks(args[1:], os.Stdout))
		return true
	case "pull-locks":
		check(PullLocksFromHub(args[1:], os.Stdout))
		return true
	case "undo":
		check(journal.Undo(args[1:], os.Stdout))
		return true
	case "exec":
		check(execWithWaitingSync(pkg, args[1:], os.Stdout))
		return true
	case "shell":
		check(shellWithWaitingSync(pkg, args[1:], os.Stdout))
		return true
	case "agent-auth":
		check(journal.AgentAuth(args[1:], os.Stdout))
		return true
	case "agent-status":
		check(journal.AgentStatus(args[1:], os.Stdout))
		return true
	case "agent-run":
		check(AgentRun(args[1:], os.Stdin, os.Stdout, os.Stderr))
		return true
	case "agent-connect":
		check(AgentConnect(args[1:], os.Stdout))
		return true
	case "agent-starter":
		check(agentStarter(args[1:], os.Stdout))
		return true
	case "agent-story":
		check(AgentStory(args[1:], os.Stdin, os.Stdout, os.Stderr))
		return true
	case "agent-sandbox":
		check(AgentSandbox(args[1:], os.Stdin, os.Stdout, os.Stderr))
		return true
	case "local-push":
		check(RunLocalPush(args[1:], os.Stdout))
		return true
	case "share-env":
		check(journal.ShareEnvIO(args[1:], os.Stdin, os.Stdout, os.Stderr))
		return true
	case "env-join":
		check(journal.EnvJoin(args[1:], os.Stdout))
		return true
	case "starter-export":
		check(journal.StarterExport(args[1:], os.Stdout))
		return true
	case "attach":
		check(journal.Attach(args[1:], os.Stdout))
		return true
	case "review":
		check(journal.Review(args[1:], os.Stdout))
		return true
	case "record-pr":
		check(recordPR(packageCub(pkg), args[1:], os.Stdout))
		return true
	case "deliver":
		if isZeroHubHostCompare(args[1:]) {
			check(compareHosts(args[1:], os.Stdout))
			return true
		}
		return false
	case "drift":
		check(journal.Drift(args[1:], os.Stdout))
		return true
	case "codex-setup":
		check(journal.CodexSetup(args[1:], os.Stdout))
		return true
	case "agent-setup":
		check(journal.AgentSetup(args[1:], os.Stdout))
		return true
	case "agent-test":
		check(journal.AgentTest(args[1:], os.Stdout))
		return true
	case "mcp":
		check(journal.ServeMCP(args[1:], os.Stdin, os.Stdout, journal.MCPConfig{
			Version: Version,
			PreviewStatus: func(dir string) (bool, string, error) {
				var buf bytes.Buffer
				handled, err := promote.RegisteredPreviewStatusInDir(dir, &buf)
				return handled, buf.String(), err
			},
		}))
		return true
	case "keep-preview":
		check(keepLocalPreview(args[1:], os.Stdout))
		return true
	case "get":
		getMini(args[1:])
		return true
	case "inventory":
		check(journal.Inventory(args[1:], os.Stdout))
		return true
	case "permissions":
		check(journal.Permissions(args[1:], os.Stdout))
		return true
	case "checks":
		check(journal.Checks(args[1:], os.Stdout))
		return true
	case "to-hub":
		check(toHub(args[1:]))
		return true
	case "staging", "start-from":
		check(appJob(args[0], args[1:], os.Stdout))
		return true
	case "halt":
		check(haltAgents(func() string { return packageCub(pkg) }, args[1:]))
		return true
	case "resume":
		check(resumeAgents(args[1:]))
		return true
	case "preview-run":
		// Started by preview to supervise the running app process.
		check(promote.SuperviseApp(args[1:]))
		return true
	default:
		return false
	}
}

// ociCopy says whether a copy publishes to or reads from an OCI reference,
// which only the package's program can do.
func ociCopy(args []string) bool {
	for _, a := range args[1:] {
		for _, f := range []string{"--to-oci", "--from-oci"} {
			if a == f || len(a) > len(f) && a[:len(f)+1] == f+"=" {
				return true
			}
		}
	}
	return false
}

// handToPackage runs a hub-backed command: Local Hub lifecycle commands
// (start/install/stop/status/open/uninstall) always delegate directly to the
// official confighub/cub-server plugin ("cub server local up|down|status|open|down --purge").
// If a legacy confighub-mini package is installed in cfg, hub commands continue
// handing off to it; otherwise all MIT hub-client commands run directly
// in-process using the user's `cub` binary against whichever hub is active.
func handToPackage(pkg string, args []string) {
	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		cfg = filepath.Join(must(os.UserHomeDir()), ".confighub")
		// What cub tells a plugin it runs, so that a command that needs to
		// know which cub configuration is the person's finds it.
		check(os.Setenv("CUB_CONFIG", cfg))
	}
	if _, ok, _ := cubServerLocalArgs(args); ok {
		execCubServerLocal(cfg, args)
		return
	}
	if app := installedProgram(cfg); app != "" {
		require(regexp.MustCompile(`(?m)^  cub mini `+regexp.QuoteMeta(args[0])+`(\s|$)`).MatchString(miniHelp), "unknown command %q; see cub mini help", args[0])
		contextAsCubSays(cfg, app)
		check(syscall.Exec(app, append([]string{app, "mini"}, args...), os.Environ()))
		return
	}
	runPluginHubCommand(pkg, cfg, args)
}

func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

// isUnconfiguredDefaultContext reports whether ctxName in cfg is the default
// unauthenticated context that cub creates automatically on first run.
func isUnconfiguredDefaultContext(cubBin, cfg, ctxName string) bool {
	args := []string{"context", "get", "-o", "json"}
	if ctxName != "" {
		args = append([]string{"--context", ctxName}, args...)
	}
	out, err := plainCub(cubBin, cfg, args...)
	if err != nil {
		return false
	}
	var c M
	if json.Unmarshal(out, &c) != nil {
		return false
	}
	coord := object(c["coordinate"])
	made := strings.HasPrefix(str(object(c["metadata"])["description"]), "Default context created by cub")
	return made && str(coord["user"]) == "" && str(coord["organizationID"]) == ""
}

// withHubHint appends actionable Local Hub / Cloud Hub setup guidance when a
// hub command fails because no hub is reachable or authenticated.
func withHubHint(err error) error {
	if err == nil {
		return nil
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "connection refused") ||
		strings.Contains(s, "dial tcp") ||
		strings.Contains(s, "no such host") ||
		strings.Contains(s, "cub_config and cub_context must say which hub to use") ||
		strings.Contains(s, "not authenticated") ||
		strings.Contains(s, "not logged in") ||
		strings.Contains(s, "unauthorized") ||
		strings.Contains(s, "no context") {
		return fmt.Errorf("%w\nTo connect to a hub, %s", err, noHubGuidance)
	}
	return err
}

// runPluginHubCommand executes MIT hub-client commands directly in-process
// using the user's `cub` binary against any active Local Hub or Cloud Hub.
// It carries zero embedded ConfigHub server or PostgreSQL lifecycle code.
func runPluginHubCommand(pkg, cfg string, args []string) {
	cmd := args[0]
	switch cmd {
	case "key":
		if len(args) == 2 && (args[1] == "--help" || args[1] == "-h" || args[1] == "help") {
			fmt.Println("cub local key NAME: makes an Ed25519 key pair in CUB_CONFIG/keys/NAME.jwk, never over one that is there, and prints only its public half, to register with cub serviceaccount key add.")
			return
		}
		require(len(args) == 2 && !strings.HasPrefix(args[1], "-"), "name the key: cub local key NAME")
		keyCommand(cfg, args[1])
		return
	case "require-approval":
		if hasHelpFlag(args[1:]) {
			fmt.Print(requireApprovalHelp)
			return
		}
	case "handover":
		fail("cub local handover applies to legacy confighub-mini hubs; manage official cub-server hubs with \"cub server local\"")
	case "adopt", "copies", "try", "preview", "tries", "check", "upload", "set",
		"pull", "pull-key", "secret", "need", "provide", "needs",
		"waiting", "review-orders", "approve", "deliver", "refuse", "ask",
		"deploy-from-hub", "back-to-git", "status", "receipts", "rollback",
		"upgrade", "starter", "reach", "revoke-agent", "offer", "offers",
		"connect", "promote", "copy":
	default:
		require(false, "unknown command %q; see cub mini help", cmd)
	}

	what := "cub mini " + cmd
	if cmd == "copy" && ociCopy(args) {
		what = "cub mini copy to or from an OCI reference"
	}

	// Delegate `cub secret list` cleanly to official confighub/cub-secret (offering
	// progressive install of ConfigHub open source tools when missing on a TTY).
	if cmd == "secret" && len(args) >= 2 && args[1] == "list" && !hasHelpFlag(args[1:]) {
		cubBin, err := ensureOpenSourceTools(cfg, false, true, os.Stderr)
		if err == nil && cubBin != "" && cubSecretInstalled(cfg) {
			check(syscall.Exec(cubBin, append([]string{cubBin, "secret"}, args[1:]...), os.Environ()))
		}
	}

	cub := findCubBinary(cfg)
	dryRecordCopy := cmd == "copy" && hasArg(args, "--from-record") && hasArg(args, "--dry-run")
	// In Zero Hub mode (no active Hub yet), `cub agent rollback` should NOT trigger
	// a surprise 30 MB full-cub download — most Day-1 users typing `rollback` want
	// local config-only `cub agent undo --dry-run`.
	if cmd == "rollback" && !hasHelpFlag(args[1:]) {
		hasHub := false
		if cub != "" {
			ctxName := os.Getenv("CUB_CONTEXT")
			if ctxName == "" {
				ctxName = currentContextIn(cub, cfg)
			}
			hasHub = ctxName != "" && !isUnconfiguredDefaultContext(cub, cfg, ctxName)
		}
		if !hasHub {
			require(false, "cub agent rollback rolls back an approved Hub production release (for local uncommitted config edits, use \"cub agent undo --dry-run\"). To use Hub rollbacks, %s", noHubGuidance)
		}
	}
	if !hasHelpFlag(args[1:]) && !dryRecordCopy {
		if cub == "" {
			var err error
			cub, err = ensureOpenSourceTools(cfg, false, false, os.Stderr)
			check(err)
		}
		require(cub != "", "%s requires a ConfigHub hub and cub CLI: %s, then %s", what, cubInstallGuidance, noHubGuidance)
		if os.Getenv("CUB_CONTEXT") == "" {
			if ctxName := currentContextIn(cub, cfg); ctxName != "" {
				check(os.Setenv("CUB_CONTEXT", ctxName))
			}
		}
		ctxName := os.Getenv("CUB_CONTEXT")
		require(ctxName != "" && !isUnconfiguredDefaultContext(cub, cfg, ctxName),
			"%s requires a running ConfigHub hub: %s", what, noHubGuidance)
	}

	switch cmd {
	case "adopt":
		if commandFlag(args[1:], "agent") {
			require(agentSession() == "", "the owner prepares the agent in their own terminal")
		}
		check(guardHub(cub, args))
		session := agentSession()
		var preparePreview func(string, string) error
		if session == "Codex" && selectedLocalOwner(cub) {
			preparePreview = func(app, dir string) error {
				approval := []string{app, "--variant", "live"}
				folder, err := findAppFolder(approval, dir)
				if err != nil {
					return err
				}
				if err := promote.PrepareTry(cub, app, "preview"); err != nil {
					return err
				}
				return approvalAgent(pkg, cub, approval, app+"-agent", folder)
			}
		}
		check(withHubHint(promote.AdoptWithAgent(cub, args[1:], false, session, func(app, agent, dir string, beforeSignIn func() error) error {
			approval := []string{app, "--variant", "live"}
			folder, err := findAppFolder(approval, dir)
			if err != nil {
				return err
			}
			if err := approvalAgentAfter(pkg, cub, approval, agent, folder, beforeSignIn, true, nil); err != nil {
				return err
			}
			fmt.Println()
			_, err = askArrival(ownerConfig(), cub, "", "cub agent require-approval --agent", os.Stdin, os.Stdout, false)
			return err
		}, preparePreview)))
		carryLocalRecordAfterAdopt(cub, args[1:], os.Stdout)
	case "copies":
		check(guardHub(cub, args))
		check(withHubHint(promote.Copies(cub, args[1:])))
	case "try":
		check(guardHub(cub, args))
		check(withHubHint(promote.Try(cub, args[1:])))
	case "preview":
		check(withHubHint(promote.Preview(cub, args[1:])))
	case "tries":
		check(withHubHint(promote.Tries(cub, args[1:])))
	case "check":
		check(guardHub(cub, args))
		check(withHubHint(promote.Check(cub, args[1:])))
	case "upload":
		check(guardHub(cub, args))
		outside := promote.OutsideChanges(cub, promote.AppNamed("upload", args[1:]))
		check(withHubHint(promote.Upload(cub, args[1:])))
		outside.Say(os.Stdout)
	case "set":
		check(guardHub(cub, args))
		outside := promote.OutsideChanges(cub, promote.AppNamed("set", args[1:]))
		check(withHubHint(promote.Set(cub, args[1:])))
		outside.Say(os.Stdout)
	case "require-approval":
		check(guardHub(cub, args))
		answer, rest := takeArrivalAnswer(args[1:])
		require(answer == "" || answer == "yes" || answer == "no", "--arrival is yes or no")
		require(answer == "" || agentSession() == "", "whether a hub may start by itself is the person's answer, given in their own terminal; this runs in %s, so nothing was changed", agentSession())
		agent, rest := takeFlag(rest, "--agent")
		dir, rest := takeFlag(rest, "--dir")
		preview, rest := takeFlag(rest, "--try")
		component, variant := agentComponent(rest)
		require(preview == "" || (agent != "" && variant == "live" && promote.ValidTryName(preview)),
			"--try NAME needs --variant live --agent NAME; use lowercase letters, digits and dashes for the try")
		require(dir == "" || agent != "", "--dir names the app's folder for an agent's Claude Code settings: give it with --agent NAME")
		var folder appFolder
		if agent != "" {
			folder = must(findAppFolder(rest, dir))
		}
		outside := promote.OutsideChanges(cub, promote.AppNamed("require-approval", rest))
		check(withHubHint(promote.RequireApproval(cub, rest, agent != "")))
		if agent != "" && !contains(rest, "--dry-run") {
			if preview != "" {
				check(withHubHint(promote.PrepareTry(cub, component, preview)))
			}
			check(withHubHint(approvalAgent(pkg, cub, rest, agent, folder)))
		} else if folder.dir != "" {
			fmt.Printf("Without --dry-run, the agent's Claude Code settings go into %s.\n", filepath.Join(folder.dir, ".claude", "settings.local.json"))
		}
		if (agent != "" && !contains(rest, "--dry-run")) || answer != "" {
			fmt.Println()
			_, err := askArrival(ownerConfig(), cub, answer, "cub agent require-approval --agent", os.Stdin, os.Stdout, stdinIsTerminal())
			check(err)
		}
		outside.Say(os.Stdout)
	case "pull":
		check(withHubHint(promote.Pull(cub, args[1:])))
	case "pull-key":
		check(guardHub(cub, args))
		check(withHubHint(pullKey(cub, args[1:])))
	case "secret":
		if len(args) > 1 && args[1] == "set" {
			check(guardHub(cub, args))
		}
		check(withHubHint(promote.Secret(cub, args[1:])))
	case "need":
		check(guardHub(cub, args))
		check(withHubHint(promote.Need(cub, args[1:])))
	case "provide":
		check(guardHub(cub, args))
		check(withHubHint(promote.Provide(cub, args[1:])))
	case "needs":
		check(withHubHint(promote.Needs(cub, args[1:])))
	case "waiting":
		check(withHubHint(promote.Waiting(cub, args[1:])))
	case "review-orders":
		require(agentSession() == "", "reviewing change orders is for the owner in their own terminal")
		check(guardHub(cub, args))
		check(withHubHint(promote.ReviewOrders(cub, args[1:])))
	case "approve":
		check(guardHub(cub, args))
		check(withHubHint(promote.ApproveCarrying(cub, args[1:], agentSession())))
	case "deliver":
		check(guardHub(cub, args))
		check(withHubHint(promote.Deliver(cub, args[1:], agentSession())))
	case "refuse":
		check(guardHub(cub, args))
		check(withHubHint(promote.Refuse(cub, args[1:])))
	case "ask":
		check(guardHub(cub, args))
		check(withHubHint(promote.Ask(cub, args[1:])))
	case "deploy-from-hub":
		if commandFlag(args[1:], "approve") {
			require(agentSession() == "", "the owner approves the cutover in their own terminal")
		}
		check(guardHub(cub, args))
		check(withHubHint(promote.DeployFromHub(cub, args[1:])))
	case "back-to-git":
		check(guardHub(cub, args))
		stop, err := promote.BackToGit(cub, args[1:])
		check(withHubHint(err))
		if stop {
			fmt.Println("Nothing deploys from the hub any more. To stop the Local Hub: cub local stop")
		}
	case "status":
		check(withHubHint(promote.Deployed(cub, args[1:])))
	case "receipts":
		check(withHubHint(promote.Receipts(cub, args[1:])))
	case "rollback":
		check(guardHub(cub, args))
		check(withHubHint(promote.Rollback(cub, args[1:])))
	case "upgrade":
		check(guardHub(cub, args))
		check(withHubHint(promote.Upgrade(cub, args[1:])))
	case "starter":
		check(guardHub(cub, args))
		check(withHubHint(promote.StarterCommand(cub, args[1:])))
	case "reach":
		check(withHubHint(reachAgent(cub, args[1:])))
	case "revoke-agent":
		check(guardHub(cub, args))
		check(withHubHint(revokeAgent(cub, args[1:])))
	case "offer":
		check(withHubHint(promote.Offer(cub, args[1:])))
	case "offers":
		check(guardHub(cub, args))
		check(withHubHint(promote.Offers(cub, args[1:])))
	case "connect":
		if hasArg(args, "--from-file") || hasArg(args, "--as-me") {
			check(withHubHint(promote.Connect(cub, withoutArg(args[1:], "--as-me"))))
			return
		}
		check(withHubHint(connectWithKey(cub, args[1:])))
	case "promote":
		check(guardHub(cub, args))
		check(withHubHint(promote.Mini(cub, args[1:])))
	case "copy":
		if hasArg(args, "--from-record") {
			check(guardHub(cub, args))
			check(withHubHint(copyRecord(cub, args[1:])))
			return
		}
		check(guardHub(cub, args))
		check(withHubHint(promote.Copy(cub, args[1:])))
	}
}

// installedProgram is the program of the confighub mini package that cub mini
// runs from in cfg: the one confighub mini get linked into cub's plugins, or
// else the newest package it unpacked for this machine. Empty when there is none.
func installedProgram(cfg string) string {
	if p := filepath.Join(cfg, "plugins", "mini", "bin", "confighub-mini-app"); runnable(p) {
		return p
	}
	newest := ""
	found, _ := filepath.Glob(filepath.Join(cfg, "mini", "confighub-mini-*-"+runtime.GOOS+"-"+runtime.GOARCH))
	for _, pkg := range found {
		if wholePackage(pkg) && runnable(filepath.Join(pkg, "bin", "confighub-mini-app")) && (newest == "" || laterPackage(pkg, newest)) {
			newest = pkg
		}
	}
	if newest == "" {
		return ""
	}
	return filepath.Join(newest, "bin", "confighub-mini-app")
}

func runnable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

func sandboxHooks(pkg string) journal.SandboxExecHooks {
	resolveCub := func(cfg string) string {
		if pkg != "" {
			if p := filepath.Join(pkg, "bin", "cub"); runnable(p) {
				return p
			}
		}
		if cub := findCubBinary(cfg); cub != "" {
			return cub
		}
		if app := installedProgram(cfg); app != "" {
			if p := filepath.Join(filepath.Dir(app), "cub"); runnable(p) {
				return p
			}
		}
		return ""
	}
	resolveHub := func(project string) (noteName, activeCub, cfgDir, ctxName string, err error) {
		note, hasNote := journal.ReadAdoptedNote(project)
		if !hasNote || strings.TrimSpace(note.Name) == "" {
			return "", "", "", "", fmt.Errorf("no bound ConfigHub app in %s (%s missing); adopt the folder first or omit --pull for offline mode", project, journal.AdoptedFile)
		}
		cfg := os.Getenv("CUB_CONFIG")
		if cfg == "" {
			home, _ := os.UserHomeDir()
			if home != "" {
				cfg = filepath.Join(home, ".confighub")
			}
		}
		active := resolveCub(cfg)
		if active == "" {
			return "", "", "", "", fmt.Errorf("cub binary not found; install cub or omit --pull for offline mode")
		}
		if cfg != "" && os.Getenv("CUB_CONFIG") == "" {
			_ = os.Setenv("CUB_CONFIG", cfg)
		}
		if cfg != "" && os.Getenv("CUB_CONTEXT") == "" {
			if resolved := currentContextIn(active, cfg); resolved != "" {
				_ = os.Setenv("CUB_CONTEXT", resolved)
			}
		}
		cfg = strings.TrimSpace(os.Getenv("CUB_CONFIG"))
		ctx := strings.TrimSpace(os.Getenv("CUB_CONTEXT"))
		if cfg == "" || ctx == "" {
			return "", "", "", "", fmt.Errorf("no active ConfigHub context (CUB_CONFIG/CUB_CONTEXT unset); sign in with cub auth login or omit --pull for offline mode")
		}
		return strings.TrimSpace(note.Name), active, cfg, ctx, nil
	}
	changesFor := func(h journal.SandboxHandoff) []promote.SandboxProposalChange {
		var out []promote.SandboxProposalChange
		for _, ch := range h.Changes {
			if !ch.Hidden && ch.Key != "" && ch.New != "" {
				out = append(out, promote.SandboxProposalChange{
					Key:    ch.Key,
					Old:    ch.Old,
					HadOld: ch.HadOld,
					New:    ch.New,
				})
			}
		}
		return out
	}
	pullOnBoot := func(project, app, envName string) (map[string]string, string, error) {
		noteName, activeCub, _, _, err := resolveHub(project)
		if err != nil {
			return nil, "", err
		}
		if requested := strings.TrimSpace(app); requested != "" && requested != noteName {
			return nil, "", fmt.Errorf("%w: --app %q does not match this folder's bound app %q (%s)",
				journal.ErrSandboxAppMismatch, requested, noteName, journal.AdoptedFile)
		}
		return promote.PullSandboxConfig(activeCub, noteName, envName)
	}
	syncOne := func(project string, h *journal.SandboxHandoff) (string, bool) {
		noteName, activeCub, cfgDir, ctxName, err := resolveHub(project)
		if err != nil {
			return "", false
		}
		// Never submit a capture whose explicit app disagrees with the folder's bound app.
		if strings.TrimSpace(h.App) != "" && strings.TrimSpace(h.App) != noteName {
			h.ReplayBlocked = fmt.Sprintf("capture app %q does not match bound app %q; kept pending locally", h.App, noteName)
			return "", false
		}
		targetSpace := noteName + "-base"
		targetUnit := "app"
		h.App = noteName
		h.TargetHub = cfgDir
		h.TargetContext = ctxName
		h.TargetSpace = targetSpace
		h.TargetUnit = targetUnit

		changes := changesFor(*h)
		if len(changes) == 0 {
			return "", false
		}
		hubNote, applied, err := promote.ProposeSandboxHandoffSafe(activeCub, noteName, targetUnit, h.Env, h.Reason, changes, nil)
		if err != nil {
			var conflictErr *promote.SandboxConflictError
			if errors.As(err, &conflictErr) {
				msg := conflictErr.Error() + "; kept pending locally — inspect with 'confighub env exec --list' and apply intentionally with 'cub mini set'"
				h.ReplayBlocked = msg
				fmt.Fprintf(os.Stderr, "ConfigHub sandbox replay held: %s\n", msg)
			}
			return "", false
		}
		knownCurrent := map[string]string{}
		for k, v := range applied {
			knownCurrent[k] = v
		}
		// Flush only earlier pending handoffs that are explicitly bound to the
		// exact same Hub, context, app, and destination — and never let an older
		// capture overwrite newer work.
		for _, prev := range journal.PendingSandboxHandoffs(project) {
			if prev.ID == h.ID {
				continue
			}
			// Legacy pending handoff without explicit binding metadata: fail closed.
			if strings.TrimSpace(prev.App) == "" || strings.TrimSpace(prev.TargetSpace) == "" || strings.TrimSpace(prev.TargetContext) == "" {
				reason := fmt.Sprintf("legacy pending handoff %s lacks original hub/destination binding; kept pending — inspect with 'confighub env exec --list' and apply manually with 'cub mini set'", prev.ID)
				_ = journal.MarkSandboxHandoffBlocked(project, prev.ID, reason)
				fmt.Fprintf(os.Stderr, "ConfigHub sandbox replay held: %s\n", reason)
				continue
			}
			// Strict binding match: app, target space, context, and hub config must match.
			if prev.App != noteName || prev.TargetSpace != targetSpace || prev.TargetContext != ctxName || (prev.TargetHub != "" && prev.TargetHub != cfgDir) {
				reason := fmt.Sprintf("bound to app %q (%s, context %q), while this folder now targets %q (%s, context %q); kept pending — switch back to %q or apply manually with 'cub mini set %s ...'",
					prev.App, prev.TargetSpace, prev.TargetContext, noteName, targetSpace, ctxName, prev.App, prev.App)
				_ = journal.MarkSandboxHandoffBlocked(project, prev.ID, reason)
				fmt.Fprintf(os.Stderr, "ConfigHub sandbox replay held: %s\n", reason)
				continue
			}
			prevUnit := prev.TargetUnit
			if strings.TrimSpace(prevUnit) == "" {
				prevUnit = targetUnit
			}
			prevChanges := changesFor(prev)
			if len(prevChanges) == 0 {
				continue
			}
			prevNote, prevApplied, perr := promote.ProposeSandboxHandoffSafe(activeCub, noteName, prevUnit, prev.Env, prev.Reason, prevChanges, knownCurrent)
			if perr != nil {
				var conflictErr *promote.SandboxConflictError
				if errors.As(perr, &conflictErr) {
					reason := conflictErr.Error() + "; kept pending — inspect with 'confighub env exec --list' and reconcile with 'cub mini set'"
					_ = journal.MarkSandboxHandoffBlocked(project, prev.ID, reason)
					fmt.Fprintf(os.Stderr, "ConfigHub sandbox replay held: %s\n", reason)
				}
				continue
			}
			for k, v := range prevApplied {
				knownCurrent[k] = v
			}
			_ = journal.MarkSandboxHandoffSynced(project, prev.ID, prevNote)
		}
		return hubNote, true
	}
	return journal.SandboxExecHooks{
		PullOnBoot: pullOnBoot,
		OnCapture:  syncOne,
	}
}

func execWithWaitingSync(pkg string, args []string, w *os.File) error {
	return journal.SandboxExecWithHooks(args, w, sandboxHooks(pkg))
}

func shellWithWaitingSync(pkg string, args []string, w *os.File) error {
	return journal.SandboxShellWithHooks(args, w, sandboxHooks(pkg))
}

// contextAsCubSays names the hub to the package's program as cub does to a
// plugin: the cub configuration's current context, when none is named. With
// no CUB_CONTEXT, every command the plugin's program handed on that needs a
// hub refused with "CUB_CONFIG and CUB_CONTEXT must say which hub to use",
// though confighub mini adopt had just started the hub and made it current.
func contextAsCubSays(cfg, app string) {
	if os.Getenv("CUB_CONTEXT") != "" {
		return
	}
	pkg := filepath.Dir(filepath.Dir(app))
	cub := ""
	if p := filepath.Join(pkg, "bin", "cub"); runnable(p) {
		cub = p
	} else {
		cub = findCubBinary(cfg)
	}
	if cub == "" {
		return
	}
	if name := currentContextIn(cub, cfg); name != "" {
		check(os.Setenv("CUB_CONTEXT", name))
	}
}
