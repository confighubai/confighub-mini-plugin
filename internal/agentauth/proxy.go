package agentauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultProxyTTLSeconds  = 24 * 3600
	MaxProxyTTLSeconds      = 7 * 24 * 3600
	DefaultProxyMaxRequests = 100
	MaxProxyResponseBytes   = 4 << 20
)

var proxyLiveSecretRE = regexp.MustCompile(`(?i)(^|[^a-z0-9])(sk_live_|rk_live_|pk_live_|whsec_live_)`)

// CreateProxyGrantRequest mints a Tier 3 brokered capability token (ch_proxy_...)
// so a friend or AI agent can call an upstream service without ever possessing
// the owner's real upstream API key. Revoking the grant requires zero upstream key rotation.
type CreateProxyGrantRequest struct {
	Service             string   `json:"service"`
	UpstreamURL         string   `json:"upstream_url"`
	UpstreamSecret      string   `json:"upstream_secret"`
	HeaderName          string   `json:"header_name,omitempty"`           // default: Authorization
	HeaderPrefix        string   `json:"header_prefix,omitempty"`         // default: "Bearer " (when HeaderName==Authorization)
	BaseURLEnv          string   `json:"base_url_env,omitempty"`          // e.g. OPENAI_BASE_URL
	TokenEnv            string   `json:"token_env,omitempty"`             // e.g. OPENAI_API_KEY
	Mode                string   `json:"mode,omitempty"`                  // default: test
	MaxRequests         int      `json:"max_requests,omitempty"`          // default: 100
	TTLSeconds          int      `json:"ttl_seconds,omitempty"`           // default: 86400
	AllowedMethods      []string `json:"allowed_methods,omitempty"`       // empty => GET, POST, PUT, PATCH, DELETE
	AllowedPathPrefixes []string `json:"allowed_path_prefixes,omitempty"` // empty => any path
	Label               string   `json:"label,omitempty"`
}

// CreateProxyGrantResponse is returned once when creating a Tier 3 proxy grant.
// UpstreamSecret is never returned.
type CreateProxyGrantResponse struct {
	GrantID     string `json:"grant_id"`
	Service     string `json:"service"`
	ProxyToken  string `json:"proxy_token"`
	OwnerToken  string `json:"owner_token"`
	ProxyURL    string `json:"proxy_url"`
	BaseURLEnv  string `json:"base_url_env,omitempty"`
	TokenEnv    string `json:"token_env,omitempty"`
	Mode        string `json:"mode"`
	MaxRequests int    `json:"max_requests"`
	ExpiresAt   string `json:"expires_at"`
}

// ProxyGrantStatus reports non-secret metadata and remaining budget for a grant.
type ProxyGrantStatus struct {
	GrantID      string `json:"grant_id"`
	Service      string `json:"service"`
	ProxyURL     string `json:"proxy_url"`
	Mode         string `json:"mode"`
	MaxRequests  int    `json:"max_requests"`
	RequestsUsed int    `json:"requests_used"`
	Remaining    int    `json:"remaining"`
	Revoked      bool   `json:"revoked"`
	ExpiresAt    string `json:"expires_at"`
}

type storedProxyGrant struct {
	id                  string
	service             string
	upstreamURL         *url.URL
	upstreamSecret      string
	headerName          string
	headerPrefix        string
	baseURLEnv          string
	tokenEnv            string
	mode                string
	maxRequests         int
	requestsUsed        int
	allowedMethods      map[string]bool
	allowedPathPrefixes []string
	tokenHash           [32]byte
	ownerTokenHash      [32]byte
	revoked             bool
	expiresAt           time.Time
	createdAt           time.Time
}

func sha256Bytes(s string) [32]byte {
	return sha256.Sum256([]byte(s))
}

func equalHash(a, b [32]byte) bool {
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func (h *Handler) handleCreateProxyGrant(w http.ResponseWriter, r *http.Request) {
	var req CreateProxyGrantRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	req.Service = strings.TrimSpace(req.Service)
	if req.Service == "" {
		req.Service = "custom"
	}
	req.UpstreamURL = strings.TrimRight(strings.TrimSpace(req.UpstreamURL), "/")
	if req.UpstreamURL == "" {
		writeJSONError(w, http.StatusBadRequest, "missing_upstream_url", "upstream_url is required")
		return
	}
	parsedUpstream, err := url.Parse(req.UpstreamURL)
	if err != nil || (parsedUpstream.Scheme != "http" && parsedUpstream.Scheme != "https") || parsedUpstream.Host == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_upstream_url", "upstream_url must be a valid http:// or https:// URL")
		return
	}
	req.UpstreamSecret = strings.TrimSpace(req.UpstreamSecret)
	if req.UpstreamSecret == "" {
		writeJSONError(w, http.StatusBadRequest, "missing_upstream_secret", "upstream_secret is required")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "test"
	}
	if mode != "test" && mode != "live" {
		writeJSONError(w, http.StatusBadRequest, "invalid_mode", "mode must be test or live")
		return
	}
	if mode == "test" && proxyLiveSecretRE.MatchString(req.UpstreamSecret) {
		writeJSONError(w, http.StatusUnprocessableEntity, "live_key_refused", "upstream_secret looks like a live production credential and is refused in --mode test")
		return
	}

	headerName := strings.TrimSpace(req.HeaderName)
	headerPrefix := req.HeaderPrefix
	if headerName == "" {
		headerName = "Authorization"
		if headerPrefix == "" {
			headerPrefix = "Bearer "
		}
	}

	maxReqs := req.MaxRequests
	if maxReqs <= 0 {
		maxReqs = DefaultProxyMaxRequests
	}
	ttl := req.TTLSeconds
	if ttl <= 0 {
		ttl = DefaultProxyTTLSeconds
	}
	if ttl > MaxProxyTTLSeconds {
		ttl = MaxProxyTTLSeconds
	}

	methods := map[string]bool{}
	for _, m := range req.AllowedMethods {
		m = strings.ToUpper(strings.TrimSpace(m))
		if m != "" {
			methods[m] = true
		}
	}
	var prefixes []string
	for _, p := range req.AllowedPathPrefixes {
		p = strings.TrimSpace(p)
		if p != "" {
			if !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			prefixes = append(prefixes, p)
		}
	}

	now := h.now().UTC()
	grantID := "pg_" + randomHex(8)
	proxyToken := "ch_proxy_" + randomHex(20)
	ownerToken := "pgo_" + randomHex(16)

	grant := &storedProxyGrant{
		id:                  grantID,
		service:             req.Service,
		upstreamURL:         parsedUpstream,
		upstreamSecret:      req.UpstreamSecret,
		headerName:          headerName,
		headerPrefix:        headerPrefix,
		baseURLEnv:          strings.TrimSpace(req.BaseURLEnv),
		tokenEnv:            strings.TrimSpace(req.TokenEnv),
		mode:                mode,
		maxRequests:         maxReqs,
		allowedMethods:      methods,
		allowedPathPrefixes: prefixes,
		tokenHash:           sha256Bytes(proxyToken),
		ownerTokenHash:      sha256Bytes(ownerToken),
		expiresAt:           now.Add(time.Duration(ttl) * time.Second),
		createdAt:           now,
	}

	h.mu.Lock()
	if h.proxyGrants == nil {
		h.proxyGrants = map[string]*storedProxyGrant{}
	}
	h.proxyGrants[grantID] = grant
	base := h.baseURL
	h.mu.Unlock()

	writeJSON(w, http.StatusCreated, CreateProxyGrantResponse{
		GrantID:     grantID,
		Service:     grant.service,
		ProxyToken:  proxyToken,
		OwnerToken:  ownerToken,
		ProxyURL:    base + "/v1/proxy/" + grantID,
		BaseURLEnv:  grant.baseURLEnv,
		TokenEnv:    grant.tokenEnv,
		Mode:        grant.mode,
		MaxRequests: grant.maxRequests,
		ExpiresAt:   grant.expiresAt.Format(time.RFC3339),
	})
}

func ownerTokenFromRequest(r *http.Request) string {
	if t := strings.TrimSpace(r.Header.Get("X-Owner-Token")); t != "" {
		return t
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	return ""
}

func (h *Handler) handleProxyGrantManage(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/proxy/grants/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	grantID := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	ownerTok := ownerTokenFromRequest(r)
	if ownerTok == "" {
		writeJSONError(w, http.StatusUnauthorized, "missing_owner_token", "owner token is required")
		return
	}

	h.mu.Lock()
	grant, ok := h.proxyGrants[grantID]
	base := h.baseURL
	if !ok {
		h.mu.Unlock()
		writeJSONError(w, http.StatusNotFound, "grant_not_found", "proxy grant not found")
		return
	}
	if !equalHash(sha256Bytes(ownerTok), grant.ownerTokenHash) {
		h.mu.Unlock()
		writeJSONError(w, http.StatusForbidden, "invalid_owner_token", "invalid owner token")
		return
	}

	switch {
	case r.Method == http.MethodGet && action == "":
		status := ProxyGrantStatus{
			GrantID:      grant.id,
			Service:      grant.service,
			ProxyURL:     base + "/v1/proxy/" + grant.id,
			Mode:         grant.mode,
			MaxRequests:  grant.maxRequests,
			RequestsUsed: grant.requestsUsed,
			Remaining:    max(0, grant.maxRequests-grant.requestsUsed),
			Revoked:      grant.revoked,
			ExpiresAt:    grant.expiresAt.Format(time.RFC3339),
		}
		h.mu.Unlock()
		writeJSON(w, http.StatusOK, status)
	case (r.Method == http.MethodDelete && action == "") || (r.Method == http.MethodPost && action == "revoke"):
		grant.revoked = true
		status := ProxyGrantStatus{
			GrantID:      grant.id,
			Service:      grant.service,
			ProxyURL:     base + "/v1/proxy/" + grant.id,
			Mode:         grant.mode,
			MaxRequests:  grant.maxRequests,
			RequestsUsed: grant.requestsUsed,
			Remaining:    max(0, grant.maxRequests-grant.requestsUsed),
			Revoked:      true,
			ExpiresAt:    grant.expiresAt.Format(time.RFC3339),
		}
		h.mu.Unlock()
		writeJSON(w, http.StatusOK, status)
	default:
		h.mu.Unlock()
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func extractProxyToken(r *http.Request, headerName string) string {
	candidates := []string{
		r.Header.Get(headerName),
		r.Header.Get("Authorization"),
		r.Header.Get("x-api-key"),
	}
	for _, raw := range candidates {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(raw), "bearer ") {
			raw = strings.TrimSpace(raw[7:])
		}
		if strings.HasPrefix(raw, "ch_proxy_") {
			return raw
		}
	}
	return ""
}

func (h *Handler) handleProxyForward(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/v1/proxy/")
	slash := strings.IndexByte(trimmed, '/')
	var grantID, forwardPath string
	if slash < 0 {
		grantID = trimmed
		forwardPath = "/"
	} else {
		grantID = trimmed[:slash]
		forwardPath = trimmed[slash:]
	}
	if grantID == "" {
		http.NotFound(w, r)
		return
	}

	h.mu.Lock()
	grant, ok := h.proxyGrants[grantID]
	if !ok {
		h.mu.Unlock()
		writeJSONError(w, http.StatusNotFound, "grant_not_found", "proxy grant not found")
		return
	}
	tok := extractProxyToken(r, grant.headerName)
	if tok == "" || !equalHash(sha256Bytes(tok), grant.tokenHash) {
		h.mu.Unlock()
		writeJSONError(w, http.StatusUnauthorized, "invalid_proxy_token", "missing or invalid ch_proxy_ token")
		return
	}
	if grant.revoked {
		h.mu.Unlock()
		writeJSONError(w, http.StatusForbidden, "grant_revoked", "proxy grant has been revoked (upstream key untouched)")
		return
	}
	if h.now().UTC().After(grant.expiresAt) {
		h.mu.Unlock()
		writeJSONError(w, http.StatusGone, "grant_expired", "proxy grant has expired")
		return
	}
	if len(grant.allowedMethods) > 0 && !grant.allowedMethods[strings.ToUpper(r.Method)] {
		h.mu.Unlock()
		writeJSONError(w, http.StatusForbidden, "method_not_allowed", "HTTP method not permitted by this proxy grant")
		return
	}
	if len(grant.allowedPathPrefixes) > 0 {
		allowed := false
		for _, pfx := range grant.allowedPathPrefixes {
			if strings.HasPrefix(forwardPath, pfx) {
				allowed = true
				break
			}
		}
		if !allowed {
			h.mu.Unlock()
			writeJSONError(w, http.StatusForbidden, "path_not_allowed", "request path not permitted by this proxy grant")
			return
		}
	}
	if grant.requestsUsed >= grant.maxRequests {
		h.mu.Unlock()
		writeJSONError(w, http.StatusTooManyRequests, "budget_exceeded", fmt.Sprintf("proxy grant request cap (%d) reached", grant.maxRequests))
		return
	}
	grant.requestsUsed++
	targetURL := *grant.upstreamURL
	upstreamSecret := grant.upstreamSecret
	headerName := grant.headerName
	headerPrefix := grant.headerPrefix
	used := grant.requestsUsed
	maxReqs := grant.maxRequests
	h.mu.Unlock()

	targetURL.Path = strings.TrimRight(targetURL.Path, "/") + forwardPath
	targetURL.RawQuery = r.URL.RawQuery

	var body io.Reader
	if r.Body != nil {
		body = io.LimitReader(r.Body, MaxProxyResponseBytes)
	}
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL.String(), body)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream_request_failed", err.Error())
		return
	}
	for k, vals := range r.Header {
		lk := strings.ToLower(k)
		if lk == "host" || lk == "authorization" || lk == "x-api-key" || lk == strings.ToLower(headerName) || lk == "connection" || lk == "keep-alive" || lk == "proxy-authenticate" || lk == "proxy-authorization" || lk == "te" || lk == "trailers" || lk == "transfer-encoding" || lk == "upgrade" {
			continue
		}
		for _, v := range vals {
			upReq.Header.Add(k, v)
		}
	}
	upReq.Header.Set(headerName, headerPrefix+upstreamSecret)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(upReq)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream_unreachable", err.Error())
		return
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxProxyResponseBytes))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream_read_failed", err.Error())
		return
	}
	// Defense-in-depth: never echo the owner's real upstream secret back to the proxy caller.
	if upstreamSecret != "" && bytes.Contains(respBody, []byte(upstreamSecret)) {
		respBody = bytes.ReplaceAll(respBody, []byte(upstreamSecret), []byte("[REDACTED]"))
	}

	for k, vals := range resp.Header {
		lk := strings.ToLower(k)
		if lk == "content-length" || lk == "transfer-encoding" || lk == "connection" {
			continue
		}
		for _, v := range vals {
			if upstreamSecret != "" {
				v = strings.ReplaceAll(v, upstreamSecret, "[REDACTED]")
			}
			w.Header().Add(k, v)
		}
	}
	w.Header().Set("X-ConfigHub-Proxy-Requests-Used", fmt.Sprintf("%d", used))
	w.Header().Set("X-ConfigHub-Proxy-Requests-Remaining", fmt.Sprintf("%d", max(0, maxReqs-used)))
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(respBody)
}

func (c *Client) proxyDoJSON(ctx context.Context, method, path string, in any, ownerToken string, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ownerToken != "" {
		req.Header.Set("X-Owner-Token", ownerToken)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s %s returned %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// CreateProxyGrant mints a Tier 3 brokered capability token on the relay server.
func (c *Client) CreateProxyGrant(ctx context.Context, req CreateProxyGrantRequest) (*CreateProxyGrantResponse, error) {
	var out CreateProxyGrantResponse
	if err := c.proxyDoJSON(ctx, http.MethodPost, "/v1/proxy/grants", req, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetProxyGrant fetches status and remaining request budget for a proxy grant.
func (c *Client) GetProxyGrant(ctx context.Context, grantID, ownerToken string) (*ProxyGrantStatus, error) {
	var out ProxyGrantStatus
	if err := c.proxyDoJSON(ctx, http.MethodGet, "/v1/proxy/grants/"+url.PathEscape(grantID), nil, ownerToken, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RevokeProxyGrant immediately invalidates a Tier 3 proxy grant without rotating the upstream key.
func (c *Client) RevokeProxyGrant(ctx context.Context, grantID, ownerToken string) (*ProxyGrantStatus, error) {
	var out ProxyGrantStatus
	if err := c.proxyDoJSON(ctx, http.MethodPost, "/v1/proxy/grants/"+url.PathEscape(grantID)+"/revoke", nil, ownerToken, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
