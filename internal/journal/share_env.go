package journal

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/agentauth"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var liveKeyRefusalRE = regexp.MustCompile(`(?i)(^|[^a-z0-9])(sk_live_|rk_live_|pk_live_|whsec_live_|prod[-_]?secret|production[-_]?key)`)

// ShareEnv implements `confighub mini share-env` / `confighub env share`:
// writes ONLY the recipient-safe invite card to w, and sends owner-only controls
// (X-Owner-Token, revocation URLs, and approval logs) strictly to os.Stderr.
func ShareEnv(args []string, w io.Writer) error {
	return ShareEnvIO(args, nil, w, os.Stderr)
}

// ShareEnvStreams separates recipient-safe stdout (recipientOut) from private
// owner controls/logs (ownerOut) so piping stdout never leaks X-Owner-Token.
func ShareEnvStreams(args []string, recipientOut, ownerOut io.Writer) error {
	return ShareEnvIO(args, nil, recipientOut, ownerOut)
}

// ShareEnvIO runs `confighub env share` with explicit interactive confirmation
// input (confirmIn), recipient-safe stdout (recipientOut), and private owner
// stderr (ownerOut).
func ShareEnvIO(args []string, confirmIn io.Reader, recipientOut, ownerOut io.Writer) error {
	if ownerOut == nil {
		ownerOut = io.Discard
	}
	w := recipientOut
	dir, _ := os.Getwd()
	appName := ""
	variant := "staging"
	mode := "test"
	serverURL := strings.TrimSpace(os.Getenv("CONFIGHUB_ENV_RELAY"))
	if serverURL == "" {
		serverURL = "https://confighub-env-relay.fly.dev"
	}
	ttlSeconds := agentauth.DefaultEnvInviteTTLSeconds
	var includeTestKeys []string
	var proxySpecs []string
	maxRequests := agentauth.DefaultProxyMaxRequests
	approveWait := false
	approveWaitSet := false
	noWait := false
	once := false
	dryRun := false
	autoApprove := false
	waitTimeout := 900 * time.Second
	recipientLabel := ""
	noFooter := false

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--help" || a == "-h":
			fmt.Fprintln(w, "usage: cub agent share [APP] [--dir DIR] [--for RECIPIENT] [--variant staging] [--mode test] [--ttl SECONDS] [--include-test-key KEY]... [--proxy SERVICE=KEY_ENV[:BASE_URL_ENV:UPSTREAM_URL]]... [--max-requests N] [--server URL] [--approve-wait] [--no-wait] [--once] [--dry-run] [--yes] [--timeout SECONDS] [--no-footer]")
			return nil
		case a == "--for" && i+1 < len(args):
			i++
			recipientLabel = strings.TrimSpace(args[i])
		case a == "--yes":
			autoApprove = true
		case a == "--no-footer":
			noFooter = true
		case a == "--dry-run":
			dryRun = true
		case a == "--no-wait":
			noWait = true
		case a == "--once":
			once = true
		case a == "--dir" && i+1 < len(args):
			i++
			dir = args[i]
		case a == "--variant" && i+1 < len(args):
			i++
			variant = args[i]
		case a == "--mode" && i+1 < len(args):
			i++
			mode = strings.ToLower(strings.TrimSpace(args[i]))
		case a == "--server" && i+1 < len(args):
			i++
			serverURL = args[i]
		case a == "--ttl" && i+1 < len(args):
			i++
			fmt.Sscanf(args[i], "%d", &ttlSeconds)
		case a == "--include-test-key" && i+1 < len(args):
			i++
			includeTestKeys = append(includeTestKeys, args[i])
		case a == "--proxy" && i+1 < len(args):
			i++
			proxySpecs = append(proxySpecs, args[i])
		case a == "--max-requests" && i+1 < len(args):
			i++
			fmt.Sscanf(args[i], "%d", &maxRequests)
		case a == "--approve-wait":
			approveWait = true
			approveWaitSet = true
		case a == "--timeout" && i+1 < len(args):
			i++
			var secs int
			if _, err := fmt.Sscanf(args[i], "%d", &secs); err == nil && secs > 0 {
				waitTimeout = time.Duration(secs) * time.Second
			}
		case !strings.HasPrefix(a, "-") && appName == "":
			appName = a
		default:
			return fmt.Errorf("unknown flag %q; see cub agent share --help", a)
		}
	}
	// Default --approve-wait ON when invoked interactively on a human TTY (unless
	// --no-wait was passed), so recipients clicking the Slack link don't hang on an
	// already-exited owner process. Keep non-TTY/scripted runs opt-in to preserve
	// existing non-interactive behavior.
	if !approveWaitSet && !noWait && (confirmIn == nil || confirmIn == os.Stdin) && stdinIsTTY() {
		approveWait = true
		confirmIn = os.Stdin
	}
	if mode != "test" {
		return errors.New("share-env only permits --mode test (live/production keys are structurally blocked)")
	}
	if os.Getenv("CUB_NO_RELAY") == "1" && !isLoopbackURL(serverURL) {
		return fmt.Errorf("external env relay disabled by CUB_NO_RELAY=1 (pass --server http://127.0.0.1:<port> for a local relay)")
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if appName == "" {
		appName = filepath.Base(dir)
	}

	rawVals := readShareableEnvFiles(dir, variant)
	nonSecret := map[string]string{}
	for k, v := range rawVals {
		if Credential(k, v) {
			continue
		}
		nonSecret[k] = v
	}

	testSecrets := map[string]string{}
	var secretKeyNames []string
	for _, k := range includeTestKeys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		val, ok := rawVals[k]
		if !ok {
			val, ok = os.LookupEnv(k)
		}
		if !ok || strings.TrimSpace(val) == "" {
			return fmt.Errorf("test key %s not found in %s env files or shell environment", k, dir)
		}
		if liveKeyRefusalRE.MatchString(k+"="+val) || strings.Contains(strings.ToLower(k), "prod") {
			return fmt.Errorf("refused %s in --mode test: looks like a live/production credential", k)
		}
		testSecrets[k] = val
		secretKeyNames = append(secretKeyNames, k)
	}
	sort.Strings(secretKeyNames)

	if dryRun {
		var nonSecretKeys []string
		for k := range nonSecret {
			nonSecretKeys = append(nonSecretKeys, k)
		}
		sort.Strings(nonSecretKeys)
		fmt.Fprintf(w, "Dry-run share preview for %s (%s · %s · relay %s):\n", appName, variant, mode, serverURL)
		fmt.Fprintf(w, "  non-secret keys (%d): %s\n", len(nonSecretKeys), strings.Join(nonSecretKeys, ", "))
		if len(secretKeyNames) > 0 {
			fmt.Fprintf(w, "  sealed test keys (%d): %s\n", len(secretKeyNames), strings.Join(secretKeyNames, ", "))
		}
		if len(proxySpecs) > 0 {
			fmt.Fprintf(w, "  brokered proxies (%d): %s (cap %d reqs)\n", len(proxySpecs), strings.Join(proxySpecs, ", "), maxRequests)
			fmt.Fprintf(w, "  relay key note: in --proxy mode the relay (%s) holds the proxied key in RAM for the invite TTL (default 2 h); the recipient never sees it (self-host agentauth-server via --server to avoid the default relay)\n", serverURL)
		}
		fmt.Fprintln(w, "Nothing uploaded (dry-run).")
		return nil
	}

	client := agentauth.NewClient(serverURL)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Tier 3 brokered proxy tokens: mint scoped ch_proxy_... tokens on the relay so
	// recipients & AI agents never possess the owner's real upstream API key.
	var proxyGrants []*agentauth.CreateProxyGrantResponse
	for _, spec := range proxySpecs {
		pgReq, err := parseProxySpec(spec, rawVals, dir, mode, ttlSeconds, maxRequests)
		if err != nil {
			return err
		}
		pg, err := client.CreateProxyGrant(ctx, pgReq)
		if err != nil {
			return fmt.Errorf("create proxy grant for %s: %w", pgReq.Service, err)
		}
		proxyGrants = append(proxyGrants, pg)
		if pg.BaseURLEnv != "" {
			nonSecret[pg.BaseURLEnv] = pg.ProxyURL
		}
		if pg.TokenEnv != "" {
			testSecrets[pg.TokenEnv] = pg.ProxyToken
			secretKeyNames = append(secretKeyNames, pg.TokenEnv)
		}
	}
	sort.Strings(secretKeyNames)

	inv, err := client.CreateEnvInvite(ctx, agentauth.CreateEnvInviteRequest{
		AppName:        appName,
		Variant:        variant,
		Mode:           mode,
		NonSecretEnv:   nonSecret,
		SecretKeyNames: secretKeyNames,
		TTLSeconds:     ttlSeconds,
	})
	if err != nil {
		return err
	}

	color := card.UseColor(w)
	unlocks := fmt.Sprintf("%d staging setting(s)", len(nonSecret))
	if len(secretKeyNames) > 0 {
		if len(proxyGrants) > 0 {
			unlocks += fmt.Sprintf(" + %d brokered proxy token(s) (%d req cap · relay holds key in RAM; recipient never sees key)", len(proxyGrants), maxRequests)
		} else {
			unlocks += fmt.Sprintf(" + %d E2E-sealed test key(s) (memory only)", len(secretKeyNames))
		}
	}
	var sharedNames []string
	for k := range nonSecret {
		sharedNames = append(sharedNames, k)
	}
	sort.Strings(sharedNames)
	sharedSummary := ""
	if len(sharedNames) > 0 {
		if len(sharedNames) <= 20 {
			sharedSummary = strings.Join(sharedNames, ", ")
		} else {
			sharedSummary = fmt.Sprintf("%s +%d more", strings.Join(sharedNames[:20], ", "), len(sharedNames)-20)
		}
	}
	// 1. Recipient-only card (stdout): safe to pipe or paste to the intended colleague.
	//    Never includes X-Owner-Token or owner revocation controls.
	//    When --for is specified, include --as in the generated join commands so
	//    pasting the printed command matches regardless of the recipient's local $USER.
	joinCmd := "cub agent join " + inv.InviteURL
	if recipientLabel != "" {
		joinCmd += " --as " + formatJoinAsArg(recipientLabel)
	}
	joinCmd += " -- npm run dev"

	displayURL := inv.InviteURL
	if recipientLabel != "" {
		displayURL += "?for=" + url.QueryEscape(recipientLabel)
	}
	firstRunCmd := "curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh -s -- --no-setup && export PATH=\"$HOME/.local/bin:$PATH\" && " + joinCmd
	var rows []string
	rows = append(rows, card.Branch(false)+fmt.Sprintf("invite  %s", inv.InviteCode))
	if recipientLabel != "" {
		rows = append(rows, card.Branch(false)+fmt.Sprintf("for     %s", recipientLabel))
	}
	rows = append(rows, card.Branch(false)+fmt.Sprintf("unlocks %s", unlocks))
	if sharedSummary != "" {
		rows = append(rows, card.Branch(false)+fmt.Sprintf("keys    %s", sharedSummary))
	}
	rows = append(rows,
		card.Branch(false)+"verify  when you run join, both terminals display a matching 16-char X25519 fingerprint — confirm it with the owner before approval",
		card.Branch(false)+"install <7 MB MIT binary at ~/.local/bin/cub · zero IDE edits · undo: rm -f ~/.local/bin/cub",
		card.Branch(true)+card.Green("guard   live keys blocked (--mode test) · zero .env on disk · expires "+inv.ExpiresAt, color),
	)
	footer := "invite " + inv.InviteCode + " · both terminals confirm 16-char X25519 fingerprint at join"
	if !noFooter {
		footer += " · zero .env in Slack"
	}
	fmt.Fprintf(w, "Run my branch with staging settings — no .env needed.\n")
	card.Render(w, fmt.Sprintf("ConfigHub · Recipient Invite · %s (%s · %s)", appName, variant, mode), rows, footer, color)
	// Print unwrapped, unboxed copy-paste commands strictly BELOW the box so
	// copying into Slack or a terminal never embeds box-drawing │ characters.
	fmt.Fprintf(w, "\nInvite link:\n  %s\n\nAlready have cub:\n  %s\n\nFirst time (installs <7 MB MIT cub to ~/.local/bin/cub, zero IDE edits · remove: rm -f ~/.local/bin/cub):\n  %s\n", displayURL, joinCmd, firstRunCmd)
	if !noFooter {
		fmt.Fprintln(w, "\nTry ConfigHub: https://confighub.github.io/helm-expt/ai-agents/brief/intro.html")
	}

	// 2. Owner-only controls (stderr): completely separate output stream so copying
	//    or piping stdout can never leak X-Owner-Token.
	if len(proxyGrants) > 0 {
		fmt.Fprintln(ownerOut, "Owner controls (keep private — do not paste to recipient):")
		for _, pg := range proxyGrants {
			fmt.Fprintf(ownerOut, "  revoke %s: POST %s/v1/proxy/grants/%s/revoke (X-Owner-Token: %s)\n",
				pg.GrantID, strings.TrimRight(serverURL, "/"), pg.GrantID, pg.OwnerToken)
		}
	}

	if !approveWait {
		fmt.Fprintln(ownerOut, "Note: pass --approve-wait to stay online and approve/seal recipient join requests interactively (without --approve-wait, pending joins cannot be approved).")
		return nil
	}
	fmt.Fprintf(ownerOut, "Waiting for recipient join requests (timeout %s; Ctrl-C to stop)...\n", waitTimeout.Round(time.Second))

	var confirmReader *bufio.Reader
	if confirmIn != nil {
		confirmReader = bufio.NewReader(confirmIn)
	}
	seenMismatch := make(map[string]bool)
	seenDenied := make(map[string]bool)
	seenApproved := make(map[string]bool)
	approvedCount := 0
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		pctx, pcancel := context.WithTimeout(context.Background(), 15*time.Second)
		reqs, err := client.ListEnvInviteRequests(pctx, inv.InviteCode, inv.OwnerToken)
		pcancel()
		if err != nil {
			return err
		}
		for _, rq := range reqs {
			if rq.Status != "pending" || seenDenied[rq.RequestID] || seenApproved[rq.RequestID] {
				continue
			}
			// Enforce recipient label check when --for is set.
			if recipientLabel != "" && !strings.EqualFold(strings.TrimSpace(rq.RequesterLabel), recipientLabel) {
				if !seenMismatch[rq.RequestID] {
					seenMismatch[rq.RequestID] = true
					fmt.Fprintf(ownerOut, "Skipped join request %s from %q (key %s) — expected --for %q.\n", rq.RequestID, rq.RequesterLabel, rq.KeyFingerprint, recipientLabel)
				}
				continue
			}
			// Matching a self-reported label does not prove identity: require explicit
			// owner confirmation comparing key fingerprint unless --yes was passed.
			if !autoApprove {
				if confirmReader == nil {
					return fmt.Errorf("join request %s from %q (key %s) requires interactive confirmation (or explicit --yes for non-interactive automation)", rq.RequestID, rq.RequesterLabel, rq.KeyFingerprint)
				}
				fmt.Fprintf(ownerOut, "Approve join request %s from %q (key fingerprint: %s)? [y/N]: ", rq.RequestID, rq.RequesterLabel, rq.KeyFingerprint)
				line, readErr := confirmReader.ReadString('\n')
				ans := strings.ToLower(strings.TrimSpace(line))
				if (readErr != nil && ans == "") || (ans != "y" && ans != "yes") {
					dctx, dcancel := context.WithTimeout(context.Background(), 15*time.Second)
					declined, declineErr := client.ApproveEnvInvite(dctx, inv.InviteCode, inv.OwnerToken, agentauth.ApproveEnvInviteRequest{
						RequestID: rq.RequestID,
						Action:    "decline",
					})
					dcancel()
					if declineErr != nil {
						return fmt.Errorf("decline join request %s: %w", rq.RequestID, declineErr)
					}
					if declined.Status != "declined" {
						return fmt.Errorf("decline join request %s: unexpected relay status %q", rq.RequestID, declined.Status)
					}
					seenDenied[rq.RequestID] = true
					fmt.Fprintf(ownerOut, "Denied join request %s from %q (key %s).\n", rq.RequestID, rq.RequesterLabel, rq.KeyFingerprint)
					continue
				}
			}
			var ephPub, sealed string
			if len(testSecrets) > 0 {
				rawSec, _ := json.Marshal(testSecrets)
				ephPub, sealed, err = agentauth.SealToPublicKey(rq.PublicKey, rawSec)
				if err != nil {
					return err
				}
			}
			actx, acancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, err = client.ApproveEnvInvite(actx, inv.InviteCode, inv.OwnerToken, agentauth.ApproveEnvInviteRequest{
				RequestID:          rq.RequestID,
				Action:             "approve",
				EphemeralPublicKey: ephPub,
				SealedCiphertext:   sealed,
			})
			acancel()
			if err != nil {
				return err
			}
			seenApproved[rq.RequestID] = true
			approvedCount++
			fmt.Fprintf(ownerOut, "Approved %s (%s, key %s): sealed %d test key(s) E2E.\n", rq.RequesterLabel, rq.RequestID, rq.KeyFingerprint, len(testSecrets))
			// Exit after 1 approval if --once, --yes, or non-TTY confirmIn (tests/scripts),
			// while keeping interactive human terminals online so a new hire can run
			// `npm install` and retry without needing a brand-new invite link.
			if once || autoApprove || confirmIn != os.Stdin || !stdinIsTTY() {
				return nil
			}
			fmt.Fprintln(ownerOut, "Staying online for retries (Ctrl-C to stop, or pass --once to exit after 1 join)...")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if approvedCount > 0 {
		return nil
	}
	return fmt.Errorf("timed out waiting for join request on %s", inv.InviteCode)
}

var stdinIsTTY = func() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func formatJoinAsArg(label string) string {
	safe := true
	for _, r := range label {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '@' || r == '.' || r == '-' || r == '_' || r == '+') {
			safe = false
			break
		}
	}
	if safe && label != "" {
		return label
	}
	return "'" + strings.ReplaceAll(label, "'", "'\"'\"'") + "'"
}

// EnvJoin implements `confighub env join INVITE [--server URL] [--as LABEL] -- CMD...`:
// generates an ephemeral X25519 keypair, requests access, decrypts any sealed
// test keys strictly in process memory (never writing .env to disk), and runs CMD.
func EnvJoin(args []string, w io.Writer) error {
	var inviteArg, serverURL, asLabel string
	waitTimeout := 120 * time.Second
	var cmdArgs []string

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			cmdArgs = args[i+1:]
			break
		}
		switch {
		case a == "--help" || a == "-h":
			fmt.Fprintln(w, "usage: cub agent join INVITE_URL_OR_CODE [--server URL] [--as LABEL] [--timeout SECONDS] -- CMD...")
			return nil
		case a == "--server" && i+1 < len(args):
			i++
			serverURL = args[i]
		case a == "--as" && i+1 < len(args):
			i++
			asLabel = args[i]
		case a == "--timeout" && i+1 < len(args):
			i++
			var secs int
			if _, err := fmt.Sscanf(args[i], "%d", &secs); err == nil && secs > 0 {
				waitTimeout = time.Duration(secs) * time.Second
			}
		case !strings.HasPrefix(a, "-") && inviteArg == "":
			inviteArg = a
		default:
			return fmt.Errorf("unknown flag %q; see cub agent join --help", a)
		}
	}
	if inviteArg == "" {
		return errors.New("invite URL or code is required (e.g. cub agent join https://confighub-env-relay.fly.dev/env/CH-XXXX -- npm run dev)")
	}
	code := inviteArg
	if strings.HasPrefix(inviteArg, "http://") || strings.HasPrefix(inviteArg, "https://") {
		u, err := url.Parse(inviteArg)
		if err != nil {
			return err
		}
		if serverURL == "" {
			serverURL = u.Scheme + "://" + u.Host
		}
		if asLabel == "" {
			if qFor := strings.TrimSpace(u.Query().Get("for")); qFor != "" {
				asLabel = qFor
			}
		}
		code = strings.TrimPrefix(strings.Trim(u.Path, "/"), "env/")
	}
	if serverURL == "" {
		serverURL = strings.TrimSpace(os.Getenv("CONFIGHUB_ENV_RELAY"))
		if serverURL == "" {
			serverURL = "https://confighub-env-relay.fly.dev"
		}
	}
	if asLabel == "" {
		if user := os.Getenv("USER"); user != "" {
			asLabel = user
		} else {
			asLabel = "friend"
		}
	}

	pubB64, priv, err := agentauth.GenerateX25519Keypair()
	if err != nil {
		return err
	}
	client := agentauth.NewClient(serverURL)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	reqRec, err := client.RequestEnvInvite(ctx, code, pubB64, asLabel)
	if err != nil {
		return err
	}
	if reqRec.KeyFingerprint != "" {
		fmt.Fprintf(os.Stderr, "Waiting for owner approval as %q (key fingerprint: %s)...\n", asLabel, reqRec.KeyFingerprint)
		fmt.Fprintf(os.Stderr, "Send fingerprint %s to the owner (e.g. in Slack) so they can confirm and approve.\n", reqRec.KeyFingerprint)
	}

	deadline := time.Now().Add(waitTimeout)
	var grant *agentauth.EnvGrantResponse
	for time.Now().Before(deadline) {
		pctx, pcancel := context.WithTimeout(context.Background(), 15*time.Second)
		g, err := client.FetchEnvGrant(pctx, code, reqRec.RequestID)
		pcancel()
		if err != nil {
			return err
		}
		if g.Status == "approved" {
			grant = g
			break
		}
		if g.Status == "declined" || g.Status == "expired" {
			return fmt.Errorf("env invite request %s was %s", reqRec.RequestID, g.Status)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if grant == nil {
		return fmt.Errorf("timed out waiting for owner approval of request %s (key %s)", reqRec.RequestID, reqRec.KeyFingerprint)
	}

	injected := map[string]string{}
	for k, v := range grant.NonSecretEnv {
		injected[k] = v
	}
	sealedCount := 0
	if grant.SealedCiphertext != "" {
		plain, err := agentauth.OpenSealed(priv, grant.EphemeralPublicKey, grant.SealedCiphertext)
		if err != nil {
			return fmt.Errorf("decrypt E2E sealed test keys: %w", err)
		}
		var secMap map[string]string
		if err := json.Unmarshal(plain, &secMap); err != nil {
			return fmt.Errorf("decode sealed test keys: %w", err)
		}
		for k, v := range secMap {
			if liveKeyRefusalRE.MatchString(k + "=" + v) {
				return fmt.Errorf("refused live credential %s in test-mode env join", k)
			}
			injected[k] = v
			sealedCount++
		}
	}

	if len(cmdArgs) == 0 {
		fmt.Fprintf(w, "Joined %s (%s, mode=%s): %d setting(s) + %d sealed test key(s) decrypted in memory (nothing written to disk). Pass `-- CMD` to run your app.\n",
			grant.AppName, grant.Variant, grant.Mode, len(grant.NonSecretEnv), sealedCount)
		return nil
	}

	fmt.Fprintf(os.Stderr, "ConfigHub: injected %d staging var(s) + %d memory-only key(s)/proxy token(s) (0 .env written). Share yours: cub agent share\n",
		len(grant.NonSecretEnv), sealedCount)
	cmd := exec.Command(cmdArgs[0], cmdArgs[1:]...)
	env := os.Environ()
	for k, v := range injected {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = w
	if w == os.Stdout {
		cmd.Stderr = os.Stderr
	} else {
		cmd.Stderr = w
	}
	err = cmd.Run()
	if w == os.Stdout {
		fmt.Fprintln(os.Stderr, "ConfigHub: session ended (zero .env files written). Want local pre-write holds & locks too? Run: cub agent setup")
	}
	return err
}

func readShareableEnvFiles(dir, variant string) map[string]string {
	out := map[string]string{}
	candidates := []string{".env", ".env.local", "app-config.json"}
	if variant != "" && variant != "base" {
		candidates = append(candidates, ".env."+variant)
	}
	for _, rel := range candidates {
		p := filepath.Join(dir, rel)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		vals, ok := Flat(rel, data)
		if !ok {
			continue
		}
		for k, v := range vals {
			out[k] = v
		}
	}
	return out
}

// parseProxySpec parses `--proxy SERVICE=KEY_ENV[:BASE_URL_ENV:UPSTREAM_URL]` into
// a CreateProxyGrantRequest using built-in presets for common AI/SaaS APIs.
func parseProxySpec(spec string, rawVals map[string]string, dir, mode string, ttlSeconds, maxRequests int) (agentauth.CreateProxyGrantRequest, error) {
	eq := strings.IndexByte(spec, '=')
	if eq <= 0 || eq == len(spec)-1 {
		return agentauth.CreateProxyGrantRequest{}, fmt.Errorf("invalid --proxy %q: expected SERVICE=KEY_ENV or SERVICE=KEY_ENV:BASE_URL_ENV:UPSTREAM_URL", spec)
	}
	service := strings.ToLower(strings.TrimSpace(spec[:eq]))
	rhs := strings.TrimSpace(spec[eq+1:])

	var keyEnv, baseURLEnv, upstreamURL, headerName, headerPrefix string
	switch service {
	case "openai":
		baseURLEnv, upstreamURL = "OPENAI_BASE_URL", "https://api.openai.com"
	case "anthropic":
		baseURLEnv, upstreamURL, headerName = "ANTHROPIC_BASE_URL", "https://api.anthropic.com", "x-api-key"
	case "stripe":
		baseURLEnv, upstreamURL = "STRIPE_API_BASE", "https://api.stripe.com"
	case "resend":
		baseURLEnv, upstreamURL = "RESEND_BASE_URL", "https://api.resend.com"
	}

	// Split rhs into KEY_ENV[:BASE_URL_ENV:UPSTREAM_URL] preserving https:// colons.
	parts := strings.SplitN(rhs, ":", 3)
	keyEnv = strings.TrimSpace(parts[0])
	if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
		baseURLEnv = strings.TrimSpace(parts[1])
	}
	if len(parts) == 3 && strings.TrimSpace(parts[2]) != "" {
		upstreamURL = strings.TrimSpace(parts[2])
	}
	if keyEnv == "" || upstreamURL == "" {
		return agentauth.CreateProxyGrantRequest{}, fmt.Errorf("invalid --proxy %q: unknown service preset %q; supply KEY_ENV:BASE_URL_ENV:UPSTREAM_URL", spec, service)
	}

	secretVal, ok := rawVals[keyEnv]
	if !ok {
		secretVal, ok = os.LookupEnv(keyEnv)
	}
	if !ok || strings.TrimSpace(secretVal) == "" {
		return agentauth.CreateProxyGrantRequest{}, fmt.Errorf("proxy key %s not found in %s env files or shell environment", keyEnv, dir)
	}
	if mode == "test" && (liveKeyRefusalRE.MatchString(keyEnv+"="+secretVal) || strings.Contains(strings.ToLower(keyEnv), "prod")) {
		return agentauth.CreateProxyGrantRequest{}, fmt.Errorf("refused %s in --mode test: looks like a live/production credential", keyEnv)
	}

	return agentauth.CreateProxyGrantRequest{
		Service:        service,
		UpstreamURL:    upstreamURL,
		UpstreamSecret: secretVal,
		HeaderName:     headerName,
		HeaderPrefix:   headerPrefix,
		BaseURLEnv:     baseURLEnv,
		TokenEnv:       keyEnv,
		Mode:           mode,
		MaxRequests:    maxRequests,
		TTLSeconds:     ttlSeconds,
	}, nil
}
