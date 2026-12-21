package agentauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type mockHubInviteUnitServer struct {
	mu          sync.Mutex
	expectedTok string
	space       string
	units       map[string]UnitEnvInvitePayload
	postCount   int
	getCount    int
	putCount    int
	rejectPut   bool
	encodeB64   bool
}

func newMockHubInviteUnitServer(space, token string) *mockHubInviteUnitServer {
	return &mockHubInviteUnitServer{
		expectedTok: token,
		space:       space,
		units:       map[string]UnitEnvInvitePayload{},
	}
}

func (m *mockHubInviteUnitServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if m.expectedTok != "" && r.Header.Get("Authorization") != "Bearer "+m.expectedTok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	prefix := "/api/space/" + m.space + "/unit"
	switch {
	case r.URL.Path == prefix && r.Method == http.MethodPost:
		m.postCount++
		var payload UnitEnvInvitePayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if payload.UnitSlug == "" || payload.Data == nil {
			http.Error(w, "missing unit_slug or data", http.StatusBadRequest)
			return
		}
		m.units[payload.UnitSlug] = payload
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(payload)

	case strings.HasPrefix(r.URL.Path, prefix+"/"):
		slug := strings.TrimPrefix(r.URL.Path, prefix+"/")
		switch r.Method {
		case http.MethodGet:
			m.getCount++
			u, ok := m.units[slug]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if m.encodeB64 {
				raw, _ := json.Marshal(u.Data)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"unit_slug": u.UnitSlug,
					"space":     u.Space,
					"labels":    u.Labels,
					"data":      base64.StdEncoding.EncodeToString(raw),
				})
				return
			}
			_ = json.NewEncoder(w).Encode(u)
		case http.MethodPut:
			m.putCount++
			if m.rejectPut {
				http.Error(w, "put not allowed", http.StatusMethodNotAllowed)
				return
			}
			if _, ok := m.units[slug]; !ok {
				http.NotFound(w, r)
				return
			}
			var payload UnitEnvInvitePayload
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			m.units[slug] = payload
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(payload)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	default:
		http.NotFound(w, r)
	}
}

func TestUnitEnvInviteStoreStatelessLifecycleAndSecurityInvariants(t *testing.T) {
	const (
		hubToken = "hub-invite-token-456"
		space    = "ephemeral-shares"
	)
	mockHub := newMockHubInviteUnitServer(space, hubToken)
	hubSrv := httptest.NewServer(mockHub)
	defer hubSrv.Close()

	store1 := NewUnitEnvInviteStore(UnitEnvInviteStoreConfig{
		HubURL:   hubSrv.URL,
		HubToken: hubToken,
		Space:    space,
	})
	h1 := NewHandlerWithStores("", NewMemoryDiffStore(), store1)
	srv1 := httptest.NewServer(h1)
	defer srv1.Close()
	h1.SetBaseURL(srv1.URL)

	c1 := NewClient(srv1.URL)
	ctx := context.Background()

	// 1. Secret gate rejects unredacted secret before touching ConfigHub Space.
	if _, err := c1.CreateEnvInvite(ctx, CreateEnvInviteRequest{
		AppName:      "shop",
		Variant:      "staging",
		Mode:         "test",
		NonSecretEnv: map[string]string{"OPENAI_API_KEY": "sk-" + "proj-MustNeverTouchHubSpace1234567890"},
	}); err == nil || !strings.Contains(err.Error(), "422") {
		t.Fatalf("expected 422 rejecting secret in non_secret_env, got: %v", err)
	}
	if mockHub.postCount != 0 {
		t.Fatalf("secret-rejected invite must never POST to ConfigHub, got postCount=%d", mockHub.postCount)
	}

	// 2. Alice creates an invite on Handler #1; stored as a Unit in ConfigHub Space.
	inv, err := c1.CreateEnvInvite(ctx, CreateEnvInviteRequest{
		AppName:        "shop",
		Variant:        "staging",
		Mode:           "test",
		NonSecretEnv:   map[string]string{"APP_ENV": "staging", "EDGE_CACHE_SECONDS": "30"},
		SecretKeyNames: []string{"STRIPE_TEST_KEY"},
		TTLSeconds:     3600,
	})
	if err != nil {
		t.Fatalf("CreateEnvInvite: %v", err)
	}

	// Verify persisted Unit slug, labels, and that raw ownerToken is NOT persisted.
	slug := envInviteUnitSlug(inv.InviteCode)
	mockHub.mu.Lock()
	persisted, ok := mockHub.units[slug]
	mockHub.mu.Unlock()
	if !ok {
		t.Fatalf("expected ConfigHub Unit %q to exist", slug)
	}
	rawJSON, _ := json.Marshal(persisted)
	if strings.Contains(string(rawJSON), inv.OwnerToken) {
		t.Fatalf("raw owner token must never be persisted in ConfigHub Unit payload")
	}
	if persisted.Labels["kind"] != "env-invite" || persisted.Labels["app_name"] != "shop" {
		t.Fatalf("unexpected Unit labels: %+v", persisted.Labels)
	}

	// 3. Simulate stateless restart / second replica: brand-new Handler #2 pointing at the same ConfigHub Space.
	mockHub.mu.Lock()
	mockHub.encodeB64 = true // also verify base64 Unit data decoding
	mockHub.mu.Unlock()

	store2 := NewUnitEnvInviteStore(UnitEnvInviteStoreConfig{
		HubURL:   hubSrv.URL,
		HubToken: hubToken,
		Space:    space,
	})
	h2 := NewHandlerWithStores("", NewMemoryDiffStore(), store2)
	srv2 := httptest.NewServer(h2)
	defer srv2.Close()
	h2.SetBaseURL(srv2.URL)

	c2 := NewClient(srv2.URL)

	// GET /env/{code} on fresh Handler #2 renders the invite page from ConfigHub Unit.
	pageResp, err := http.Get(srv2.URL + "/env/" + inv.InviteCode)
	if err != nil {
		t.Fatalf("GET /env/%s: %v", inv.InviteCode, err)
	}
	pageBody, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(string(pageBody), inv.InviteCode) {
		t.Fatalf("invite page on replica #2 failed: status=%d body=%s", pageResp.StatusCode, pageBody)
	}

	// 4. Bob generates an X25519 keypair and submits a join request to Handler #2.
	bobPub, bobPriv, err := GenerateX25519Keypair()
	if err != nil {
		t.Fatal(err)
	}
	joinReq, err := c2.RequestEnvInvite(ctx, inv.InviteCode, bobPub, "bob@laptop")
	if err != nil {
		t.Fatalf("RequestEnvInvite: %v", err)
	}

	// Alice lists pending requests using her original ownerToken against Handler #2.
	reqs, err := c2.ListEnvInviteRequests(ctx, inv.InviteCode, inv.OwnerToken)
	if err != nil || len(reqs) != 1 || reqs[0].RequestID != joinReq.RequestID {
		t.Fatalf("ListEnvInviteRequests: err=%v reqs=%+v", err, reqs)
	}

	// Alice seals the test key to Bob's X25519 public key and approves on Handler #2.
	secretPayload, _ := json.Marshal(map[string]string{"STRIPE_TEST_KEY": "sk_" + "test_example_999"})
	ephPub, sealedCT, err := SealToPublicKey(bobPub, secretPayload)
	if err != nil {
		t.Fatal(err)
	}
	approved, err := c2.ApproveEnvInvite(ctx, inv.InviteCode, inv.OwnerToken, ApproveEnvInviteRequest{
		RequestID:          joinReq.RequestID,
		Action:             "approve",
		EphemeralPublicKey: ephPub,
		SealedCiphertext:   sealedCT,
	})
	if err != nil || approved.Status != "approved" {
		t.Fatalf("ApproveEnvInvite: err=%v rec=%+v", err, approved)
	}

	// Verify plaintext test key never appears in ConfigHub Unit payload.
	mockHub.mu.Lock()
	afterApproveJSON, _ := json.Marshal(mockHub.units[slug])
	mockHub.mu.Unlock()
	if strings.Contains(string(afterApproveJSON), "sk_" + "test_example_999") {
		t.Fatalf("plaintext test key leaked into ConfigHub Unit payload!")
	}

	// 5. Bob fetches the grant from Handler #1 (cross-replica!) and decrypts in memory.
	grant, err := c1.FetchEnvGrant(ctx, inv.InviteCode, joinReq.RequestID)
	if err != nil || grant.Status != "approved" {
		t.Fatalf("FetchEnvGrant: err=%v grant=%+v", err, grant)
	}
	plain, err := OpenSealed(bobPriv, grant.EphemeralPublicKey, grant.SealedCiphertext)
	if err != nil {
		t.Fatalf("OpenSealed: %v", err)
	}
	if !strings.Contains(string(plain), "sk_" + "test_example_999") {
		t.Fatalf("unexpected decrypted payload: %s", plain)
	}

	// 6. Second fetch across Handler #2 must return consumed with empty ciphertext.
	second, err := c2.FetchEnvGrant(ctx, inv.InviteCode, joinReq.RequestID)
	if err != nil || second.Status != "consumed" || second.SealedCiphertext != "" {
		t.Fatalf("expected consumed grant with wiped ciphertext, got err=%v grant=%+v", err, second)
	}

	// 7. Revoke on Handler #2 (testing PUT 405 -> POST upsert fallback too).
	mockHub.mu.Lock()
	mockHub.rejectPut = true
	mockHub.mu.Unlock()

	if err := c2.RevokeEnvInvite(ctx, inv.InviteCode, inv.OwnerToken); err != nil {
		t.Fatalf("RevokeEnvInvite with POST fallback: %v", err)
	}

	// Subsequent page fetch returns 410 Gone.
	goneResp, err := http.Get(srv1.URL + "/env/" + inv.InviteCode)
	if err != nil {
		t.Fatal(err)
	}
	goneResp.Body.Close()
	if goneResp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 Gone after revoke, got %d", goneResp.StatusCode)
	}
}
