package agentauth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type nativeMockUnit struct {
	UnitID        string            `json:"UnitID"`
	SpaceID       string            `json:"SpaceID"`
	Slug          string            `json:"Slug"`
	DisplayName   string            `json:"DisplayName"`
	ToolchainType string            `json:"ToolchainType"`
	Unreleasable  bool              `json:"Unreleasable"`
	Labels        map[string]string `json:"Labels,omitempty"`
	rawData       []byte
}

type mockNativeConfigHubServer struct {
	mu       sync.Mutex
	token    string
	spaceID  string
	spaceSl  string
	nextSeq  int
	byUnitID map[string]*nativeMockUnit
	bySlug   map[string]*nativeMockUnit
}

func newMockNativeConfigHubServer(spaceSlug, token string) *mockNativeConfigHubServer {
	return &mockNativeConfigHubServer{
		token:    token,
		spaceID:  "11111111-2222-3333-4444-555555555555",
		spaceSl:  spaceSlug,
		byUnitID: map[string]*nativeMockUnit{},
		bySlug:   map[string]*nativeMockUnit{},
	}
}

func (m *mockNativeConfigHubServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if m.token != "" && r.Header.Get("Authorization") != "Bearer "+m.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// GET /api/space?where=Slug='...'
	if r.URL.Path == "/api/space" && r.Method == http.MethodGet {
		where := r.URL.Query().Get("where")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(where, "'"+m.spaceSl+"'") {
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Space": map[string]any{"SpaceID": m.spaceID, "Slug": m.spaceSl}},
			})
			return
		}
		_, _ = w.Write([]byte("[]"))
		return
	}

	unitBase := "/api/space/" + m.spaceID + "/unit"
	switch {
	case r.URL.Path == unitBase && r.Method == http.MethodGet:
		where := r.URL.Query().Get("where")
		var out []map[string]any
		for _, u := range m.byUnitID {
			if where == "" || strings.Contains(where, "'"+u.Slug+"'") {
				out = append(out, map[string]any{"Unit": u})
			}
		}
		if out == nil {
			out = []map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)

	case r.URL.Path == unitBase && r.Method == http.MethodPost:
		var req struct {
			Slug          string            `json:"Slug"`
			DisplayName   string            `json:"DisplayName"`
			ToolchainType string            `json:"ToolchainType"`
			Unreleasable  bool              `json:"Unreleasable"`
			Labels        map[string]string `json:"Labels"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Slug == "" || req.ToolchainType != "AppConfig/JSON" || !req.Unreleasable {
			http.Error(w, "native unit requires Slug, ToolchainType=AppConfig/JSON, Unreleasable=true", http.StatusBadRequest)
			return
		}
		if existing, ok := m.bySlug[req.Slug]; ok {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(existing)
			return
		}
		m.nextSeq++
		u := &nativeMockUnit{
			UnitID:        fmt.Sprintf("aaaaaaaa-bbbb-cccc-dddd-%012d", m.nextSeq),
			SpaceID:       m.spaceID,
			Slug:          req.Slug,
			DisplayName:   req.DisplayName,
			ToolchainType: req.ToolchainType,
			Unreleasable:  req.Unreleasable,
			Labels:        req.Labels,
		}
		m.byUnitID[u.UnitID] = u
		m.bySlug[u.Slug] = u
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(u)

	case strings.HasPrefix(r.URL.Path, unitBase+"/") && strings.HasSuffix(r.URL.Path, "/data"):
		unitID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, unitBase+"/"), "/data")
		u, ok := m.byUnitID[unitID]
		if !ok {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			u.rawData = raw
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(u)
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(u.rawData)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}

	case strings.HasPrefix(r.URL.Path, unitBase+"/"):
		unitID := strings.TrimPrefix(r.URL.Path, unitBase+"/")
		u, ok := m.byUnitID[unitID]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodDelete {
			delete(m.byUnitID, unitID)
			delete(m.bySlug, u.Slug)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

	default:
		http.NotFound(w, r)
	}
}

func TestNativeConfigHubRESTAdapterForDiffsAndEnvInvites(t *testing.T) {
	const (
		token = "native-jwt-token"
		space = "ephemeral-shares"
	)
	mockHub := newMockNativeConfigHubServer(space, token)
	hubSrv := httptest.NewServer(mockHub)
	defer hubSrv.Close()

	// Replica #1 backed by native UUID REST
	diffStore1 := NewUnitDiffStore(UnitDiffStoreConfig{HubURL: hubSrv.URL, HubToken: token, Space: space})
	invStore1 := NewUnitEnvInviteStore(UnitEnvInviteStoreConfig{HubURL: hubSrv.URL, HubToken: token, Space: space})
	h1 := NewHandlerWithStores("", diffStore1, invStore1)
	srv1 := httptest.NewServer(h1)
	defer srv1.Close()
	h1.SetBaseURL(srv1.URL)

	// Replica #2 (fresh empty caches!) pointed at the same native ConfigHub Space
	diffStore2 := NewUnitDiffStore(UnitDiffStoreConfig{HubURL: hubSrv.URL, HubToken: token, Space: space})
	invStore2 := NewUnitEnvInviteStore(UnitEnvInviteStoreConfig{HubURL: hubSrv.URL, HubToken: token, Space: space})
	h2 := NewHandlerWithStores("", diffStore2, invStore2)
	srv2 := httptest.NewServer(h2)
	defer srv2.Close()
	h2.SetBaseURL(srv2.URL)

	ctx := context.Background()
	c1 := NewClient(srv1.URL)
	c2 := NewClient(srv2.URL)

	// 1. Diff lifecycle across stateless replicas via native UUID /api/space/{id}/unit/{id}/data
	rec := &StoredDiffRecord{
		ID:         "diff_native_1",
		ShortID:    "abc123xy",
		Title:      "Checkout tuning",
		Format:     "markdown",
		Content:    "# Diff\nRATE_LIMIT: 60 -> 250\n",
		SHA256:     "deadbeef",
		Visibility: "unlisted_link",
		ExpiresAt:  time.Now().UTC().Add(time.Hour),
	}
	if err := diffStore1.SaveDiff(ctx, rec); err != nil {
		t.Fatalf("native SaveDiff: %v", err)
	}
	gotDiff, err := diffStore2.GetDiffByShortID(ctx, "abc123xy")
	if err != nil || gotDiff.Content != rec.Content {
		t.Fatalf("native cross-replica GetDiffByShortID: err=%v got=%+v", err, gotDiff)
	}
	if err := diffStore1.MarkDiffDeleted(ctx, "diff_native_1"); err != nil {
		t.Fatalf("native MarkDiffDeleted: %v", err)
	}
	if _, err := diffStore2.GetDiffByShortID(ctx, "abc123xy"); err != ErrDiffNotFound {
		t.Fatalf("expected ErrDiffNotFound after native delete, got %v", err)
	}

	// 2. Full Tier 2 X25519 Env Invite lifecycle across stateless replicas via native UUID REST
	inv, err := c1.CreateEnvInvite(ctx, CreateEnvInviteRequest{
		AppName:        "shop-api",
		Variant:        "staging",
		Mode:           "test",
		NonSecretEnv:   map[string]string{"APP_ENV": "staging", "RATE_LIMIT": "250"},
		SecretKeyNames: []string{"STRIPE_TEST_KEY"},
		TTLSeconds:     3600,
	})
	if err != nil {
		t.Fatalf("native CreateEnvInvite: %v", err)
	}

	bobPub, bobPriv, err := GenerateX25519Keypair()
	if err != nil {
		t.Fatal(err)
	}
	joinReq, err := c2.RequestEnvInvite(ctx, inv.InviteCode, bobPub, "bob@laptop")
	if err != nil {
		t.Fatalf("native RequestEnvInvite on replica #2: %v", err)
	}
	secretPayload, _ := json.Marshal(map[string]string{"STRIPE_TEST_KEY": "sk_" + "test_native_777"})
	ephPub, sealedCT, err := SealToPublicKey(bobPub, secretPayload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.ApproveEnvInvite(ctx, inv.InviteCode, inv.OwnerToken, ApproveEnvInviteRequest{
		RequestID:          joinReq.RequestID,
		Action:             "approve",
		EphemeralPublicKey: ephPub,
		SealedCiphertext:   sealedCT,
	}); err != nil {
		t.Fatalf("native ApproveEnvInvite on replica #2: %v", err)
	}
	grant, err := c1.FetchEnvGrant(ctx, inv.InviteCode, joinReq.RequestID)
	if err != nil || grant.Status != "approved" {
		t.Fatalf("native FetchEnvGrant on replica #1: err=%v grant=%+v", err, grant)
	}
	plain, err := OpenSealed(bobPriv, grant.EphemeralPublicKey, grant.SealedCiphertext)
	if err != nil || !strings.Contains(string(plain), "sk_" + "test_native_777") {
		t.Fatalf("OpenSealed failed: err=%v plain=%s", err, plain)
	}
	consumed, err := c2.FetchEnvGrant(ctx, inv.InviteCode, joinReq.RequestID)
	if err != nil || consumed.Status != "consumed" || consumed.SealedCiphertext != "" {
		t.Fatalf("expected consumed+wiped grant on replica #2, got err=%v grant=%+v", err, consumed)
	}
	if err := c2.RevokeEnvInvite(ctx, inv.InviteCode, inv.OwnerToken); err != nil {
		t.Fatalf("native RevokeEnvInvite: %v", err)
	}
}
