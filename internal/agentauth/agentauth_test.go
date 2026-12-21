package agentauth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAgentAuthAndHostedDiffLifecycle(t *testing.T) {
	now := time.Date(2026, 11, 29, 23, 0, 0, 0, time.UTC)
	h := NewHandler("")
	h.now = func() time.Time { return now }

	srv := httptest.NewServer(h)
	defer srv.Close()
	h.SetBaseURL(srv.URL)

	client := NewClient(srv.URL)
	ctx := context.Background()

	// 1. Zero-install GET /auth.md
	doc, err := client.FetchDiscovery(ctx)
	if err != nil {
		t.Fatalf("FetchDiscovery: %v", err)
	}
	for _, want := range []string{"/v1/agent/identity", "/claim/{claim_code}", "/v1/diffs", "ed25519"} {
		if !strings.Contains(doc, want) {
			t.Fatalf("/auth.md missing %q:\n%s", want, doc)
		}
	}

	// 2. Client generates Ed25519 keypair & registers ephemeral identity
	pub, priv, err := GenerateEd25519Keypair()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := client.RegisterIdentity(ctx, pub, "claude-code", "shop-api", &RequestedScope{
		Role:      "propose_only",
		SpaceHint: "shop-staging",
	}, 3600)
	if err != nil {
		t.Fatalf("RegisterIdentity: %v", err)
	}
	if reg.Status != "unclaimed" || !strings.HasPrefix(reg.ClaimURL, srv.URL+"/claim/CH-") {
		t.Fatalf("unexpected register response: %+v", reg)
	}

	// Poll before claim -> unclaimed; wrong signature fails.
	statusResp, err := client.PollStatus(ctx, reg.IdentityID, reg.EphemeralToken, priv)
	if err != nil || statusResp.Status != "unclaimed" {
		t.Fatalf("PollStatus unclaimed failed: status=%+v err=%v", statusResp, err)
	}

	// Attempting org_only diff upload before claim is forbidden (zero ambient privilege).
	_, err = client.UploadDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, UploadDiffRequest{
		Title:      "Pre-claim check",
		Format:     "markdown",
		Content:    "# safe",
		Visibility: "org_only",
	})
	if err == nil || !strings.Contains(err.Error(), "org_membership_required") {
		t.Fatalf("expected org_membership_required before claim, got: %v", err)
	}

	// 3. Human owner approves Claim URL
	claimBody, _ := json.Marshal(ClaimDecisionRequest{
		Action:         "approve",
		OrganizationID: "org_acme",
		ClaimedBy:      "owner@acme.test",
		GrantedScope:   &GrantedScope{Role: "propose_only", Spaces: []string{"shop-staging"}},
	})
	resp, err := http.Post(reg.ClaimURL, "application/json", bytes.NewReader(claimBody))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST claim returned %d", resp.StatusCode)
	}

	statusResp, err = client.PollStatus(ctx, reg.IdentityID, reg.EphemeralToken, priv)
	if err != nil || statusResp.Status != "claimed" || statusResp.OrganizationID != "org_acme" {
		t.Fatalf("expected claimed org_acme, got %+v err=%v", statusResp, err)
	}

	// 4. Server rejects unredacted secrets on POST /v1/diffs (422)
	_, err = client.UploadDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, UploadDiffRequest{
		Title:   "Leaky diff",
		Format:  "markdown",
		Content: "STRIPE_SECRET_KEY=sk_" + "live_SuperSecretLiveKey123456",
	})
	if err == nil || !strings.Contains(err.Error(), "unredacted_credential_detected") {
		t.Fatalf("expected unredacted_credential_detected 422, got: %v", err)
	}

	// 5. Upload clean redacted HTML diff, inspect sandbox CSP headers, test TTL expiry + delete
	up, err := client.UploadDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, UploadDiffRequest{
		Title:      "shop-api · Cache tuning",
		Format:     "html",
		Content:    "<!doctype html><html><body>cache: false -&gt; true [REDACTED]</body></html>",
		TTLSeconds: 600,
		Visibility: "org_only",
	})
	if err != nil {
		t.Fatalf("UploadDiff: %v", err)
	}
	getResp, err := http.Get(up.ShortURL)
	if err != nil {
		t.Fatal(err)
	}
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET shortURL returned %d", getResp.StatusCode)
	}
	if csp := getResp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Fatalf("missing sandbox CSP header: %q", csp)
	}

	// Delete early
	if err := client.DeleteDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, up.DiffID); err != nil {
		t.Fatalf("DeleteDiff: %v", err)
	}
	afterDel, _ := http.Get(up.ShortURL)
	afterDel.Body.Close()
	if afterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", afterDel.StatusCode)
	}

	// Upload another and advance clock past TTL -> 410 Gone
	up2, err := client.UploadDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, UploadDiffRequest{
		Title:      "Expiring diff",
		Format:     "markdown",
		Content:    "CACHE=true",
		TTLSeconds: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(301 * time.Second)
	expResp, _ := http.Get(up2.ShortURL)
	expResp.Body.Close()
	if expResp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 Gone after TTL expiry, got %d", expResp.StatusCode)
	}
}
