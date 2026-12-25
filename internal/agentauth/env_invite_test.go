package agentauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestInteractiveClaimUIApproveAndDecline(t *testing.T) {
	h := NewHandler("")
	srv := httptest.NewServer(h)
	defer srv.Close()
	h.SetBaseURL(srv.URL)

	c := NewClient(srv.URL)
	ctx := context.Background()

	pub, priv, err := GenerateEd25519Keypair()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := c.RegisterIdentity(ctx, pub, "claude-code", "shop-api", &RequestedScope{Role: "propose_only", SpaceHint: "shop-staging"}, 3600)
	if err != nil {
		t.Fatal(err)
	}

	// GET /claim/{code} renders interactive form with Approve & Decline buttons.
	resp, err := http.Get(reg.ClaimURL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET claim status = %d", resp.StatusCode)
	}
	for _, want := range []string{`<form method="POST"`, `value="approve"`, `value="decline"`, `shop-api`, reg.ClaimCode} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("claim UI missing %q:\n%s", want, body)
		}
	}

	// Submit browser form POST to approve.
	form := url.Values{
		"action":          {"approve"},
		"organization_id": {"org_acme"},
		"spaces":          {"shop-staging, shop-preview"},
		"role":            {"propose_only"},
		"claimed_by":      {"alice@acme.test"},
	}
	postResp, err := http.PostForm(reg.ClaimURL, form)
	if err != nil {
		t.Fatal(err)
	}
	postBody, _ := io.ReadAll(postResp.Body)
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK || !strings.Contains(string(postBody), "claimed") {
		t.Fatalf("form approve failed: %d %s", postResp.StatusCode, postBody)
	}

	// Agent polls status with PoP signature and receives granted scope.
	st, err := c.PollStatus(ctx, reg.IdentityID, reg.EphemeralToken, priv)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != "claimed" || st.OrganizationID != "org_acme" || st.GrantedScope == nil || len(st.GrantedScope.Spaces) != 2 {
		t.Fatalf("unexpected claimed status: %+v", st)
	}
}

func TestZeroKnowledgeEnvInviteSealedBoxEndToEnd(t *testing.T) {
	h := NewHandler("")
	srv := httptest.NewServer(h)
	defer srv.Close()
	h.SetBaseURL(srv.URL)

	c := NewClient(srv.URL)
	ctx := context.Background()

	// 1. Server rejects plaintext secret in non_secret_env (422).
	_, err := c.CreateEnvInvite(ctx, CreateEnvInviteRequest{
		AppName:      "shop",
		Variant:      "staging",
		Mode:         "test",
		NonSecretEnv: map[string]string{"STRIPE_KEY": "sk_" + "live_MustNeverBeAccepted123456"},
	})
	if err == nil || !strings.Contains(err.Error(), "422") {
		t.Fatalf("expected 422 rejecting live secret in non_secret_env, got: %v", err)
	}

	// 2. Alice creates a test-mode env invite with non-secret config + secret key names.
	inv, err := c.CreateEnvInvite(ctx, CreateEnvInviteRequest{
		AppName:        "shop",
		Variant:        "staging",
		Mode:           "test",
		NonSecretEnv:   map[string]string{"EDGE_CACHE_SECONDS": "30", "STRIPE_MODE": "test"},
		SecretKeyNames: []string{"STRIPE_TEST_KEY"},
		TTLSeconds:     3600,
	})
	if err != nil {
		t.Fatalf("CreateEnvInvite: %v", err)
	}

	// Invite landing page renders viral join command.
	pageResp, err := http.Get(inv.InviteURL)
	if err != nil {
		t.Fatal(err)
	}
	pageBody, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(string(pageBody), "cub agent join") || !strings.Contains(string(pageBody), "--no-setup") {
		t.Fatalf("invite page unexpected: %d %s", pageResp.StatusCode, pageBody)
	}

	// 3. Bob generates an ephemeral X25519 keypair locally and requests access.
	bobPub, bobPriv, err := GenerateX25519Keypair()
	if err != nil {
		t.Fatal(err)
	}
	joinReq, err := c.RequestEnvInvite(ctx, inv.InviteCode, bobPub, "bob@laptop")
	if err != nil {
		t.Fatalf("RequestEnvInvite: %v", err)
	}

	// 4. Alice lists pending requests, encrypts test key directly to Bob's X25519 public key.
	reqs, err := c.ListEnvInviteRequests(ctx, inv.InviteCode, inv.OwnerToken)
	if err != nil || len(reqs) != 1 || reqs[0].RequestID != joinReq.RequestID {
		t.Fatalf("ListEnvInviteRequests: %+v err=%v", reqs, err)
	}
	secretPayload, _ := json.Marshal(map[string]string{"STRIPE_TEST_KEY": "sk_" + "test_fict_sealed_only_for_bob"})
	ephPub, ciphertext, err := SealToPublicKey(reqs[0].PublicKey, secretPayload)
	if err != nil {
		t.Fatalf("SealToPublicKey: %v", err)
	}
	// Verify server never sees plaintext in ciphertext.
	if strings.Contains(ciphertext, "sk_" + "test_fict") {
		t.Fatal("ciphertext leaked plaintext!")
	}
	if _, err := c.ApproveEnvInvite(ctx, inv.InviteCode, inv.OwnerToken, ApproveEnvInviteRequest{
		RequestID:          joinReq.RequestID,
		Action:             "approve",
		EphemeralPublicKey: ephPub,
		SealedCiphertext:   ciphertext,
	}); err != nil {
		t.Fatalf("ApproveEnvInvite: %v", err)
	}

	// 5. Bob fetches grant once and decrypts in memory.
	grant, err := c.FetchEnvGrant(ctx, inv.InviteCode, joinReq.RequestID)
	if err != nil {
		t.Fatalf("FetchEnvGrant: %v", err)
	}
	if grant.Status != "approved" || grant.NonSecretEnv["EDGE_CACHE_SECONDS"] != "30" {
		t.Fatalf("unexpected grant: %+v", grant)
	}
	plain, err := OpenSealed(bobPriv, grant.EphemeralPublicKey, grant.SealedCiphertext)
	if err != nil {
		t.Fatalf("OpenSealed: %v", err)
	}
	var gotSecrets map[string]string
	if err := json.Unmarshal(plain, &gotSecrets); err != nil {
		t.Fatal(err)
	}
	if gotSecrets["STRIPE_TEST_KEY"] != "sk_" + "test_fict_sealed_only_for_bob" {
		t.Fatalf("decrypted secret mismatch: %+v", gotSecrets)
	}

	// Wrong private key cannot decrypt.
	_, wrongPriv, _ := GenerateX25519Keypair()
	if _, err := OpenSealed(wrongPriv, grant.EphemeralPublicKey, grant.SealedCiphertext); err == nil {
		t.Fatal("wrong private key decrypted sealed box!")
	}

	// 6. Second fetch returns consumed with empty ciphertext (one-time wipe).
	again, err := c.FetchEnvGrant(ctx, inv.InviteCode, joinReq.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != "consumed" || again.SealedCiphertext != "" {
		t.Fatalf("expected consumed grant with wiped ciphertext, got: %+v", again)
	}

	// 7. Alice revokes invite; landing page returns 410 Gone.
	if err := c.RevokeEnvInvite(ctx, inv.InviteCode, inv.OwnerToken); err != nil {
		t.Fatal(err)
	}
	goneResp, _ := http.Get(inv.InviteURL)
	if goneResp != nil {
		goneResp.Body.Close()
		if goneResp.StatusCode != http.StatusGone {
			t.Fatalf("revoked invite page status = %d, want 410", goneResp.StatusCode)
		}
	}
}
