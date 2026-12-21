package agentauth

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockHubUnitServer struct {
	mu           sync.Mutex
	expectedTok  string
	space        string
	units        map[string]UnitDiffPayload
	postCount    int
	getCount     int
	deleteCount  int
	putCount     int
	rejectDelete bool
	forceStatus  int
}

func newMockHubUnitServer(space, token string) *mockHubUnitServer {
	return &mockHubUnitServer{
		expectedTok: token,
		space:       space,
		units:       map[string]UnitDiffPayload{},
	}
}

func (m *mockHubUnitServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if m.expectedTok != "" && r.Header.Get("Authorization") != "Bearer "+m.expectedTok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.forceStatus != 0 {
		http.Error(w, "forced backend error", m.forceStatus)
		return
	}

	prefix := "/api/space/" + m.space + "/unit"
	switch {
	case r.URL.Path == prefix && r.Method == http.MethodPost:
		m.postCount++
		var payload UnitDiffPayload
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
			_ = json.NewEncoder(w).Encode(u)
		case http.MethodDelete:
			m.deleteCount++
			if m.rejectDelete {
				http.Error(w, "delete not supported", http.StatusMethodNotAllowed)
				return
			}
			if _, ok := m.units[slug]; !ok {
				http.NotFound(w, r)
				return
			}
			delete(m.units, slug)
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPut:
			m.putCount++
			var payload UnitDiffPayload
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if _, ok := m.units[slug]; !ok {
				http.NotFound(w, r)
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

func TestUnitDiffStoreLifecycleAndSecretGate(t *testing.T) {
	const hubToken = "hub-test-token-123"
	mockHub := newMockHubUnitServer(DefaultDiffSpace, hubToken)
	hubSrv := httptest.NewServer(mockHub)
	defer hubSrv.Close()

	store := NewUnitDiffStore(UnitDiffStoreConfig{
		HubURL:   hubSrv.URL,
		HubToken: hubToken,
		Space:    DefaultDiffSpace,
	})

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	h := NewHandlerWithStore("", store)
	h.now = func() time.Time { return now }

	authSrv := httptest.NewServer(h)
	defer authSrv.Close()
	h.SetBaseURL(authSrv.URL)

	client := NewClient(authSrv.URL)
	ctx := context.Background()

	// Register & claim an ephemeral identity.
	pub, priv, err := GenerateEd25519Keypair()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := client.RegisterIdentity(ctx, pub, "codex-cli", "payments-api", &RequestedScope{
		Role:      "propose_only",
		SpaceHint: "ephemeral-diffs",
	}, 3600)
	if err != nil {
		t.Fatalf("RegisterIdentity: %v", err)
	}
	claimBody, _ := json.Marshal(ClaimDecisionRequest{
		Action:         "approve",
		OrganizationID: "org_acme",
		ClaimedBy:      "alice@acme.test",
		GrantedScope:   &GrantedScope{Role: "propose_only", Spaces: []string{"ephemeral-diffs"}},
	})
	claimResp, err := http.Post(reg.ClaimURL, "application/json", bytes.NewReader(claimBody))
	if err != nil {
		t.Fatal(err)
	}
	claimResp.Body.Close()
	if claimResp.StatusCode != http.StatusOK {
		t.Fatalf("POST claim status = %d", claimResp.StatusCode)
	}

	// 1. Unredacted secret MUST be rejected with 422 BEFORE any Unit POST hits ConfigHub.
	_, err = client.UploadDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, UploadDiffRequest{
		Title:   "Leaky diff",
		Format:  "markdown",
		Content: "AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE",
	})
	if err == nil || !strings.Contains(err.Error(), "unredacted_credential_detected") {
		t.Fatalf("expected unredacted_credential_detected, got: %v", err)
	}
	mockHub.mu.Lock()
	postsAfterSecretReject := mockHub.postCount
	mockHub.mu.Unlock()
	if postsAfterSecretReject != 0 {
		t.Fatalf("expected 0 Unit POST calls when 422 secret scan rejects upload, got %d", postsAfterSecretReject)
	}

	// 2. Save clean redacted HTML diff via UnitDiffStore.
	up, err := client.UploadDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, UploadDiffRequest{
		Title:      "payments-api · Redacted diff",
		Format:     "html",
		Content:    "<!doctype html><html><body>API_KEY=[REDACTED]</body></html>",
		TTLSeconds: 600,
		Visibility: "org_only",
	})
	if err != nil {
		t.Fatalf("UploadDiff: %v", err)
	}
	shortID := strings.TrimPrefix(up.ShortURL, authSrv.URL+"/d/")
	unitSlug := "diff-" + shortID

	mockHub.mu.Lock()
	savedUnit, ok := mockHub.units[unitSlug]
	postsAfterSave := mockHub.postCount
	mockHub.mu.Unlock()
	if !ok || postsAfterSave != 1 {
		t.Fatalf("expected 1 unit saved under %q (ok=%v posts=%d)", unitSlug, ok, postsAfterSave)
	}
	if savedUnit.Labels["short_id"] != shortID ||
		savedUnit.Labels["diff_id"] != up.DiffID ||
		savedUnit.Labels["owner_id"] != reg.IdentityID ||
		savedUnit.Labels["format"] != "html" ||
		savedUnit.Labels["content_sha256"] != up.ContentSHA256 ||
		savedUnit.Labels["expires_at"] == "" {
		t.Fatalf("unexpected unit labels: %+v", savedUnit.Labels)
	}

	// 3. GET /d/{short_id} returns 200 OK with strict sandbox CSP & no-store headers.
	readResp, err := http.Get(up.ShortURL)
	if err != nil {
		t.Fatal(err)
	}
	readBody, _ := io.ReadAll(readResp.Body)
	readResp.Body.Close()
	if readResp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d", up.ShortURL, readResp.StatusCode)
	}
	if got := readResp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	wantCSP := "default-src 'none'; style-src 'unsafe-inline'; sandbox"
	if got := readResp.Header.Get("Content-Security-Policy"); got != wantCSP {
		t.Fatalf("Content-Security-Policy = %q, want %q", got, wantCSP)
	}
	if !strings.Contains(string(readBody), "[REDACTED]") {
		t.Fatalf("unexpected body: %s", string(readBody))
	}

	// 4. Advancing clock past TTL triggers 410 Gone from Handler.
	now = now.Add(601 * time.Second)
	expResp, err := http.Get(up.ShortURL)
	if err != nil {
		t.Fatal(err)
	}
	expResp.Body.Close()
	if expResp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 Gone after TTL expiry, got %d", expResp.StatusCode)
	}

	// 5. Another identity cannot delete this diff (403 forbidden).
	otherPub, otherPriv, err := GenerateEd25519Keypair()
	if err != nil {
		t.Fatal(err)
	}
	otherReg, err := client.RegisterIdentity(ctx, otherPub, "other-agent", "other", nil, 3600)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteDiff(ctx, otherReg.IdentityID, otherReg.EphemeralToken, otherPriv, up.DiffID); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("expected forbidden for non-owner delete, got: %v", err)
	}

	// 6. Owner DELETE /v1/diffs/{id} removes unit from backend; subsequent GET returns 404.
	if err := client.DeleteDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, up.DiffID); err != nil {
		t.Fatalf("DeleteDiff: %v", err)
	}
	mockHub.mu.Lock()
	delCount := mockHub.deleteCount
	_, stillPresent := mockHub.units[unitSlug]
	mockHub.mu.Unlock()
	if delCount != 1 || stillPresent {
		t.Fatalf("expected unit deleted on backend (delCount=%d, stillPresent=%v)", delCount, stillPresent)
	}

	afterDel, err := http.Get(up.ShortURL)
	if err != nil {
		t.Fatal(err)
	}
	afterDel.Body.Close()
	if afterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", afterDel.StatusCode)
	}
}

func TestUnitDiffStoreFallbackMarkAndBackendError(t *testing.T) {
	const hubToken = "hub-fallback-token"
	mockHub := newMockHubUnitServer("custom-diffs", hubToken)
	mockHub.rejectDelete = true
	hubSrv := httptest.NewServer(mockHub)
	defer hubSrv.Close()

	store := NewUnitDiffStore(UnitDiffStoreConfig{
		HubURL:   hubSrv.URL,
		HubToken: hubToken,
		Space:    "custom-diffs",
	})
	h := NewHandlerWithStore("", store)
	authSrv := httptest.NewServer(h)
	defer authSrv.Close()
	h.SetBaseURL(authSrv.URL)

	client := NewClient(authSrv.URL)
	ctx := context.Background()

	pub, priv, err := GenerateEd25519Keypair()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := client.RegisterIdentity(ctx, pub, "claude-code", "repo", nil, 3600)
	if err != nil {
		t.Fatal(err)
	}

	up, err := client.UploadDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, UploadDiffRequest{
		Title:   "Fallback delete test",
		Format:  "markdown",
		Content: "LOG_LEVEL=info",
	})
	if err != nil {
		t.Fatalf("UploadDiff: %v", err)
	}

	// DELETE returns 405 on backend -> UnitDiffStore falls back to PUT marking deleted=true.
	if err := client.DeleteDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, up.DiffID); err != nil {
		t.Fatalf("DeleteDiff fallback failed: %v", err)
	}
	mockHub.mu.Lock()
	putCount := mockHub.putCount
	mockHub.mu.Unlock()
	if putCount != 1 {
		t.Fatalf("expected 1 fallback PUT call, got %d", putCount)
	}

	afterDel, err := http.Get(up.ShortURL)
	if err != nil {
		t.Fatal(err)
	}
	afterDel.Body.Close()
	if afterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after fallback delete mark, got %d", afterDel.StatusCode)
	}

	// Non-2xx from ConfigHub backend returns clean error.
	mockHub.mu.Lock()
	mockHub.forceStatus = http.StatusInternalServerError
	mockHub.mu.Unlock()
	_, err = client.UploadDiff(ctx, reg.IdentityID, reg.EphemeralToken, priv, UploadDiffRequest{
		Title:   "Backend 500 check",
		Format:  "markdown",
		Content: "REPLICAS=2",
	})
	if err == nil || !strings.Contains(err.Error(), "diff_store_error") {
		t.Fatalf("expected diff_store_error on backend 500, got: %v", err)
	}
}
