package journal

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/agentauth"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AgentAuth runs the client-side zero-install Ed25519 agent identity bootstrap
// defined in docs/auth-contract.md against a server URL (fetching /auth.md,
// generating and storing a local Ed25519 keypair, registering
// /v1/agent/identity, printing the owner browser Claim URL and Claim Code, and
// optionally polling /status with --wait until the owner claims it).
func AgentAuth(args []string, w io.Writer) error {
	serverURL := "https://confighub.com"
	agentName := "claude-code"
	workspace, _ := os.Getwd()
	workspaceLabel := filepath.Base(workspace)
	spaceHint := ""
	role := "propose_only"
	ttl := agentauth.DefaultTTLSeconds
	waitForClaim := false
	waitTimeout := 120 * time.Second

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--help" || a == "-h":
			fmt.Fprintln(w, "usage: confighub mini agent-auth [--server URL] [--agent NAME] [--workspace LABEL] [--space-hint SPACE] [--ttl SECONDS] [--wait] [--timeout SECONDS]")
			return nil
		case a == "--server" && i+1 < len(args):
			i++
			serverURL = args[i]
		case strings.HasPrefix(a, "--server="):
			serverURL = strings.TrimPrefix(a, "--server=")
		case a == "--agent" && i+1 < len(args):
			i++
			agentName = args[i]
		case strings.HasPrefix(a, "--agent="):
			agentName = strings.TrimPrefix(a, "--agent=")
		case a == "--workspace" && i+1 < len(args):
			i++
			workspaceLabel = args[i]
		case strings.HasPrefix(a, "--workspace="):
			workspaceLabel = strings.TrimPrefix(a, "--workspace=")
		case a == "--space-hint" && i+1 < len(args):
			i++
			spaceHint = args[i]
		case strings.HasPrefix(a, "--space-hint="):
			spaceHint = strings.TrimPrefix(a, "--space-hint=")
		case a == "--ttl" && i+1 < len(args):
			i++
			fmt.Sscanf(args[i], "%d", &ttl)
		case a == "--wait":
			waitForClaim = true
		case a == "--timeout" && i+1 < len(args):
			i++
			var secs int
			if _, err := fmt.Sscanf(args[i], "%d", &secs); err == nil && secs > 0 {
				waitTimeout = time.Duration(secs) * time.Second
			}
		default:
			return fmt.Errorf("unknown flag %q; see confighub mini agent-auth --help", a)
		}
	}
	if strings.TrimSpace(serverURL) == "" {
		return errors.New("--server cannot be empty")
	}

	client := agentauth.NewClient(serverURL)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if _, err := client.FetchDiscovery(ctx); err != nil {
		return fmt.Errorf("fetch %s/auth.md: %w", strings.TrimRight(serverURL, "/"), err)
	}
	pub, priv, err := agentauth.GenerateEd25519Keypair()
	if err != nil {
		return err
	}
	var scope *agentauth.RequestedScope
	if spaceHint != "" || role != "" {
		scope = &agentauth.RequestedScope{Role: role, SpaceHint: spaceHint}
	}
	reg, err := client.RegisterIdentity(ctx, pub, agentName, workspaceLabel, scope, ttl)
	if err != nil {
		return err
	}

	keyPath, err := saveAgentIdentityKey(reg.IdentityID, serverURL, priv, reg)
	if err != nil {
		return fmt.Errorf("save local agent identity key: %w", err)
	}

	color := card.UseColor(w)
	card.Render(w, "ConfigHub · Agent Identity Claim · "+workspaceLabel, []string{
		card.Branch(false) + fmt.Sprintf("identity  %s (%s)", card.Bold(reg.IdentityID, color), reg.Status),
		card.Branch(false) + fmt.Sprintf("claim url %s", card.Bold(reg.ClaimURL, color)),
		card.Branch(false) + fmt.Sprintf("code      %s  (ask owner to authorize in browser)", card.Yellow(reg.ClaimCode, color)),
		card.Branch(false) + card.Dim("key file  "+keyPath, color),
		card.Branch(true) + card.Dim("expires   "+reg.ExpiresAt, color),
	}, "private key kept locally (0600) · zero access until human owner claims", color)

	if !waitForClaim {
		return nil
	}

	pollInterval := time.Duration(reg.PollIntervalSeconds) * time.Second
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	// Allow fast polling in tests when waitTimeout is small.
	if waitTimeout < pollInterval {
		pollInterval = 100 * time.Millisecond
	}
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		pctx, pcancel := context.WithTimeout(context.Background(), 15*time.Second)
		st, err := client.PollStatus(pctx, reg.IdentityID, reg.EphemeralToken, priv)
		pcancel()
		if err != nil {
			return fmt.Errorf("poll agent identity %s: %w", reg.IdentityID, err)
		}
		if st.Status != "unclaimed" {
			_ = saveAgentIdentityStatus(reg.IdentityID, st)
			if st.Status == "claimed" {
				spaces := ""
				if st.GrantedScope != nil {
					spaces = strings.Join(st.GrantedScope.Spaces, ", ")
				}
				card.Render(w, "ConfigHub · Agent Identity Authorized · "+workspaceLabel, []string{
					card.Branch(false) + fmt.Sprintf("identity  %s (%s)", card.Bold(st.IdentityID, color), card.Green(st.Status, color)),
					card.Branch(false) + fmt.Sprintf("org       %s", st.OrganizationID),
					card.Branch(true) + fmt.Sprintf("spaces    %s", spaces),
				}, "scoped agent grant active", color)
				return nil
			}
			return fmt.Errorf("agent identity %s ended with status %q", st.IdentityID, st.Status)
		}
		time.Sleep(pollInterval)
	}
	return fmt.Errorf("timed out waiting for owner to claim %s (%s)", reg.ClaimCode, reg.ClaimURL)
}

func agentIdentityDir() string {
	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		home, _ := os.UserHomeDir()
		cfg = filepath.Join(home, ".confighub")
	}
	return filepath.Join(cfg, "agent-identities")
}

func saveAgentIdentityKey(identityID, serverURL string, priv ed25519.PrivateKey, reg *agentauth.IdentityResponse) (string, error) {
	dir := agentIdentityDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	safeID := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, identityID)
	keyPath := filepath.Join(dir, safeID+".key")
	if err := os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(priv.Seed())+"\n"), 0o600); err != nil {
		return "", err
	}
	meta := map[string]any{
		"identity_id": identityID,
		"server_url":  serverURL,
		"claim_url":   reg.ClaimURL,
		"claim_code":  reg.ClaimCode,
		"expires_at":  reg.ExpiresAt,
		"status":      reg.Status,
	}
	if b, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(dir, safeID+".json"), append(b, '\n'), 0o600)
	}
	return keyPath, nil
}

func saveAgentIdentityStatus(identityID string, st *agentauth.IdentityResponse) error {
	dir := agentIdentityDir()
	safeID := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, identityID)
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, safeID+".status.json"), append(b, '\n'), 0o600)
}
