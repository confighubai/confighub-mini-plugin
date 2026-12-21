package agentauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	DefaultTTLSeconds = 3600
	MinTTLSeconds     = 300
	MaxDiffTTLSeconds = 7 * 24 * 3600
	MaxIdentityTTL    = 24 * 3600
	MaxDiffBytes      = 512 * 1024
)

// RegisterIdentityRequest matches POST /v1/agent/identity in docs/auth-contract.md.
type RegisterIdentityRequest struct {
	KeyAlgorithm   string          `json:"key_algorithm"`
	PublicKey      string          `json:"public_key"`
	AgentName      string          `json:"agent_name"`
	WorkspaceLabel string          `json:"workspace_label,omitempty"`
	RequestedScope *RequestedScope `json:"requested_scope,omitempty"`
	TTLSeconds     int             `json:"ttl_seconds,omitempty"`
}

type RequestedScope struct {
	Role      string `json:"role,omitempty"`
	SpaceHint string `json:"space_hint,omitempty"`
}

// IdentityResponse is returned on POST /v1/agent/identity and GET /v1/agent/identity/{id}/status.
type IdentityResponse struct {
	IdentityID          string        `json:"identity_id"`
	Status              string        `json:"status"` // unclaimed | claimed | revoked | expired
	ClaimURL            string        `json:"claim_url,omitempty"`
	ClaimCode           string        `json:"claim_code,omitempty"`
	EphemeralToken      string        `json:"ephemeral_token,omitempty"`
	ExpiresAt           string        `json:"expires_at"`
	PollURL             string        `json:"poll_url,omitempty"`
	PollIntervalSeconds int           `json:"poll_interval_seconds,omitempty"`
	OrganizationID      string        `json:"organization_id,omitempty"`
	GrantedScope        *GrantedScope `json:"granted_scope,omitempty"`
}

type GrantedScope struct {
	Role   string   `json:"role"`             // read_only | propose_only
	Spaces []string `json:"spaces,omitempty"` // explicit claimed Spaces
}

// ClaimDecisionRequest authorizes or declines an unclaimed ephemeral agent identity.
type ClaimDecisionRequest struct {
	Action         string        `json:"action"` // approve | revoke
	OrganizationID string        `json:"organization_id,omitempty"`
	GrantedScope   *GrantedScope `json:"granted_scope,omitempty"`
	ClaimedBy      string        `json:"claimed_by,omitempty"`
}

// UploadDiffRequest matches POST /v1/diffs in docs/auth-contract.md.
type UploadDiffRequest struct {
	Title         string `json:"title"`
	Format        string `json:"format"` // markdown | html
	Content       string `json:"content"`
	ContentSHA256 string `json:"content_sha256"`
	RedactedCount int    `json:"redacted_count,omitempty"`
	TTLSeconds    int    `json:"ttl_seconds,omitempty"`
	Visibility    string `json:"visibility,omitempty"` // unlisted_link | org_only
}

// UploadDiffResponse is returned by POST /v1/diffs.
type UploadDiffResponse struct {
	DiffID        string `json:"diff_id"`
	ShortURL      string `json:"short_url"`
	ExpiresAt     string `json:"expires_at"`
	TTLSeconds    int    `json:"ttl_seconds"`
	ContentSHA256 string `json:"content_sha256"`
}

type storedIdentity struct {
	id         string
	pubKey     ed25519.PublicKey
	pubKeySHA  string
	agentName  string
	workspace  string
	reqScope   *RequestedScope
	token      string
	claimCode  string
	status     string
	orgID      string
	scope      *GrantedScope
	claimedBy  string
	expiresAt  time.Time
	createdAt  time.Time
}

// Handler implements the complete docs/auth-contract.md HTTP surface:
//   - GET /auth.md
//   - POST /v1/agent/identity
//   - GET /v1/agent/identity/{id}/status (Ed25519 PoP verified)
//   - GET & POST /claim/{code}
//   - POST /v1/diffs (server-side defense-in-depth secret rejection 422)
//   - GET /d/{short_id} (strict CSP/sandbox headers + 410 Gone expiry)
//   - DELETE /v1/diffs/{id}
type Handler struct {
	baseURL     string
	now         func() time.Time
	diffStore   DiffStore
	inviteStore EnvInviteStore

	mu          sync.RWMutex
	identities  map[string]*storedIdentity
	byToken     map[string]*storedIdentity
	byClaim     map[string]*storedIdentity
	proxyGrants map[string]*storedProxyGrant
}

// NewHandlerWithStores creates a contract handler backed by the provided
// DiffStore and EnvInviteStore. Nil stores default to in-memory stores.
// BaseURL defaults to https://confighub.com if empty.
func NewHandlerWithStores(baseURL string, diffStore DiffStore, inviteStore EnvInviteStore) *Handler {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "https://confighub.com"
	}
	if diffStore == nil {
		diffStore = NewMemoryDiffStore()
	}
	if inviteStore == nil {
		inviteStore = NewMemoryEnvInviteStore()
	}
	return &Handler{
		baseURL:     baseURL,
		now:         time.Now,
		diffStore:   diffStore,
		inviteStore: inviteStore,
		identities:  map[string]*storedIdentity{},
		byToken:     map[string]*storedIdentity{},
		byClaim:     map[string]*storedIdentity{},
		proxyGrants: map[string]*storedProxyGrant{},
	}
}

// NewHandlerWithStore creates a contract handler backed by the provided DiffStore
// and an in-memory EnvInviteStore.
func NewHandlerWithStore(baseURL string, diffStore DiffStore) *Handler {
	return NewHandlerWithStores(baseURL, diffStore, NewMemoryEnvInviteStore())
}

// NewHandler creates a contract handler. BaseURL defaults to https://confighub.com if empty.
func NewHandler(baseURL string) *Handler {
	return NewHandlerWithStore(baseURL, NewMemoryDiffStore())
}

func (h *Handler) SetBaseURL(u string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.baseURL = strings.TrimRight(strings.TrimSpace(u), "/")
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/auth.md" && r.Method == http.MethodGet:
		h.serveAuthMD(w)
	case path == "/v1/agent/identity" && r.Method == http.MethodPost:
		h.handleCreateIdentity(w, r)
	case strings.HasPrefix(path, "/v1/agent/identity/") && strings.HasSuffix(path, "/status") && r.Method == http.MethodGet:
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/agent/identity/"), "/status")
		h.handleIdentityStatus(w, r, id)
	case strings.HasPrefix(path, "/claim/"):
		code := strings.TrimPrefix(path, "/claim/")
		if r.Method == http.MethodGet {
			h.handleGetClaim(w, code)
		} else if r.Method == http.MethodPost {
			h.handlePostClaim(w, r, code)
		} else {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case path == "/v1/diffs" && r.Method == http.MethodPost:
		h.handleCreateDiff(w, r)
	case strings.HasPrefix(path, "/v1/diffs/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(path, "/v1/diffs/")
		h.handleDeleteDiff(w, r, id)
	case strings.HasPrefix(path, "/d/") && r.Method == http.MethodGet:
		shortID := strings.TrimPrefix(path, "/d/")
		h.handleReadDiff(w, r, shortID)
	case path == "/v1/env-invites" && r.Method == http.MethodPost:
		h.handleCreateEnvInvite(w, r)
	case strings.HasPrefix(path, "/v1/env-invites/"):
		h.handleEnvInviteSubroute(w, r)
	case strings.HasPrefix(path, "/env/") && r.Method == http.MethodGet:
		code := strings.TrimPrefix(path, "/env/")
		h.handleGetEnvInvitePage(w, r, code)
	case path == "/v1/proxy/grants" && r.Method == http.MethodPost:
		h.handleCreateProxyGrant(w, r)
	case strings.HasPrefix(path, "/v1/proxy/grants/"):
		h.handleProxyGrantManage(w, r)
	case strings.HasPrefix(path, "/v1/proxy/"):
		h.handleProxyForward(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) serveAuthMD(w http.ResponseWriter) {
	h.mu.RLock()
	base := h.baseURL
	h.mu.RUnlock()

	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	fmt.Fprintf(w, `# ConfigHub Zero-Install Agent Auth, Env Invites & Diff Contract

- **API Base URL:** %s
- **Key Algorithm:** ed25519 (identity PoP) · x25519 (E2E sealed-box env invites)
- **Register Ephemeral Identity:** POST %s/v1/agent/identity
- **Owner Browser Claim URL:** %s/claim/{claim_code}
- **Identity Status Poll (PoP signed):** GET %s/v1/agent/identity/{identity_id}/status
- **Hosted Redacted Short-Link Diffs:** POST %s/v1/diffs (TTL: 300s to 604800s)
- **Share Staging Env (Zero-Knowledge Sealed-Box Invite):** POST %s/v1/env-invites · GET %s/env/{invite_code}
- **Tier 3 Brokered Proxy Tokens (Zero Upstream Key Exposure):** POST %s/v1/proxy/grants · ANY %s/v1/proxy/{grant_id}/...

## Redaction Rules
Never upload unredacted credentials, private keys, or raw secret values. Run client-side secret redaction before calling POST /v1/diffs, seal test-mode keys client-side to the requester's X25519 public key for Tier 2 env invites, or mint scoped ch_proxy_ capability tokens via Tier 3 proxy grants so callers never possess the upstream API key.
`, base, base, base, base, base, base, base, base, base)
}

func (h *Handler) handleCreateIdentity(w http.ResponseWriter, r *http.Request) {
	var req RegisterIdentityRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if !strings.EqualFold(strings.TrimSpace(req.KeyAlgorithm), "ed25519") {
		writeJSONError(w, http.StatusBadRequest, "unsupported_key_algorithm", "key_algorithm must be ed25519")
		return
	}
	pubRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PublicKey))
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		writeJSONError(w, http.StatusBadRequest, "invalid_public_key", "public_key must be Base64-encoded 32-byte Ed25519 public key")
		return
	}
	agentName := strings.TrimSpace(req.AgentName)
	if agentName == "" || len(agentName) > 64 {
		writeJSONError(w, http.StatusBadRequest, "invalid_agent_name", "agent_name must be 1..64 characters")
		return
	}
	if len(req.WorkspaceLabel) > 128 {
		writeJSONError(w, http.StatusBadRequest, "invalid_workspace_label", "workspace_label must be <= 128 characters")
		return
	}
	ttl := req.TTLSeconds
	if ttl == 0 {
		ttl = DefaultTTLSeconds
	}
	if ttl < MinTTLSeconds || ttl > MaxIdentityTTL {
		writeJSONError(w, http.StatusBadRequest, "invalid_ttl", "ttl_seconds must be between 300 and 86400")
		return
	}

	now := h.now().UTC()
	id := "agid_" + randomHex(12)
	token := "cheph_" + randomHex(24)
	code := fmt.Sprintf("CH-%s-%s", strings.ToUpper(randomHex(2)), strings.ToUpper(randomHex(2)))
	sum := sha256.Sum256(pubRaw)

	rec := &storedIdentity{
		id:        id,
		pubKey:    ed25519.PublicKey(pubRaw),
		pubKeySHA: hex.EncodeToString(sum[:]),
		agentName: agentName,
		workspace: strings.TrimSpace(req.WorkspaceLabel),
		reqScope:  req.RequestedScope,
		token:     token,
		claimCode: code,
		status:    "unclaimed",
		expiresAt: now.Add(time.Duration(ttl) * time.Second),
		createdAt: now,
	}

	h.mu.Lock()
	base := h.baseURL
	h.identities[id] = rec
	h.byToken[token] = rec
	h.byClaim[code] = rec
	h.mu.Unlock()

	writeJSON(w, http.StatusCreated, IdentityResponse{
		IdentityID:          rec.id,
		Status:              rec.status,
		ClaimURL:            base + "/claim/" + rec.claimCode,
		ClaimCode:           rec.claimCode,
		EphemeralToken:      rec.token,
		ExpiresAt:           rec.expiresAt.Format(time.RFC3339),
		PollURL:             "/v1/agent/identity/" + rec.id + "/status",
		PollIntervalSeconds: 3,
	})
}

func (h *Handler) handleIdentityStatus(w http.ResponseWriter, r *http.Request, id string) {
	rec, code, msg := h.authenticatePoP(r, id)
	if rec == nil {
		writeJSONError(w, code, "unauthorized", msg)
		return
	}
	h.mu.Lock()
	h.refreshExpiryLocked(rec)
	resp := h.toIdentityResponseLocked(rec)
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleGetClaim(w http.ResponseWriter, code string) {
	h.mu.Lock()
	rec := h.byClaim[strings.TrimSpace(code)]
	if rec == nil {
		h.mu.Unlock()
		http.NotFound(w, &http.Request{})
		return
	}
	h.refreshExpiryLocked(rec)
	esc := html.EscapeString
	status, agentName, workspace, fp, expires := rec.status, rec.agentName, rec.workspace, rec.pubKeySHA[:16], rec.expiresAt.Format(time.RFC3339)
	hint := ""
	if rec.reqScope != nil {
		hint = fmt.Sprintf("%s (%s)", rec.reqScope.Role, rec.reqScope.SpaceHint)
	}
	h.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'")
	formHTML := ""
	if status == "unclaimed" {
		formHTML = fmt.Sprintf(`
<form method="POST" action="/claim/%s" style="margin-top:16px;padding-top:14px;border-top:1px solid #d4ded6">
  <label style="display:block;margin-bottom:8px">Organization ID <input name="organization_id" value="org_default" style="width:100%%;padding:6px 8px;margin-top:3px"></label>
  <label style="display:block;margin-bottom:8px">Allowed Spaces (comma-separated) <input name="spaces" value="%s" style="width:100%%;padding:6px 8px;margin-top:3px"></label>
  <label style="display:block;margin-bottom:8px">Role <select name="role" style="width:100%%;padding:6px 8px;margin-top:3px"><option value="propose_only" selected>propose_only (staging + propose prod)</option><option value="read_only">read_only</option></select></label>
  <label style="display:block;margin-bottom:12px">Your name / email <input name="claimed_by" placeholder="owner@example.com" style="width:100%%;padding:6px 8px;margin-top:3px"></label>
  <div style="display:flex;gap:10px">
    <button type="submit" name="action" value="approve" style="padding:9px 16px;background:#165b3d;color:#fff;border:0;border-radius:8px;font-weight:600;cursor:pointer">Claim &amp; Authorize</button>
    <button type="submit" name="action" value="decline" style="padding:9px 16px;background:#fbeaea;color:#8a1f1f;border:1px solid #e6b8b8;border-radius:8px;font-weight:600;cursor:pointer">Decline / Revoke</button>
  </div>
</form>`, esc(code), esc(strings.TrimSpace(workspace)+"-staging"))
	}
	fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Claim ConfigHub Agent Identity</title>
<style>body{font:15px/1.55 -apple-system,BlinkMacSystemFont,sans-serif;background:#f4f6f2;color:#163029;margin:0;padding:28px 16px}main{max-width:600px;margin:0 auto;background:#fff;border:1px solid #d4ded6;border-radius:14px;padding:24px}code{background:#eef2ed;padding:2px 6px;border-radius:5px;font-family:ui-monospace,Menlo,monospace}</style></head>
<body><main><h1>Authorize Ephemeral Agent Key</h1>
<p><strong>Code:</strong> <code>%s</code> · <strong>Status:</strong> <code>%s</code></p>
<p><strong>Agent:</strong> %s · <strong>Workspace:</strong> %s</p>
<p><strong>Key Fingerprint (SHA-256):</strong> <code>%s</code></p>
<p><strong>Requested Hint (untrusted client hint):</strong> %s</p>
<p><strong>Expires:</strong> <code>%s</code></p>%s</main></body></html>`,
		esc(code), esc(status), esc(agentName), esc(workspace), esc(fp), esc(hint), esc(expires), formHTML)
}

func (h *Handler) handlePostClaim(w http.ResponseWriter, r *http.Request, code string) {
	var req ClaimDecisionRequest
	isForm := strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/x-www-form-urlencoded")
	if isForm {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
		var spaces []string
		for _, s := range strings.Split(r.FormValue("spaces"), ",") {
			if s = strings.TrimSpace(s); s != "" {
				spaces = append(spaces, s)
			}
		}
		role := strings.TrimSpace(r.FormValue("role"))
		if role == "" {
			role = "propose_only"
		}
		req = ClaimDecisionRequest{
			Action:         r.FormValue("action"),
			OrganizationID: r.FormValue("organization_id"),
			ClaimedBy:      r.FormValue("claimed_by"),
			GrantedScope:   &GrantedScope{Role: role, Spaces: spaces},
		}
	} else {
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
			return
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	rec := h.byClaim[strings.TrimSpace(code)]
	if rec == nil {
		writeJSONError(w, http.StatusNotFound, "claim_not_found", "unknown claim code")
		return
	}
	h.refreshExpiryLocked(rec)
	if rec.status == "expired" || rec.status == "revoked" {
		writeJSONError(w, http.StatusConflict, "identity_"+rec.status, "identity can no longer be modified")
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "approve":
		orgID := strings.TrimSpace(req.OrganizationID)
		if orgID == "" {
			orgID = "org_default"
		}
		scope := req.GrantedScope
		if scope == nil {
			scope = &GrantedScope{Role: "propose_only"}
		}
		if scope.Role != "read_only" && scope.Role != "propose_only" {
			writeJSONError(w, http.StatusBadRequest, "invalid_scope_role", "granted_scope.role must be read_only or propose_only")
			return
		}
		rec.status = "claimed"
		rec.orgID = orgID
		rec.scope = scope
		rec.claimedBy = strings.TrimSpace(req.ClaimedBy)
	case "revoke", "decline":
		rec.status = "revoked"
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_action", "action must be approve or revoke")
		return
	}
	if isForm {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><title>ConfigHub Claim Updated</title><body style="font:15px/1.55 sans-serif;padding:28px"><h1>Agent key %s: %s</h1><p>You can close this tab and return to your terminal or agent.</p></body></html>`,
			html.EscapeString(code), html.EscapeString(rec.status))
		return
	}
	writeJSON(w, http.StatusOK, h.toIdentityResponseLocked(rec))
}

func (h *Handler) handleCreateDiff(w http.ResponseWriter, r *http.Request) {
	// Optional identity auth (required when visibility=org_only)
	var ownerID, orgID, status string
	if authHdr := strings.TrimSpace(r.Header.Get("Authorization")); authHdr != "" {
		rec, code, msg := h.authenticatePoP(r, "")
		if rec == nil {
			writeJSONError(w, code, "unauthorized", msg)
			return
		}
		ownerID = rec.id
		orgID = rec.orgID
		status = rec.status
	}

	var req UploadDiffRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxDiffBytes+8192)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || len(title) > 160 {
		writeJSONError(w, http.StatusBadRequest, "invalid_title", "title must be 1..160 characters")
		return
	}
	if req.Format != "markdown" && req.Format != "html" {
		writeJSONError(w, http.StatusBadRequest, "invalid_format", "format must be markdown or html")
		return
	}
	if len(req.Content) == 0 || len(req.Content) > MaxDiffBytes {
		writeJSONError(w, http.StatusBadRequest, "invalid_content_size", "content must be 1..524288 bytes")
		return
	}
	sum := sha256.Sum256([]byte(req.Content))
	wantHash := hex.EncodeToString(sum[:])
	if !strings.EqualFold(strings.TrimSpace(req.ContentSHA256), wantHash) {
		writeJSONError(w, http.StatusBadRequest, "checksum_mismatch", "content_sha256 does not match content")
		return
	}
	visibility := strings.TrimSpace(req.Visibility)
	if visibility == "" {
		visibility = "unlisted_link"
	}
	if visibility != "unlisted_link" && visibility != "org_only" {
		writeJSONError(w, http.StatusBadRequest, "invalid_visibility", "visibility must be unlisted_link or org_only")
		return
	}
	if visibility == "org_only" && (status != "claimed" || orgID == "") {
		writeJSONError(w, http.StatusForbidden, "org_membership_required", "org_only diffs require a claimed agent identity")
		return
	}

	ttl := req.TTLSeconds
	if ttl == 0 {
		ttl = 86400
	}
	if ttl < MinTTLSeconds || ttl > MaxDiffTTLSeconds {
		writeJSONError(w, http.StatusBadRequest, "invalid_ttl", "ttl_seconds must be between 300 and 604800")
		return
	}

	// Defense-in-depth server-side secret scan (422 Unprocessable Entity).
	if finding := scanUnredactedSecrets(title + "\n" + req.Content); finding != "" {
		writeJSONError(w, http.StatusUnprocessableEntity, "unredacted_credential_detected", "rejected unredacted secret pattern ("+finding+"); redact secrets client-side before uploading")
		return
	}

	now := h.now().UTC()
	diffID := "diff_" + randomHex(12)
	shortID := base64.RawURLEncoding.EncodeToString(randomBytes(15)) // 120 bits entropy
	rec := &StoredDiffRecord{
		ID:         diffID,
		ShortID:    shortID,
		OwnerID:    ownerID,
		OrgID:      orgID,
		Title:      title,
		Format:     req.Format,
		Content:    req.Content,
		SHA256:     wantHash,
		Visibility: visibility,
		ExpiresAt:  now.Add(time.Duration(ttl) * time.Second),
	}

	if err := h.diffStore.SaveDiff(r.Context(), rec); err != nil {
		writeJSONError(w, http.StatusBadGateway, "diff_store_error", err.Error())
		return
	}

	h.mu.RLock()
	base := h.baseURL
	h.mu.RUnlock()

	writeJSON(w, http.StatusCreated, UploadDiffResponse{
		DiffID:        rec.ID,
		ShortURL:      base + "/d/" + rec.ShortID,
		ExpiresAt:     rec.ExpiresAt.Format(time.RFC3339),
		TTLSeconds:    ttl,
		ContentSHA256: rec.SHA256,
	})
}

func (h *Handler) handleReadDiff(w http.ResponseWriter, r *http.Request, shortID string) {
	rec, err := h.diffStore.GetDiffByShortID(r.Context(), strings.TrimSpace(shortID))
	if errors.Is(err, ErrDiffExpired) {
		http.Error(w, "diff link expired", http.StatusGone)
		return
	}
	if errors.Is(err, ErrDiffNotFound) || rec == nil || rec.Deleted {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "diff_store_error", err.Error())
		return
	}

	now := h.now().UTC()
	if !now.Before(rec.ExpiresAt) {
		http.Error(w, "diff link expired", http.StatusGone)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Cache-Control", "no-store")
	if rec.Format == "html" {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	}
	_, _ = io.WriteString(w, rec.Content)
}

func (h *Handler) handleDeleteDiff(w http.ResponseWriter, r *http.Request, diffID string) {
	recID, code, msg := h.authenticatePoP(r, "")
	if recID == nil {
		writeJSONError(w, code, "unauthorized", msg)
		return
	}
	diffID = strings.TrimSpace(diffID)
	if getter, ok := h.diffStore.(diffByIDGetter); ok {
		d, err := getter.GetDiffByID(r.Context(), diffID)
		if errors.Is(err, ErrDiffNotFound) || d == nil || d.Deleted {
			writeJSONError(w, http.StatusNotFound, "not_found", "unknown diff")
			return
		}
		if err != nil && !errors.Is(err, ErrDiffExpired) {
			writeJSONError(w, http.StatusBadGateway, "diff_store_error", err.Error())
			return
		}
		if d.OwnerID != "" && d.OwnerID != recID.id {
			writeJSONError(w, http.StatusForbidden, "forbidden", "diff belongs to another identity")
			return
		}
	}
	if err := h.diffStore.MarkDiffDeleted(r.Context(), diffID); err != nil {
		if errors.Is(err, ErrDiffNotFound) {
			writeJSONError(w, http.StatusNotFound, "not_found", "unknown diff")
			return
		}
		writeJSONError(w, http.StatusBadGateway, "diff_store_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) authenticatePoP(r *http.Request, expectID string) (*storedIdentity, int, string) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "Bearer ") {
		return nil, http.StatusUnauthorized, "missing Bearer ephemeral token"
	}
	token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))

	h.mu.RLock()
	rec := h.byToken[token]
	h.mu.RUnlock()
	if rec == nil {
		return nil, http.StatusUnauthorized, "invalid ephemeral token"
	}
	if expectID != "" && rec.id != expectID {
		return nil, http.StatusForbidden, "token does not match identity_id"
	}
	keyID := strings.TrimSpace(r.Header.Get("X-ConfigHub-Key-Id"))
	sigB64 := strings.TrimSpace(r.Header.Get("X-ConfigHub-Signature"))
	ts := strings.TrimSpace(r.Header.Get("X-ConfigHub-Timestamp"))
	if keyID == "" || keyID != rec.id {
		return nil, http.StatusUnauthorized, "invalid X-ConfigHub-Key-Id"
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return nil, http.StatusUnauthorized, "invalid signature encoding"
	}
	payload := popMessage(r.Method, r.URL.Path, ts)
	if !ed25519.Verify(rec.pubKey, []byte(payload), sig) {
		return nil, http.StatusUnauthorized, "invalid Ed25519 PoP signature"
	}
	return rec, http.StatusOK, ""
}

func (h *Handler) refreshExpiryLocked(rec *storedIdentity) {
	if rec.status == "expired" || rec.status == "revoked" {
		return
	}
	if !h.now().UTC().Before(rec.expiresAt) {
		rec.status = "expired"
	}
}

func (h *Handler) toIdentityResponseLocked(rec *storedIdentity) IdentityResponse {
	return IdentityResponse{
		IdentityID:     rec.id,
		Status:         rec.status,
		OrganizationID: rec.orgID,
		GrantedScope:   rec.scope,
		ExpiresAt:      rec.expiresAt.Format(time.RFC3339),
	}
}

var unredactedPatterns = []struct {
	label string
	re    *regexp.Regexp
}{
	{"stripe_live_key", regexp.MustCompile(`\b(?:sk|rk|pk)_live_[A-Za-z0-9]{10,}\b`)},
	{"openai_api_key", regexp.MustCompile(`\bsk-(?:proj|svcacct|admin)-[A-Za-z0-9_\-]{16,}\b`)},
	{"anthropic_api_key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_\-]{16,}\b`)},
	{"github_pat", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9_]{16,}\b`)},
	{"gitlab_pat", regexp.MustCompile(`\bglpat-[A-Za-z0-9\-_]{16,}\b`)},
	{"aws_access_key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"private_key_pem", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{"url_userinfo_password", regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:[^/\s@]{4,}@`)},
}

func scanUnredactedSecrets(text string) string {
	for _, p := range unredactedPatterns {
		if p.re.MatchString(text) {
			return p.label
		}
	}
	return ""
}

func popMessage(method, path, ts string) string {
	return method + "\n" + path + "\n" + ts
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func randomHex(nBytes int) string {
	return hex.EncodeToString(randomBytes(nBytes))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

// Client talks to any backend implementing the docs/auth-contract.md endpoints.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewClient builds a contract client targeting baseURL.
func NewClient(baseURL string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

// GenerateEd25519Keypair creates a fresh client-side Ed25519 keypair.
func GenerateEd25519Keypair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

func (c *Client) FetchDiscovery(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/auth.md", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET /auth.md returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return string(body), nil
}

func (c *Client) RegisterIdentity(ctx context.Context, pub ed25519.PublicKey, agentName, workspace string, scope *RequestedScope, ttlSeconds int) (*IdentityResponse, error) {
	payload, err := json.Marshal(RegisterIdentityRequest{
		KeyAlgorithm:   "ed25519",
		PublicKey:      base64.StdEncoding.EncodeToString(pub),
		AgentName:      agentName,
		WorkspaceLabel: workspace,
		RequestedScope: scope,
		TTLSeconds:     ttlSeconds,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/agent/identity", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out IdentityResponse
	if err := decodeContractResponse(resp, http.StatusCreated, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) PollStatus(ctx context.Context, identityID, token string, priv ed25519.PrivateKey) (*IdentityResponse, error) {
	path := "/v1/agent/identity/" + identityID + "/status"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	signPoPRequest(req, identityID, token, priv)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out IdentityResponse
	if err := decodeContractResponse(resp, http.StatusOK, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UploadDiff(ctx context.Context, identityID, token string, priv ed25519.PrivateKey, diff UploadDiffRequest) (*UploadDiffResponse, error) {
	if diff.ContentSHA256 == "" && diff.Content != "" {
		sum := sha256.Sum256([]byte(diff.Content))
		diff.ContentSHA256 = hex.EncodeToString(sum[:])
	}
	payload, err := json.Marshal(diff)
	if err != nil {
		return nil, err
	}
	path := "/v1/diffs"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if identityID != "" && token != "" && len(priv) > 0 {
		signPoPRequest(req, identityID, token, priv)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out UploadDiffResponse
	if err := decodeContractResponse(resp, http.StatusCreated, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteDiff(ctx context.Context, identityID, token string, priv ed25519.PrivateKey, diffID string) error {
	path := "/v1/diffs/" + diffID
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	signPoPRequest(req, identityID, token, priv)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("DELETE %s returned %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func signPoPRequest(req *http.Request, identityID, token string, priv ed25519.PrivateKey) {
	ts := time.Now().UTC().Format(time.RFC3339)
	sig := ed25519.Sign(priv, []byte(popMessage(req.Method, req.URL.Path, ts)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-ConfigHub-Key-Id", identityID)
	req.Header.Set("X-ConfigHub-Timestamp", ts)
	req.Header.Set("X-ConfigHub-Signature", base64.StdEncoding.EncodeToString(sig))
}

func decodeContractResponse(resp *http.Response, wantStatus int, dst any) error {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != wantStatus {
		var apiErr struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &apiErr) == nil && apiErr.Error != "" {
			return fmt.Errorf("%s: %s", apiErr.Error, apiErr.Message)
		}
		return errors.New(fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
	}
	return json.Unmarshal(body, dst)
}
