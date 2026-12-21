package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// ErrSandboxAppMismatch is returned when an explicit --app disagrees with the
// folder's bound ConfigHub app (.confighub-app).
var ErrSandboxAppMismatch = errors.New("sandbox app mismatch")

// SandboxChange records one setting change captured during a sandbox run.
type SandboxChange struct {
	File   string `json:"file"`
	Key    string `json:"key"`
	Old    string `json:"old,omitempty"`
	HadOld bool   `json:"had_old,omitempty"`
	New    string `json:"new,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
}

// ServiceConnection describes a typed external service binding declared via
// --conn NAME=MODE:SECRET_REF (for example, stripe=test:env://STRIPE_TEST_KEY,
// openai=test:host://OPENAI_API_KEY, or supabase=sandbox:1password://vault/item).
// Resolved secrets are injected into the child process environment only and are
// never serialized into handoffs or printed in card output.
type ServiceConnection struct {
	Name            string `json:"name"`
	Mode            string `json:"mode"`
	SecretRef       string `json:"secret_ref"`
	Scheme          string `json:"scheme,omitempty"`
	Target          string `json:"target,omitempty"`
	EnvVar          string `json:"env_var,omitempty"`
	APIBase         string `json:"api_base,omitempty"`
	WebhookEndpoint string `json:"webhook_endpoint,omitempty"`
	Source          string `json:"source,omitempty"`
	Resolved        bool   `json:"resolved,omitempty"`
	secret          string
}

// SandboxHandoff is a durable record of settings tuned inside an ephemeral
// sandbox (Daytona, Google AX, nono, or local) saved before teardown.
type SandboxHandoff struct {
	ID            string              `json:"id"`
	App           string              `json:"app"`
	Env           string              `json:"env"`
	TargetHub     string              `json:"target_hub,omitempty"`
	TargetContext string              `json:"target_context,omitempty"`
	TargetSpace   string              `json:"target_space,omitempty"`
	TargetUnit    string              `json:"target_unit,omitempty"`
	BaseRevision  int                 `json:"base_revision,omitempty"`
	Reason        string              `json:"reason,omitempty"`
	Status        string              `json:"status"`
	ExitCode      int                 `json:"exit_code"`
	CapturedAt    string              `json:"captured_at"`
	Changes       []SandboxChange     `json:"changes"`
	Connections   []ServiceConnection `json:"connections,omitempty"`
	HubSynced     bool                `json:"hub_synced,omitempty"`
	HubNote       string              `json:"hub_note,omitempty"`
	ReplayBlocked string              `json:"replay_blocked,omitempty"`
}

// CaptureObserver is notified after a sandbox handoff is saved locally on disk.
// When it proposes or syncs the captured changes into a hub, returning
// synced=true marks the local handoff synced so it does not duplicate in waiting.
type CaptureObserver func(project string, h *SandboxHandoff) (hubNote string, synced bool)

// SandboxBootPuller fetches approved non-secret settings from an attached hub
// into the sandbox child environment before booting the command.
type SandboxBootPuller func(project, app, envName string) (vals map[string]string, note string, err error)

// SandboxExecHooks customizes boot-time config pull and teardown capture sync.
type SandboxExecHooks struct {
	PullOnBoot SandboxBootPuller
	OnCapture  CaptureObserver
}

// SandboxExec runs a command inside an ephemeral sandbox wrapper with:
//   - Typed --conn NAME=MODE:SECRET_REF and .confighub/connections.yaml resolution
//   - Hard guardrail for --mode test and --env sandbox|staging (refuses live
//     production keys and prod secret_refs before boot)
//   - Optional --capture teardown diffing (including SIGTERM/SIGINT preemption)
//     to ~/.confighub/<project>/handoffs/ and an attached hub Decision Inbox
//   - Optional --list to inspect saved waiting sandbox handoffs for this folder.
func SandboxExec(args []string, w io.Writer) error {
	return SandboxExecWithHooks(args, w, SandboxExecHooks{})
}

// SandboxExecWith runs SandboxExec and notifies onCapture whenever --capture
// records non-empty configuration changes.
func SandboxExecWith(args []string, w io.Writer, onCapture CaptureObserver) error {
	return SandboxExecWithHooks(args, w, SandboxExecHooks{OnCapture: onCapture})
}

type sandboxExecOpts struct {
	app             string
	appExplicit     bool
	envName         string
	envExplicit     bool
	mode            string
	reason          string
	connFile        string
	capture         bool
	captureOnExit   bool
	captureBaseline string
	pull            bool
	noPull          bool
	list            bool
	files           []string
	connSpecs       []string
	cmdArgs         []string
}

func parseSandboxArgs(args []string, shellMode bool) (sandboxExecOpts, bool, error) {
	opts := sandboxExecOpts{envName: "sandbox"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !shellMode && a == "--" {
			opts.cmdArgs = args[i+1:]
			break
		}
		switch {
		case a == "--help" || a == "-h":
			return opts, true, nil
		case a == "--capture":
			opts.capture = true
		case a == "--capture-on-exit":
			opts.captureOnExit = true
		case a == "--pull":
			opts.pull = true
		case a == "--no-pull":
			opts.noPull = true
		case a == "--list" && !shellMode:
			opts.list = true
		case a == "--capture-baseline" && i+1 < len(args):
			i++
			opts.captureBaseline = args[i]
		case strings.HasPrefix(a, "--capture-baseline="):
			opts.captureBaseline = strings.TrimPrefix(a, "--capture-baseline=")
		case a == "--connections" && i+1 < len(args):
			i++
			opts.connFile = args[i]
		case strings.HasPrefix(a, "--connections="):
			opts.connFile = strings.TrimPrefix(a, "--connections=")
		case a == "--app" && i+1 < len(args):
			i++
			opts.app = strings.TrimSpace(args[i])
			opts.appExplicit = true
		case strings.HasPrefix(a, "--app="):
			opts.app = strings.TrimSpace(strings.TrimPrefix(a, "--app="))
			opts.appExplicit = true
		case a == "--env" && i+1 < len(args):
			i++
			opts.envName = args[i]
			opts.envExplicit = true
		case strings.HasPrefix(a, "--env="):
			opts.envName = strings.TrimPrefix(a, "--env=")
			opts.envExplicit = true
		case a == "--mode" && i+1 < len(args):
			i++
			opts.mode = strings.ToLower(strings.TrimSpace(args[i]))
		case strings.HasPrefix(a, "--mode="):
			opts.mode = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(a, "--mode=")))
		case a == "--conn" && i+1 < len(args):
			i++
			opts.connSpecs = append(opts.connSpecs, args[i])
		case strings.HasPrefix(a, "--conn="):
			opts.connSpecs = append(opts.connSpecs, strings.TrimPrefix(a, "--conn="))
		case a == "--reason" && i+1 < len(args):
			i++
			opts.reason = args[i]
		case strings.HasPrefix(a, "--reason="):
			opts.reason = strings.TrimPrefix(a, "--reason=")
		case a == "--file" && i+1 < len(args):
			i++
			for _, part := range strings.Split(args[i], ",") {
				if p := strings.TrimSpace(part); p != "" {
					opts.files = append(opts.files, p)
				}
			}
		case strings.HasPrefix(a, "--file="):
			for _, part := range strings.Split(strings.TrimPrefix(a, "--file="), ",") {
				if p := strings.TrimSpace(part); p != "" {
					opts.files = append(opts.files, p)
				}
			}
		case !shellMode && !strings.HasPrefix(a, "-"):
			opts.cmdArgs = args[i:]
			i = len(args)
		default:
			if shellMode {
				return opts, false, fmt.Errorf("unknown flag %q; see confighub env shell --help", a)
			}
			return opts, false, fmt.Errorf("unknown flag %q; see confighub mini exec --help", a)
		}
	}
	return opts, false, nil
}

type preparedSandbox struct {
	project     string
	opts        sandboxExecOpts
	conns       []ServiceConnection
	before      map[string]map[string]string
	injectedEnv map[string]string
	pullNote    string
}

func prepareSandboxEnv(project string, opts sandboxExecOpts, hooks SandboxExecHooks, guardOut io.Writer) (preparedSandbox, error) {
	declApp, declConns, err := loadDeclarativeConnections(project, opts.connFile, opts.envName)
	if err != nil {
		return preparedSandbox{}, err
	}
	note, hasNote := ReadAdoptedNote(project)
	boundApp := strings.TrimSpace(note.Name)
	if hasNote && boundApp != "" && opts.appExplicit && opts.app != "" && opts.app != boundApp {
		return preparedSandbox{}, fmt.Errorf("%w: --app %q does not match this folder's bound app %q (%s); pass --app %s or run from %s's folder",
			ErrSandboxAppMismatch, opts.app, boundApp, AdoptedFile, boundApp, opts.app)
	}
	if opts.app == "" {
		if declApp != "" {
			opts.app = declApp
		} else if hasNote && boundApp != "" {
			opts.app = boundApp
		} else {
			opts.app = filepath.Base(project)
		}
	}
	cliConns, err := parseServiceConnections(opts.connSpecs)
	if err != nil {
		return preparedSandbox{}, err
	}
	conns := mergeServiceConnections(declConns, cliConns)
	if len(opts.files) == 0 {
		for _, candidate := range []string{"app-config.json", ".env"} {
			if _, statErr := os.Stat(filepath.Join(project, candidate)); statErr == nil {
				opts.files = append(opts.files, candidate)
			}
		}
	}
	before := snapshotFiles(project, opts.files)
	guarded, scope := isGuardedSandbox(opts.mode, opts.envName, opts.envExplicit)
	if guarded {
		for _, conn := range conns {
			if isProdConnection(conn) {
				renderGuardrailCard(
					guardOut,
					opts.app,
					scope,
					fmt.Sprintf("service connection %s (%s:%s)", conn.Name, conn.Mode, conn.SecretRef),
					"prod secret_ref/mode is refused in test/sandbox/staging",
					"switch to a test/sandbox service connection before booting this sandbox",
				)
				return preparedSandbox{}, fmt.Errorf("test-mode guardrail blocked prod service connection %s (%s:%s)", conn.Name, conn.Mode, conn.SecretRef)
			}
		}
	}

	combined := map[string]string{}
	var pulledPairs []string
	var pullNote string
	if !opts.noPull {
		if hooks.PullOnBoot == nil {
			if opts.pull {
				return preparedSandbox{}, fmt.Errorf("boot pull failed: no hub boot puller is configured for %s", opts.app)
			}
		} else {
			vals, note, pullErr := hooks.PullOnBoot(project, opts.app, opts.envName)
			if pullErr != nil {
				if opts.pull || errors.Is(pullErr, ErrSandboxAppMismatch) {
					return preparedSandbox{}, fmt.Errorf("boot pull failed: %w", pullErr)
				}
			} else if len(vals) == 0 {
				if opts.pull {
					return preparedSandbox{}, fmt.Errorf("boot pull failed: no settings resolved for %s (%s)", opts.app, opts.envName)
				}
			} else {
				pullNote = note
				for k, v := range vals {
					combined[k] = v
					pulledPairs = append(pulledPairs, k+"="+v)
				}
			}
		}
	}

	connEnv, err := resolveServiceConnections(conns)
	if err != nil {
		return preparedSandbox{}, err
	}
	for k, v := range connEnv {
		combined[k] = v
	}
	if guarded {
		for _, conn := range conns {
			if conn.Resolved && isLiveSecretPrefix(conn.secret) {
				renderGuardrailCard(
					guardOut,
					opts.app,
					scope,
					fmt.Sprintf("service connection %s (%s)", conn.Name, conn.SecretRef),
					"resolved credential carries a live production prefix (sk_live_/rk_live_/pk_live_)",
					"switch to a test/sandbox key before booting this sandbox",
				)
				return preparedSandbox{}, fmt.Errorf("test-mode guardrail blocked live key in service connection %s (%s)", conn.Name, conn.SecretRef)
			}
		}
		if badKey, source := findLiveKeyViolation(append(os.Environ(), pulledPairs...), before); badKey != "" {
			color := card.UseColor(guardOut)
			card.Render(guardOut, "ConfigHub · Test-mode guardrail blocked boot · "+opts.app, []string{
				card.Branch(false) + fmt.Sprintf("%s refused to start in %s", card.Yellow("✗", color), card.Bold(scope, color)),
				card.Branch(false) + fmt.Sprintf("detected live production credential in %s (%s)", card.Bold(badKey, color), source),
				card.Branch(true) + card.Dim("switch to a test/sandbox key before booting this sandbox", color),
			}, "no command was executed · prod credentials stay out of sandboxes", color)
			return preparedSandbox{}, fmt.Errorf("test-mode guardrail blocked live key %s (%s)", badKey, source)
		}
	}

	return preparedSandbox{
		project:     project,
		opts:        opts,
		conns:       conns,
		before:      before,
		injectedEnv: combined,
		pullNote:    pullNote,
	}, nil
}

// SandboxExecWithHooks runs SandboxExecWith using both PullOnBoot and OnCapture.
func SandboxExecWithHooks(args []string, w io.Writer, hooks SandboxExecHooks) error {
	project, err := os.Getwd()
	if err != nil {
		return err
	}
	opts, help, err := parseSandboxArgs(args, false)
	if err != nil {
		return err
	}
	if help {
		fmt.Fprintln(w, "usage: confighub mini exec [--app NAME] [--env sandbox] [--mode test|staging|prod] [--connections PATH] [--conn NAME=MODE:SECRET_REF]... [--file PATH]... [--reason TEXT] [--pull|--no-pull] [--capture] -- <command...>")
		fmt.Fprintln(w, "       confighub mini exec --list")
		return nil
	}
	if opts.list {
		app := opts.app
		if declApp, _, derr := loadDeclarativeConnections(project, opts.connFile, opts.envName); derr == nil && app == "" && declApp != "" {
			app = declApp
		}
		if app == "" {
			app = filepath.Base(project)
		}
		return renderSandboxHandoffs(w, project, app)
	}
	if opts.captureBaseline != "" {
		raw, err := os.ReadFile(opts.captureBaseline)
		if err != nil {
			return err
		}
		_ = os.Remove(opts.captureBaseline)
		var baseline map[string]map[string]string
		if err := json.Unmarshal(raw, &baseline); err != nil {
			return err
		}
		declApp, declConns, derr := loadDeclarativeConnections(project, opts.connFile, opts.envName)
		if derr != nil {
			return derr
		}
		app := opts.app
		if note, hasNote := ReadAdoptedNote(project); hasNote && strings.TrimSpace(note.Name) != "" {
			boundApp := strings.TrimSpace(note.Name)
			if opts.appExplicit && app != "" && app != boundApp {
				return fmt.Errorf("%w: --app %q does not match this folder's bound app %q (%s)",
					ErrSandboxAppMismatch, app, boundApp, AdoptedFile)
			}
			if app == "" && declApp == "" {
				app = boundApp
			}
		}
		if app == "" {
			if declApp != "" {
				app = declApp
			} else {
				app = filepath.Base(project)
			}
		}
		cliConns, cerr := parseServiceConnections(opts.connSpecs)
		if cerr != nil {
			return cerr
		}
		conns := mergeServiceConnections(declConns, cliConns)
		_, _ = resolveServiceConnections(conns)
		if len(opts.files) == 0 {
			for f := range baseline {
				opts.files = append(opts.files, f)
			}
		}
		after := snapshotFiles(project, opts.files)
		changes := diffFileSnapshots(baseline, after, conns)
		return handleSandboxCapture(w, project, app, opts.envName, opts.reason, 0, changes, conns, hooks.OnCapture)
	}
	if len(opts.cmdArgs) == 0 {
		return errors.New("missing command to run; usage: confighub mini exec [--mode test] [--connections PATH] [--conn NAME=MODE:SECRET_REF] [--capture] -- <command...>")
	}

	prep, err := prepareSandboxEnv(project, opts, hooks, w)
	if err != nil {
		return err
	}
	if prep.pullNote != "" {
		fmt.Fprintf(w, "✓ boot: %s (%s)\n", prep.pullNote, prep.opts.app)
	}

	cmd := exec.Command(prep.opts.cmdArgs[0], prep.opts.cmdArgs[1:]...)
	if len(prep.injectedEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), prep.injectedEnv)
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	if err := cmd.Start(); err != nil {
		return err
	}
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var runErr error
	var termSig os.Signal
	select {
	case runErr = <-waitCh:
	case sig := <-sigCh:
		termSig = sig
		if cmd.Process != nil {
			_ = cmd.Process.Signal(sig)
		}
		select {
		case runErr = <-waitCh:
		case <-time.After(2 * time.Second):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			runErr = <-waitCh
		}
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if termSig == nil {
			return runErr
		}
	}
	if termSig != nil && exitCode == 0 {
		exitCode = 143
	}

	if prep.opts.capture {
		after := snapshotFiles(project, prep.opts.files)
		changes := diffFileSnapshots(prep.before, after, prep.conns)
		reason := prep.opts.reason
		if termSig != nil && reason == "" {
			reason = fmt.Sprintf("Captured on %s before sandbox teardown", termSig)
		}
		if err := handleSandboxCapture(w, project, prep.opts.app, prep.opts.envName, reason, exitCode, changes, prep.conns, hooks.OnCapture); err != nil {
			return err
		}
	}

	if runErr != nil {
		return runErr
	}
	return nil
}

// SandboxShell implements confighub env shell / confighub mini shell without hooks.
func SandboxShell(args []string, w io.Writer) error {
	return SandboxShellWithHooks(args, w, SandboxExecHooks{})
}

// SandboxShellWithHooks emits POSIX export lines for eval "$(...)" and, with
// --capture-on-exit, writes a baseline snapshot and EXIT/TERM trap that calls
// back into mini exec --capture-baseline on shell exit.
func SandboxShellWithHooks(args []string, w io.Writer, hooks SandboxExecHooks) error {
	project, err := os.Getwd()
	if err != nil {
		return err
	}
	opts, help, err := parseSandboxArgs(args, true)
	if err != nil {
		return err
	}
	if help {
		fmt.Fprintln(w, "usage: eval \"$(confighub env shell [--app NAME] [--env sandbox] [--mode test|staging|prod] [--connections PATH] [--conn NAME=MODE:SECRET_REF]... [--file PATH]... [--reason TEXT] [--capture-on-exit])\"")
		return nil
	}
	prep, err := prepareSandboxEnv(project, opts, hooks, os.Stderr)
	if err != nil {
		return err
	}
	shellKeys := make([]string, 0, len(prep.injectedEnv))
	for k := range prep.injectedEnv {
		if isShellVarName(k) {
			shellKeys = append(shellKeys, k)
		}
	}
	sort.Strings(shellKeys)
	for _, k := range shellKeys {
		fmt.Fprintf(w, "export %s=%s\n", k, shellSingleQuote(prep.injectedEnv[k]))
	}
	if prep.opts.captureOnExit {
		tmp, err := os.CreateTemp("", "confighub-shell-baseline-*.json")
		if err != nil {
			return err
		}
		enc, err := json.Marshal(prep.before)
		if err != nil {
			_ = tmp.Close()
			return err
		}
		if _, err := tmp.Write(enc); err != nil {
			_ = tmp.Close()
			return err
		}
		_ = tmp.Close()
		exe, err := os.Executable()
		if err != nil || exe == "" {
			exe = "confighub"
		}
		var cmdParts []string
		cmdParts = append(cmdParts, shellSingleQuote(exe), "mini", "exec",
			"--app", shellSingleQuote(prep.opts.app),
			"--env", shellSingleQuote(prep.opts.envName),
			"--capture",
			"--capture-baseline", shellSingleQuote(tmp.Name()),
		)
		if prep.opts.mode != "" {
			cmdParts = append(cmdParts, "--mode", shellSingleQuote(prep.opts.mode))
		}
		if prep.opts.connectionsFlagValue() != "" {
			cmdParts = append(cmdParts, "--connections", shellSingleQuote(prep.opts.connectionsFlagValue()))
		}
		if prep.opts.reason != "" {
			cmdParts = append(cmdParts, "--reason", shellSingleQuote(prep.opts.reason))
		}
		for _, f := range prep.opts.files {
			cmdParts = append(cmdParts, "--file", shellSingleQuote(f))
		}
		fmt.Fprintf(w, "_confighub_capture_on_exit() {\n  (cd %s && %s)\n}\ntrap _confighub_capture_on_exit EXIT TERM INT\n",
			shellSingleQuote(project), strings.Join(cmdParts, " "))
	}
	return nil
}

func (o sandboxExecOpts) connectionsFlagValue() string {
	return o.connFile
}

func isShellVarName(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
		if i == 0 && c >= '0' && c <= '9' {
			return false
		}
	}
	return true
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isGuardedSandbox(mode, envName string, envExplicit bool) (bool, string) {
	envLower := strings.ToLower(strings.TrimSpace(envName))
	if mode == "test" {
		return true, "--mode test mode"
	}
	if envExplicit && (envLower == "sandbox" || envLower == "staging") {
		return true, "--env " + envLower
	}
	if mode == "" && (envLower == "sandbox" || envLower == "staging") {
		return true, "--env " + envLower
	}
	return false, ""
}

func renderGuardrailCard(w io.Writer, app, scope, target, reason, hint string) {
	color := card.UseColor(w)
	card.Render(w, "ConfigHub · Test-mode guardrail blocked boot · "+app, []string{
		card.Branch(false) + fmt.Sprintf("%s refused to start in %s", card.Yellow("✗", color), card.Bold(scope, color)),
		card.Branch(false) + fmt.Sprintf("%s: %s", card.Bold(target, color), reason),
		card.Branch(true) + card.Dim(hint, color),
	}, "no command was executed · prod credentials stay out of sandboxes", color)
}

func parseServiceConnections(specs []string) ([]ServiceConnection, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	out := make([]ServiceConnection, 0, len(specs))
	for _, raw := range specs {
		conn, err := parseServiceConnection(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, conn)
	}
	return out, nil
}

func parseServiceConnection(raw string) (ServiceConnection, error) {
	name, rest, ok := strings.Cut(raw, "=")
	name = strings.TrimSpace(name)
	if !ok || name == "" {
		return ServiceConnection{}, fmt.Errorf("invalid --conn %q: expected NAME=MODE:SECRET_REF", raw)
	}
	mode, secretRef, ok := strings.Cut(rest, ":")
	mode = strings.ToLower(strings.TrimSpace(mode))
	secretRef = strings.TrimSpace(secretRef)
	if !ok || mode == "" || secretRef == "" || strings.HasPrefix(secretRef, "//") {
		return ServiceConnection{}, fmt.Errorf("invalid --conn %q: expected NAME=MODE:SECRET_REF", raw)
	}
	scheme, target, hasScheme := strings.Cut(secretRef, "://")
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	target = strings.TrimSpace(target)
	if !hasScheme || target == "" {
		return ServiceConnection{}, fmt.Errorf("invalid --conn %q: secret_ref %q must use scheme://target", raw, secretRef)
	}
	switch scheme {
	case "env":
		if strings.ContainsAny(target, "= \t\r\n") {
			return ServiceConnection{}, fmt.Errorf("invalid --conn %q: env var %q contains invalid characters", raw, target)
		}
	case "vault":
		secretPath, field, ok := strings.Cut(target, "#")
		if !ok || strings.TrimSpace(secretPath) == "" || strings.TrimSpace(field) == "" {
			return ServiceConnection{}, fmt.Errorf("invalid --conn %q: vault:// ref must use vault://path#field", raw)
		}
	case "host", "1password":
		// host:// stays host-side; 1password:// resolves live via `op read`.
	default:
		return ServiceConnection{}, fmt.Errorf("invalid --conn %q: unsupported secret_ref scheme %q (supported: env://, 1password://, vault://, host://)", raw, scheme)
	}
	conn := ServiceConnection{
		Name:      name,
		Mode:      mode,
		SecretRef: secretRef,
		Scheme:    scheme,
		Target:    target,
	}
	if scheme == "env" {
		conn.EnvVar = target
	} else if scheme == "1password" || scheme == "vault" {
		conn.EnvVar = defaultConnectionEnvVar(name)
	}
	return conn, nil
}

func resolveServiceConnections(conns []ServiceConnection) (map[string]string, error) {
	var injected map[string]string
	ensureMap := func() map[string]string {
		if injected == nil {
			injected = make(map[string]string)
		}
		return injected
	}
	for i := range conns {
		if conns[i].APIBase != "" {
			ensureMap()[strings.TrimSuffix(defaultConnectionEnvVar(conns[i].Name), "_API_KEY")+"_API_BASE"] = conns[i].APIBase
		}
		switch conns[i].Scheme {
		case "env":
			val, ok := os.LookupEnv(conns[i].EnvVar)
			if !ok || val == "" {
				return nil, fmt.Errorf("service connection %q: host environment variable %s is not set", conns[i].Name, conns[i].EnvVar)
			}
			conns[i].secret = val
			conns[i].Resolved = true
			ensureMap()[conns[i].EnvVar] = val
		case "1password", "vault":
			val, err := resolveExternalSecret(conns[i])
			if err != nil {
				return nil, err
			}
			conns[i].secret = val
			conns[i].Resolved = true
			if conns[i].EnvVar == "" {
				conns[i].EnvVar = defaultConnectionEnvVar(conns[i].Name)
			}
			ensureMap()[conns[i].EnvVar] = val
		}
	}
	return injected, nil
}

func mergeEnv(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(extra))
	seen := make(map[string]bool, len(extra))
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			if v, replace := extra[k]; replace {
				if !seen[k] {
					out = append(out, k+"="+v)
					seen[k] = true
				}
				continue
			}
		}
		out = append(out, entry)
	}
	remaining := make([]string, 0, len(extra))
	for k := range extra {
		if !seen[k] {
			remaining = append(remaining, k)
		}
	}
	sort.Strings(remaining)
	for _, k := range remaining {
		out = append(out, k+"="+extra[k])
	}
	return out
}

func isLiveSecretPrefix(v string) bool {
	trimmed := strings.TrimSpace(v)
	return strings.HasPrefix(trimmed, "sk_live_") ||
		strings.HasPrefix(trimmed, "rk_live_") ||
		strings.HasPrefix(trimmed, "pk_live_")
}

func isProdConnection(conn ServiceConnection) bool {
	switch strings.ToLower(strings.TrimSpace(conn.Mode)) {
	case "prod", "production", "live":
		return true
	}
	tokens := strings.FieldsFunc(strings.ToLower(conn.SecretRef), func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	for _, tok := range tokens {
		if tok == "prod" || tok == "production" || tok == "live" {
			return true
		}
	}
	return false
}

func snapshotFiles(project string, files []string) map[string]map[string]string {
	out := make(map[string]map[string]string, len(files))
	for _, f := range files {
		full := f
		if !filepath.IsAbs(full) {
			full = filepath.Join(project, f)
		}
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		if vals, ok := Flat(f, data); ok {
			out[f] = vals
		}
	}
	return out
}

func findLiveKeyViolation(environ []string, files map[string]map[string]string) (string, string) {
	checkPair := func(k, v string) bool {
		upperK := strings.ToUpper(k)
		trimmedV := strings.TrimSpace(v)
		if strings.HasPrefix(trimmedV, "sk_live_") || strings.HasPrefix(trimmedV, "rk_live_") || strings.HasPrefix(trimmedV, "pk_live_") {
			return true
		}
		if (upperK == "STRIPE_MODE" || upperK == "MAIL_DELIVERY_MODE") && strings.EqualFold(trimmedV, "live") {
			return true
		}
		return false
	}
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if ok && checkPair(k, v) {
			return k, "environment"
		}
	}
	fileNames := make([]string, 0, len(files))
	for f := range files {
		fileNames = append(fileNames, f)
	}
	sort.Strings(fileNames)
	for _, f := range fileNames {
		keys := make([]string, 0, len(files[f]))
		for k := range files[f] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if checkPair(k, files[f][k]) {
				return k, f
			}
		}
	}
	return "", ""
}

func diffFileSnapshots(before, after map[string]map[string]string, conns []ServiceConnection) []SandboxChange {
	fileSet := map[string]bool{}
	for f := range before {
		fileSet[f] = true
	}
	for f := range after {
		fileSet[f] = true
	}
	files := make([]string, 0, len(fileSet))
	for f := range fileSet {
		files = append(files, f)
	}
	sort.Strings(files)

	var changes []SandboxChange
	for _, f := range files {
		bVals := before[f]
		aVals := after[f]
		keySet := map[string]bool{}
		for k := range bVals {
			keySet[k] = true
		}
		for k := range aVals {
			keySet[k] = true
		}
		keys := make([]string, 0, len(keySet))
		for k := range keySet {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			oldV, hadOld := bVals[k]
			newV, hasNew := aVals[k]
			if hadOld == hasNew && oldV == newV {
				continue
			}
			hidden := Secret(k) || Credential(k, oldV) || Credential(k, newV) || containsResolvedSecret(conns, oldV, newV)
			ch := SandboxChange{File: f, Key: k, HadOld: hadOld, Hidden: hidden}
			if !hidden {
				ch.Old = oldV
				ch.New = newV
			}
			changes = append(changes, ch)
		}
	}
	return changes
}

func containsResolvedSecret(conns []ServiceConnection, values ...string) bool {
	for _, c := range conns {
		if !c.Resolved || len(c.secret) < 4 {
			continue
		}
		for _, v := range values {
			if v != "" && strings.Contains(v, c.secret) {
				return true
			}
		}
	}
	return false
}

func handoffsDir(project string) string {
	if resolved, err := filepath.EvalSymlinks(project); err == nil && resolved != "" {
		project = resolved
	}
	return filepath.Join(Dir(), key(project), "handoffs")
}

func writeSandboxHandoff(dir string, h SandboxHandoff) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, h.ID+".json"), payload, 0o600)
}

// PendingSandboxHandoffs returns captured sandbox handoffs in project that have
// not yet been proposed or synced into a ConfigHub hub.
func PendingSandboxHandoffs(project string) []SandboxHandoff {
	if project == "" {
		return nil
	}
	dir := handoffsDir(project)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var out []SandboxHandoff
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var h SandboxHandoff
		if json.Unmarshal(data, &h) != nil {
			continue
		}
		if h.HubSynced || len(h.Changes) == 0 {
			continue
		}
		if h.Status != "" && h.Status != "waiting" {
			continue
		}
		out = append(out, h)
	}
	return out
}

// MarkSandboxHandoffSynced marks a stored sandbox handoff as synced into the hub
// so cub mini waiting does not repeat it beside the hub's ChangeOrder.
func MarkSandboxHandoffSynced(project, id, note string) error {
	if project == "" || id == "" {
		return nil
	}
	path := filepath.Join(handoffsDir(project), id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var h SandboxHandoff
	if err := json.Unmarshal(data, &h); err != nil {
		return err
	}
	h.HubSynced = true
	h.Status = "proposed"
	h.ReplayBlocked = ""
	if note != "" {
		h.HubNote = note
	}
	return writeSandboxHandoff(handoffsDir(project), h)
}

// MarkSandboxHandoffBlocked records why a pending sandbox handoff was left
// un-replayed (for example, target app/hub mismatch, legacy binding metadata,
// or a three-way conflict against newer Hub values) so the operator can see
// the exact reason and recovery step in --list without silent overwrite.
func MarkSandboxHandoffBlocked(project, id, reason string) error {
	if project == "" || id == "" {
		return nil
	}
	path := filepath.Join(handoffsDir(project), id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var h SandboxHandoff
	if err := json.Unmarshal(data, &h); err != nil {
		return err
	}
	h.HubSynced = false
	if h.Status == "" {
		h.Status = "waiting"
	}
	h.ReplayBlocked = strings.TrimSpace(reason)
	return writeSandboxHandoff(handoffsDir(project), h)
}

// UpdateSandboxHandoffBinding persists resolved target Hub/Space/Unit binding
// metadata on a stored sandbox handoff so future replays stay bound to the
// original app and destination.
func UpdateSandboxHandoffBinding(project string, h SandboxHandoff) error {
	if project == "" || h.ID == "" {
		return nil
	}
	return writeSandboxHandoff(handoffsDir(project), h)
}

func handleSandboxCapture(w io.Writer, project, app, envName, reason string, exitCode int, changes []SandboxChange, conns []ServiceConnection, onCapture CaptureObserver) error {
	color := card.UseColor(w)
	if len(changes) == 0 {
		var lines []string
		for _, c := range conns {
			lines = append(lines, card.Branch(false)+fmt.Sprintf("conn      %s (%s · %s)", card.Bold(c.Name, color), c.Mode, card.Dim(c.SecretRef, color)))
		}
		lines = append(lines, card.Branch(true)+fmt.Sprintf("%s recorded · no config changes during %s run (exit %d)", card.Green("✓", color), envName, exitCode))
		card.Render(w, "ConfigHub · Sandbox run · "+app, lines, "nothing to promote", color)
		return nil
	}

	now := time.Now().UTC()
	handoff := SandboxHandoff{
		ID:            now.Format("20060102T150405.000000000Z"),
		App:           app,
		Env:           envName,
		TargetHub:     strings.TrimSpace(os.Getenv("CUB_CONFIG")),
		TargetContext: strings.TrimSpace(os.Getenv("CUB_CONTEXT")),
		Reason:        reason,
		Status:        "waiting",
		ExitCode:      exitCode,
		CapturedAt:    now.Format(time.RFC3339),
		Changes:       changes,
		Connections:   conns,
	}
	if note, hasNote := ReadAdoptedNote(project); hasNote && strings.TrimSpace(note.Name) != "" {
		bound := strings.TrimSpace(note.Name)
		if handoff.App == "" || handoff.App == bound {
			handoff.App = bound
			handoff.TargetSpace = bound + "-base"
			handoff.TargetUnit = "app"
		}
	}
	dir := handoffsDir(project)
	if err := writeSandboxHandoff(dir, handoff); err != nil {
		return err
	}
	if onCapture != nil {
		if note, synced := onCapture(project, &handoff); synced {
			handoff.HubSynced = true
			handoff.Status = "proposed"
			handoff.HubNote = note
			handoff.ReplayBlocked = ""
			_ = writeSandboxHandoff(dir, handoff)
		} else {
			_ = writeSandboxHandoff(dir, handoff)
		}
	}

	var lines []string
	lines = append(lines, card.Branch(false)+fmt.Sprintf("sandbox   %s exited (%s · exit %d)", card.Dim("✗", color), envName, exitCode))
	for _, c := range conns {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("conn      %s (%s · %s)", card.Bold(c.Name, color), c.Mode, card.Dim(c.SecretRef, color)))
	}
	for _, ch := range changes {
		changeStr := fmt.Sprintf("%s → %s", show(ch.Old), card.Green(show(ch.New), color))
		if ch.Hidden {
			changeStr = "changed (credential hidden)"
		}
		lines = append(lines, card.Branch(false)+fmt.Sprintf("changed   %s · %s: %s", card.Bold(ch.File, color), ch.Key, changeStr))
	}
	if handoff.HubSynced {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("saved     %s waiting · proposed to hub (survives sandbox deletion)", card.Yellow("⏳", color)))
		if handoff.HubNote != "" {
			lines = append(lines, card.SubBranch(false, true)+card.Dim(handoff.HubNote, color))
		}
		if reason != "" {
			lines = append(lines, card.SubBranch(false, true)+card.Dim(fmt.Sprintf("reason: %q", reason), color))
		}
		lines = append(lines, card.Branch(true)+fmt.Sprintf("next      %s", card.Dim("cub mini waiting --card  (review & approve for production)", color)))
		card.Render(w, "ConfigHub · Sandbox handoff · "+app, lines, "proposed to hub · secrets redacted", color)
		return nil
	}
	lines = append(lines, card.Branch(false)+fmt.Sprintf("saved     %s waiting · handoff kept (survives sandbox deletion)", card.Yellow("⏳", color)))
	if reason != "" {
		lines = append(lines, card.SubBranch(false, true)+card.Dim(fmt.Sprintf("reason: %q", reason), color))
	}
	lines = append(lines, card.Branch(true)+fmt.Sprintf("next      %s", card.Dim("cub mini waiting --card  |  confighub mini exec --list", color)))

	card.Render(w, "ConfigHub · Sandbox handoff · "+app, lines, "saved locally in ~/.confighub · secrets redacted", color)
	return nil
}

func renderSandboxHandoffs(w io.Writer, project, app string) error {
	color := card.UseColor(w)
	entries, err := os.ReadDir(handoffsDir(project))
	if err != nil {
		if os.IsNotExist(err) {
			card.Render(w, "ConfigHub · Waiting sandbox handoffs · "+app, []string{
				card.Branch(true) + "No waiting sandbox handoffs in this folder.",
			}, "run with: confighub mini exec --capture -- <command>", color)
			return nil
		}
		return err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		card.Render(w, "ConfigHub · Waiting sandbox handoffs · "+app, []string{
			card.Branch(true) + "No waiting sandbox handoffs in this folder.",
		}, "run with: confighub mini exec --capture -- <command>", color)
		return nil
	}

	var lines []string
	for i, name := range names {
		data, readErr := os.ReadFile(filepath.Join(handoffsDir(project), name))
		if readErr != nil {
			continue
		}
		var h SandboxHandoff
		if json.Unmarshal(data, &h) != nil {
			continue
		}
		last := i == len(names)-1
		summary := fmt.Sprintf("%s %s · %d setting change(s)", card.Yellow("⏳", color), card.Bold(h.Env, color), len(h.Changes))
		if h.Reason != "" {
			summary += " · " + card.Dim(h.Reason, color)
		}
		lines = append(lines, card.Branch(last)+summary)
		for j, ch := range h.Changes {
			changeStr := fmt.Sprintf("%s → %s", show(ch.Old), card.Green(show(ch.New), color))
			if ch.Hidden {
				changeStr = "changed (credential hidden)"
			}
			isLastSub := j == len(h.Changes)-1 && h.ReplayBlocked == ""
			lines = append(lines, card.SubBranch(last, isLastSub)+fmt.Sprintf("%s · %s: %s", ch.File, ch.Key, changeStr))
		}
		if h.ReplayBlocked != "" {
			lines = append(lines, card.SubBranch(last, true)+card.Yellow("replay held: ", color)+h.ReplayBlocked)
		}
	}
	card.Render(w, "ConfigHub · Waiting sandbox handoffs · "+app, lines, "saved in ~/.confighub · survives sandbox deletion", color)
	return nil
}
