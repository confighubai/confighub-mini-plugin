package agentauth

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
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
	"sort"
	"strings"
	"time"
)

const (
	DefaultEnvInviteTTLSeconds = 86400 // 24 hours
	MaxEnvInviteTTLSeconds     = 86400
	MaxSealedCiphertextBytes   = 128 * 1024
)

// CreateEnvInviteRequest registers a shareable staging/test environment invite.
// NonSecretEnv is scanned server-side and rejected (422) if any unredacted
// secret pattern appears; test keys are never uploaded in plaintext and are
// instead E2E-sealed to each approved requester's X25519 public key.
type CreateEnvInviteRequest struct {
	AppName        string            `json:"app_name"`
	Variant        string            `json:"variant,omitempty"`
	Mode           string            `json:"mode,omitempty"` // "test" (default; blocks live keys)
	NonSecretEnv   map[string]string `json:"non_secret_env,omitempty"`
	SecretKeyNames []string          `json:"secret_key_names,omitempty"`
	TTLSeconds     int               `json:"ttl_seconds,omitempty"`
}

type EnvInviteResponse struct {
	InviteCode     string   `json:"invite_code"`
	InviteURL      string   `json:"invite_url"`
	OwnerToken     string   `json:"owner_token,omitempty"`
	AppName        string   `json:"app_name"`
	Variant        string   `json:"variant"`
	Mode           string   `json:"mode"`
	SettingCount   int      `json:"setting_count"`
	SecretKeyNames []string `json:"secret_key_names,omitempty"`
	Status         string   `json:"status"`
	ExpiresAt      string   `json:"expires_at"`
}

type EnvInviteJoinRequest struct {
	PublicKey      string `json:"public_key"` // Base64 32-byte X25519 public key
	RequesterLabel string `json:"requester_label,omitempty"`
}

type EnvInviteRequestRecord struct {
	RequestID      string `json:"request_id"`
	InviteCode     string `json:"invite_code"`
	RequesterLabel string `json:"requester_label"`
	PublicKey      string `json:"public_key"`
	KeyFingerprint string `json:"key_fingerprint"`
	Status         string `json:"status"` // pending | approved | consumed | declined | expired
	CreatedAt      string `json:"created_at"`
}

type ApproveEnvInviteRequest struct {
	RequestID          string `json:"request_id"`
	Action             string `json:"action"` // approve | decline
	EphemeralPublicKey string `json:"ephemeral_public_key,omitempty"`
	SealedCiphertext   string `json:"sealed_ciphertext,omitempty"`
}

type EnvGrantResponse struct {
	InviteCode         string            `json:"invite_code"`
	RequestID          string            `json:"request_id"`
	AppName            string            `json:"app_name"`
	Variant            string            `json:"variant"`
	Mode               string            `json:"mode"`
	Status             string            `json:"status"`
	NonSecretEnv       map[string]string `json:"non_secret_env,omitempty"`
	EphemeralPublicKey string            `json:"ephemeral_public_key,omitempty"`
	SealedCiphertext   string            `json:"sealed_ciphertext,omitempty"`
	ExpiresAt          string            `json:"expires_at"`
}

// GenerateX25519Keypair creates a fresh ephemeral X25519 keypair for E2E
// key-to-key sealed-box handoffs. The private key stays strictly on the client.
func GenerateX25519Keypair() (pubB64 string, priv *ecdh.PrivateKey, err error) {
	priv, err = ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	return base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()), priv, nil
}

// SealToPublicKey encrypts plaintext to a Base64-encoded 32-byte X25519 public
// key using ephemeral X25519 ECDH + SHA-256 key derivation + AES-256-GCM.
func SealToPublicKey(recipientPubB64 string, plaintext []byte) (ephemeralPubB64 string, ciphertextB64 string, err error) {
	recipRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(recipientPubB64))
	if err != nil {
		return "", "", fmt.Errorf("decode recipient public key: %w", err)
	}
	recipPub, err := ecdh.X25519().NewPublicKey(recipRaw)
	if err != nil {
		return "", "", fmt.Errorf("invalid X25519 recipient public key: %w", err)
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	shared, err := ephPriv.ECDH(recipPub)
	if err != nil {
		return "", "", err
	}
	key := deriveSealedBoxKey(shared, ephPriv.PublicKey().Bytes(), recipPub.Bytes())
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", "", err
	}
	sealed := aead.Seal(nonce, nonce, plaintext, append(append([]byte(nil), ephPriv.PublicKey().Bytes()...), recipPub.Bytes()...))
	return base64.StdEncoding.EncodeToString(ephPriv.PublicKey().Bytes()), base64.StdEncoding.EncodeToString(sealed), nil
}

// OpenSealed decrypts an AES-256-GCM sealed box addressed to recipientPriv.
func OpenSealed(recipientPriv *ecdh.PrivateKey, ephemeralPubB64, ciphertextB64 string) ([]byte, error) {
	if recipientPriv == nil {
		return nil, errors.New("recipient private key is required")
	}
	ephRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ephemeralPubB64))
	if err != nil {
		return nil, fmt.Errorf("decode ephemeral public key: %w", err)
	}
	ephPub, err := ecdh.X25519().NewPublicKey(ephRaw)
	if err != nil {
		return nil, fmt.Errorf("invalid X25519 ephemeral public key: %w", err)
	}
	sealed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ciphertextB64))
	if err != nil {
		return nil, fmt.Errorf("decode sealed ciphertext: %w", err)
	}
	shared, err := recipientPriv.ECDH(ephPub)
	if err != nil {
		return nil, err
	}
	recipBytes := recipientPriv.PublicKey().Bytes()
	key := deriveSealedBoxKey(shared, ephPub.Bytes(), recipBytes)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed) < aead.NonceSize() {
		return nil, errors.New("sealed ciphertext is truncated")
	}
	nonce, body := sealed[:aead.NonceSize()], sealed[aead.NonceSize():]
	return aead.Open(nil, nonce, body, append(append([]byte(nil), ephPub.Bytes()...), recipBytes...))
}

func deriveSealedBoxKey(shared, ephPub, recipPub []byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("confighub-env-invite-v1:"))
	h.Write(shared)
	h.Write(ephPub)
	h.Write(recipPub)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func (h *Handler) refreshInviteExpiry(inv *StoredEnvInviteRecord) {
	if inv.Status == "active" && !h.now().Before(inv.ExpiresAt) {
		inv.Status = "expired"
	}
}

func (h *Handler) loadEnvInvite(ctx context.Context, code string) (*StoredEnvInviteRecord, int, string, string) {
	inv, err := h.inviteStore.GetEnvInvite(ctx, strings.TrimSpace(code))
	if err != nil {
		switch {
		case errors.Is(err, ErrEnvInviteNotFound):
			return nil, http.StatusNotFound, "invite_not_found", "unknown env invite"
		case errors.Is(err, ErrEnvInviteExpired):
			return nil, http.StatusGone, "invite_expired", "env invite has expired"
		default:
			return nil, http.StatusBadGateway, "invite_store_error", err.Error()
		}
	}
	if inv.Requests == nil {
		inv.Requests = map[string]*StoredEnvRequest{}
	}
	return inv, 0, "", ""
}

func (h *Handler) handleCreateEnvInvite(w http.ResponseWriter, r *http.Request) {
	var req CreateEnvInviteRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	appName := strings.TrimSpace(req.AppName)
	if appName == "" || len(appName) > 80 {
		writeJSONError(w, http.StatusBadRequest, "invalid_app_name", "app_name must be 1..80 characters")
		return
	}
	variant := strings.TrimSpace(req.Variant)
	if variant == "" {
		variant = "staging"
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "test"
	}
	if mode != "test" {
		writeJSONError(w, http.StatusBadRequest, "invalid_mode", "env invites only allow mode=test (live keys are structurally blocked)")
		return
	}
	ttl := req.TTLSeconds
	if ttl == 0 {
		ttl = DefaultEnvInviteTTLSeconds
	}
	if ttl < MinTTLSeconds || ttl > MaxEnvInviteTTLSeconds {
		writeJSONError(w, http.StatusBadRequest, "invalid_ttl", "ttl_seconds must be between 300 and 86400")
		return
	}
	// Defense-in-depth: non_secret_env must never carry unredacted credentials.
	cleanEnv := map[string]string{}
	for k, v := range req.NonSecretEnv {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if finding := scanUnredactedSecrets(k + "=" + v); finding != "" {
			writeJSONError(w, http.StatusUnprocessableEntity, "unredacted_credential_detected", "rejected unredacted secret in non_secret_env ("+finding+"); seal test keys client-side on approval")
			return
		}
		cleanEnv[k] = v
	}
	var secretKeys []string
	for _, k := range req.SecretKeyNames {
		if k = strings.TrimSpace(k); k != "" {
			secretKeys = append(secretKeys, k)
		}
	}
	sort.Strings(secretKeys)

	now := h.now().UTC()
	code := fmt.Sprintf("CH-%s-%s", strings.ToUpper(randomHex(2)), strings.ToUpper(randomHex(2)))
	ownerToken := "chenv_" + randomHex(20)
	inv := &StoredEnvInviteRecord{
		Code:           code,
		OwnerTokenHash: hashInviteOwnerToken(ownerToken),
		AppName:        appName,
		Variant:        variant,
		Mode:           mode,
		NonSecretEnv:   cleanEnv,
		SecretKeyNames: secretKeys,
		Status:         "active",
		ExpiresAt:      now.Add(time.Duration(ttl) * time.Second),
		Requests:       map[string]*StoredEnvRequest{},
	}

	if err := h.inviteStore.CreateEnvInvite(r.Context(), inv); err != nil {
		writeJSONError(w, http.StatusBadGateway, "invite_store_error", err.Error())
		return
	}

	h.mu.RLock()
	base := h.baseURL
	h.mu.RUnlock()

	writeJSON(w, http.StatusCreated, EnvInviteResponse{
		InviteCode:     code,
		InviteURL:      base + "/env/" + code,
		OwnerToken:     ownerToken,
		AppName:        appName,
		Variant:        variant,
		Mode:           mode,
		SettingCount:   len(cleanEnv),
		SecretKeyNames: secretKeys,
		Status:         inv.Status,
		ExpiresAt:      inv.ExpiresAt.Format(time.RFC3339),
	})
}

func (h *Handler) handleGetEnvInvitePage(w http.ResponseWriter, r *http.Request, code string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	inv, statusCode, _, _ := h.loadEnvInvite(r.Context(), code)
	if inv == nil {
		if statusCode == http.StatusBadGateway {
			http.Error(w, "invite store unavailable", http.StatusBadGateway)
			return
		}
		codeStatus := http.StatusNotFound
		title := "Invite not found or expired"
		detail := "This one-time invite is no longer active (invites live strictly in RAM and expire after their TTL). Ask your teammate to run <code>cub agent share</code> for a fresh link."
		if statusCode == http.StatusGone {
			codeStatus = http.StatusGone
			title = "Invite expired"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(codeStatus)
		fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>ConfigHub · %s</title><style>body{font:15px/1.55 -apple-system,BlinkMacSystemFont,"DM Sans",sans-serif;background:#fff;color:#171614;margin:0;padding:48px 20px}main{max-width:600px;margin:0 auto}h1{font:600 28px/1.15 -apple-system,sans-serif;margin:0 0 12px}p{color:#44403c}code{font-family:ui-monospace,Menlo,monospace;background:#f5f4ef;padding:2px 6px;border-radius:3px}a{color:#b83b04}</style></head><body><main><h1>%s</h1><p>%s</p><p><a href="https://confighub.github.io/helm-expt/ai-agents/brief/intro.html">Learn about ConfigHub (MIT · offline)</a></p></main></body></html>`, title, title, detail)
		return
	}
	h.refreshInviteExpiry(inv)
	status, appName, variant, mode := inv.Status, inv.AppName, inv.Variant, inv.Mode
	nSettings, nSecrets := len(inv.NonSecretEnv), len(inv.SecretKeyNames)
	expires := inv.ExpiresAt.Format(time.RFC3339)
	expiresHuman := "expired"
	if rem := time.Until(inv.ExpiresAt); rem > 0 {
		if rem >= time.Hour {
			expiresHuman = fmt.Sprintf("in %dh %dm", int(rem.Hours()), int(rem.Minutes())%60)
		} else {
			mins := int(rem.Minutes())
			if mins < 1 {
				mins = 1
			}
			expiresHuman = fmt.Sprintf("in %dm", mins)
		}
	}

	h.mu.RLock()
	base := h.baseURL
	h.mu.RUnlock()

	esc := html.EscapeString
	var keyBadges []string
	var nonSecretNames []string
	for k := range inv.NonSecretEnv {
		nonSecretNames = append(nonSecretNames, k)
	}
	sort.Strings(nonSecretNames)
	for _, k := range nonSecretNames {
		keyBadges = append(keyBadges, "<code>"+esc(k)+"</code>")
	}
	for _, k := range inv.SecretKeyNames {
		keyBadges = append(keyBadges, "<code>"+esc(k)+"</code> <span class=\"tag\">memory-only</span>")
	}
	keysLine := ""
	if len(keyBadges) > 0 {
		keysLine = `<div class="keys"><strong>Variables injected into memory (never written to disk):</strong> ` + strings.Join(keyBadges, " · ") + `</div>`
	}

	ogTitle := fmt.Sprintf("Run %s (%s) without pasting .env — ConfigHub", appName, variant)
	ogDesc := fmt.Sprintf("%d non-secret staging setting(s) + %d sealed/brokered test key(s) in memory · live prod keys blocked · expires %s", nSettings, nSecrets, expiresHuman)
	inviteURL := fmt.Sprintf("%s/env/%s", base, code)
	asFlag := ""
	if forName := sanitizeInviteLabel(r.URL.Query().Get("for")); forName != "" {
		if strings.ContainsRune(forName, ' ') {
			asFlag = " --as '" + forName + "'"
		} else {
			asFlag = " --as " + forName
		}
	}
	joinCmd := fmt.Sprintf("cub agent join %s%s -- npm run dev", inviteURL, asFlag)
	bootstrapCmd := fmt.Sprintf("curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh -s -- --no-setup && export PATH=\"$HOME/.local/bin:$PATH\" && %s", joinCmd)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("X-Frame-Options", "DENY")
	isActive := status == "active"
	if !isActive {
		w.WriteHeader(http.StatusGone)
	}
	cmdSection := `<div class="band">This invite is <strong>` + esc(status) + `</strong>. Ask your teammate to run <code>cub agent share</code> for a fresh link.</div>`
	if isActive {
		cmdSection = fmt.Sprintf(`<h2>1. First time? Install &lt;7 MB MIT cub + join (zero IDE/editor edits)</h2>
<div class="box"><button class="copy" onclick="cp(this)">Copy</button><pre><code>%s</code></pre></div>
<h2>2. Already have cub installed?</h2>
<div class="box"><button class="copy" onclick="cp(this)">Copy</button><pre><code>%s</code></pre></div>
<p class="hint">Replace <code>npm run dev</code> with your project's start command (e.g. <code>pnpm dev</code>, <code>go run .</code>, <code>pytest</code>). Windows? Run inside WSL2.</p>`, esc(bootstrapCmd), esc(joinCmd))
	}
	fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>ConfigHub Env Invite · %s</title>
<meta property="og:type" content="website"><meta property="og:title" content="%s"><meta property="og:description" content="%s"><meta name="twitter:card" content="summary"><meta name="twitter:title" content="%s"><meta name="twitter:description" content="%s">
<style>body{font:15px/1.55 -apple-system,BlinkMacSystemFont,"DM Sans",sans-serif;background:#ffffff;color:#171614;margin:0;padding:36px 20px}main{max-width:700px;margin:0 auto}.kicker{display:inline-flex;align-items:center;gap:8px;font:600 11px/1 ui-monospace,Menlo,monospace;letter-spacing:.1em;text-transform:uppercase;color:#171614;margin:0 0 14px}.kicker:before{content:"";width:9px;height:9px;background:#b83b04;display:inline-block}h1{font:600 32px/1.12 -apple-system,BlinkMacSystemFont,sans-serif;letter-spacing:-.03em;margin:0 0 12px}.lead{font-size:16px;color:#44403c;margin:0 0 18px}.band{background:#f5f4ef;border:1px solid #e4e1d8;border-left:3px solid #b83b04;padding:12px 16px;font:12px/1.6 ui-monospace,Menlo,monospace;color:#292524;margin:0 0 18px}.keys{background:#faf9f6;border:1px solid #e7e5e4;border-radius:4px;padding:12px 14px;font-size:13px;color:#44403c;margin:0 0 20px;line-height:1.8}.tag{font:600 10px/1 ui-monospace,Menlo,monospace;text-transform:uppercase;background:#fef3c7;color:#92400e;padding:2px 5px;border-radius:3px}h2{font:600 12px/1 ui-monospace,Menlo,monospace;letter-spacing:.08em;text-transform:uppercase;color:#57534e;margin:20px 0 8px}.box{position:relative}code,pre{font-family:ui-monospace,Menlo,monospace}pre{background:#171614;color:#faf8f5;padding:14px 72px 14px 16px;font-size:13px;line-height:1.55;overflow-x:auto;margin:0;border-radius:4px}.copy{position:absolute;top:10px;right:10px;background:#292524;color:#faf8f5;border:1px solid #44403c;border-radius:3px;padding:4px 10px;font:11px/1.2 ui-monospace,Menlo,monospace;cursor:pointer}.copy:hover{background:#44403c}.hint{font-size:13px;color:#57534e;margin:10px 0 0}.trust{background:#faf9f6;border:1px solid #e7e5e4;border-radius:4px;padding:14px 16px;margin:22px 0;font-size:13px;color:#44403c}.trust strong{color:#171614}p.foot{margin-top:26px;padding-top:14px;border-top:1px solid #e5e2dc;font:12px/1.5 ui-monospace,Menlo,monospace;color:#57534e}a{color:#b83b04}</style></head>
<body><main><p class="kicker">ConfigHub · %s · mode=%s · %s</p><h1>Run %s (%s) without copying .env</h1>
<p class="lead">This invite shares <strong>%d staging setting(s)</strong> and <strong>%d sealed/brokered test key(s)</strong> directly into process memory — zero secrets written to disk, live keys structurally refused.</p>
<div class="band">status: %s · expires %s (%s) · revocable anytime by owner</div>
%s
%s
<div class="trust"><strong>What this stateless relay sees / cannot see:</strong> The relay sees non-secret staging keys (in RAM for the TTL) and, when <code>--proxy</code> is used, forwards capped test API requests in RAM without sending your upstream key to the recipient. Sealed test keys are end-to-end encrypted (X25519 + AES-256-GCM) so the relay never sees plaintext after both sides verify the 16-char key fingerprint. Zero disk persistence — self-hostable MIT relay (<a href="https://github.com/confighubai/confighub-mini-plugin/tree/main/internal/agentauth">source</a> · <a href="https://confighub.github.io/helm-expt/ai-agents/brief/trust.html">security model</a>).</div>
<p class="foot">Share your own branch without pasting <code>.env</code> in Slack: <code>cub agent share</code> · <a href="https://confighub.github.io/helm-expt/ai-agents/brief/intro.html">Developer intro</a></p>
<script>function cp(b){var t=b.nextElementSibling.innerText;function ok(){b.textContent='Copied';setTimeout(function(){b.textContent='Copy'},1400)}if(navigator.clipboard&&navigator.clipboard.writeText){navigator.clipboard.writeText(t).then(ok).catch(fb)}else{fb()}function fb(){var a=document.createElement('textarea');a.value=t;a.style.position='fixed';a.style.opacity='0';document.body.appendChild(a);a.select();try{document.execCommand('copy');ok()}catch(e){}document.body.removeChild(a)}}</script>
</main></body></html>`,
		esc(appName), esc(ogTitle), esc(ogDesc), esc(ogTitle), esc(ogDesc),
		esc(status), esc(mode), esc(code), esc(appName), esc(variant),
		nSettings, nSecrets, esc(status), esc(expiresHuman), esc(expires), keysLine, cmdSection)
}

func sanitizeInviteLabel(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 64 {
		return ""
	}
	for _, r := range raw {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == ' ' || r == '-' || r == '_' || r == '.' || r == '@' || r == '+'
		if !ok {
			return ""
		}
	}
	return raw
}

func (h *Handler) handleEnvInviteSubroute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/env-invites/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	code := parts[0]
	switch {
	case len(parts) == 1 && r.Method == http.MethodDelete:
		h.handleRevokeEnvInvite(w, r, code)
	case len(parts) == 2 && parts[1] == "request" && r.Method == http.MethodPost:
		h.handleRequestEnvInvite(w, r, code)
	case len(parts) == 2 && parts[1] == "requests" && r.Method == http.MethodGet:
		h.handleListEnvInviteRequests(w, r, code)
	case len(parts) == 2 && parts[1] == "approve" && r.Method == http.MethodPost:
		h.handleApproveEnvInvite(w, r, code)
	case len(parts) == 3 && parts[1] == "grant" && r.Method == http.MethodGet:
		h.handleFetchEnvGrant(w, r, code, parts[2])
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) checkInviteOwner(r *http.Request, inv *StoredEnvInviteRecord) bool {
	got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	return verifyInviteOwnerToken(got, inv.OwnerTokenHash)
}

func (h *Handler) handleRequestEnvInvite(w http.ResponseWriter, r *http.Request, code string) {
	var req EnvInviteJoinRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	pubRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PublicKey))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_public_key", "public_key must be Base64-encoded 32-byte X25519 key")
		return
	}
	if _, err := ecdh.X25519().NewPublicKey(pubRaw); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_public_key", "invalid X25519 public key")
		return
	}
	label := strings.TrimSpace(req.RequesterLabel)
	if label == "" {
		label = "friend"
	}
	if len(label) > 80 {
		label = label[:80]
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	inv, statusCode, errCode, errMsg := h.loadEnvInvite(r.Context(), code)
	if inv == nil {
		writeJSONError(w, statusCode, errCode, errMsg)
		return
	}
	h.refreshInviteExpiry(inv)
	if inv.Status != "active" {
		writeJSONError(w, http.StatusGone, "invite_"+inv.Status, "env invite is no longer active")
		return
	}
	sum := sha256.Sum256(pubRaw)
	reqID := "req_" + randomHex(8)
	rec := &StoredEnvRequest{
		ID:             reqID,
		RequesterLabel: label,
		PublicKey:      strings.TrimSpace(req.PublicKey),
		KeyFingerprint: hex.EncodeToString(sum[:])[:16],
		Status:         "pending",
		CreatedAt:      h.now().UTC(),
	}
	inv.Requests[reqID] = rec
	inv.RequestOrder = append(inv.RequestOrder, reqID)

	if err := h.inviteStore.UpdateEnvInvite(r.Context(), inv); err != nil {
		writeJSONError(w, http.StatusBadGateway, "invite_store_error", err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, EnvInviteRequestRecord{
		RequestID:      rec.ID,
		InviteCode:     code,
		RequesterLabel: rec.RequesterLabel,
		PublicKey:      rec.PublicKey,
		KeyFingerprint: rec.KeyFingerprint,
		Status:         rec.Status,
		CreatedAt:      rec.CreatedAt.Format(time.RFC3339),
	})
}

func (h *Handler) handleListEnvInviteRequests(w http.ResponseWriter, r *http.Request, code string) {
	inv, statusCode, errCode, errMsg := h.loadEnvInvite(r.Context(), code)
	if inv == nil {
		writeJSONError(w, statusCode, errCode, errMsg)
		return
	}
	if !h.checkInviteOwner(r, inv) {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "valid owner bearer token required")
		return
	}
	h.refreshInviteExpiry(inv)
	out := make([]EnvInviteRequestRecord, 0, len(inv.RequestOrder))
	for _, id := range inv.RequestOrder {
		rec := inv.Requests[id]
		if rec == nil {
			continue
		}
		out = append(out, EnvInviteRequestRecord{
			RequestID:      rec.ID,
			InviteCode:     code,
			RequesterLabel: rec.RequesterLabel,
			PublicKey:      rec.PublicKey,
			KeyFingerprint: rec.KeyFingerprint,
			Status:         rec.Status,
			CreatedAt:      rec.CreatedAt.Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"invite_code": code, "status": inv.Status, "requests": out})
}

func (h *Handler) handleApproveEnvInvite(w http.ResponseWriter, r *http.Request, code string) {
	var req ApproveEnvInviteRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxSealedCiphertextBytes+8192)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	inv, statusCode, errCode, errMsg := h.loadEnvInvite(r.Context(), code)
	if inv == nil {
		writeJSONError(w, statusCode, errCode, errMsg)
		return
	}
	if !h.checkInviteOwner(r, inv) {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "valid owner bearer token required")
		return
	}
	h.refreshInviteExpiry(inv)
	if inv.Status != "active" {
		writeJSONError(w, http.StatusGone, "invite_"+inv.Status, "env invite is no longer active")
		return
	}
	rec := inv.Requests[strings.TrimSpace(req.RequestID)]
	if rec == nil {
		writeJSONError(w, http.StatusNotFound, "request_not_found", "unknown join request")
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "approve":
		if len(inv.SecretKeyNames) > 0 && (strings.TrimSpace(req.EphemeralPublicKey) == "" || strings.TrimSpace(req.SealedCiphertext) == "") {
			writeJSONError(w, http.StatusBadRequest, "missing_sealed_box", "sealed_ciphertext and ephemeral_public_key required for sealed test keys")
			return
		}
		if len(req.SealedCiphertext) > MaxSealedCiphertextBytes {
			writeJSONError(w, http.StatusBadRequest, "ciphertext_too_large", "sealed_ciphertext exceeds limit")
			return
		}
		rec.Status = "approved"
		rec.EphemeralPublicKey = strings.TrimSpace(req.EphemeralPublicKey)
		rec.SealedCiphertext = strings.TrimSpace(req.SealedCiphertext)
	case "decline":
		rec.Status = "declined"
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_action", "action must be approve or decline")
		return
	}
	if err := h.inviteStore.UpdateEnvInvite(r.Context(), inv); err != nil {
		writeJSONError(w, http.StatusBadGateway, "invite_store_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, EnvInviteRequestRecord{
		RequestID:      rec.ID,
		InviteCode:     code,
		RequesterLabel: rec.RequesterLabel,
		PublicKey:      rec.PublicKey,
		KeyFingerprint: rec.KeyFingerprint,
		Status:         rec.Status,
		CreatedAt:      rec.CreatedAt.Format(time.RFC3339),
	})
}

func (h *Handler) handleFetchEnvGrant(w http.ResponseWriter, r *http.Request, code, reqID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	inv, statusCode, errCode, errMsg := h.loadEnvInvite(r.Context(), code)
	if inv == nil {
		writeJSONError(w, statusCode, errCode, errMsg)
		return
	}
	h.refreshInviteExpiry(inv)
	if inv.Status != "active" {
		writeJSONError(w, http.StatusGone, "invite_"+inv.Status, "env invite is no longer active")
		return
	}
	rec := inv.Requests[reqID]
	if rec == nil {
		writeJSONError(w, http.StatusNotFound, "request_not_found", "unknown join request")
		return
	}
	resp := EnvGrantResponse{
		InviteCode: code,
		RequestID:  rec.ID,
		AppName:    inv.AppName,
		Variant:    inv.Variant,
		Mode:       inv.Mode,
		Status:     rec.Status,
		ExpiresAt:  inv.ExpiresAt.Format(time.RFC3339),
	}
	if rec.Status == "approved" {
		envCopy := make(map[string]string, len(inv.NonSecretEnv))
		for k, v := range inv.NonSecretEnv {
			envCopy[k] = v
		}
		resp.NonSecretEnv = envCopy
		resp.EphemeralPublicKey = rec.EphemeralPublicKey
		resp.SealedCiphertext = rec.SealedCiphertext
		// Wipe sealed ciphertext after one-time retrieval and persist before returning.
		rec.SealedCiphertext = ""
		rec.EphemeralPublicKey = ""
		rec.Status = "consumed"
		if err := h.inviteStore.UpdateEnvInvite(r.Context(), inv); err != nil {
			writeJSONError(w, http.StatusBadGateway, "invite_store_error", err.Error())
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleRevokeEnvInvite(w http.ResponseWriter, r *http.Request, code string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	inv, statusCode, errCode, errMsg := h.loadEnvInvite(r.Context(), code)
	if inv == nil {
		writeJSONError(w, statusCode, errCode, errMsg)
		return
	}
	if !h.checkInviteOwner(r, inv) {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "valid owner bearer token required")
		return
	}
	inv.Status = "revoked"
	for _, rec := range inv.Requests {
		if rec == nil {
			continue
		}
		rec.SealedCiphertext = ""
		rec.EphemeralPublicKey = ""
	}
	if err := h.inviteStore.UpdateEnvInvite(r.Context(), inv); err != nil {
		writeJSONError(w, http.StatusBadGateway, "invite_store_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Client methods for Env Invites ---

func (c *Client) CreateEnvInvite(ctx context.Context, req CreateEnvInviteRequest) (*EnvInviteResponse, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/env-invites", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("POST /v1/env-invites returned %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out EnvInviteResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) RequestEnvInvite(ctx context.Context, code, pubKeyB64, label string) (*EnvInviteRequestRecord, error) {
	raw, err := json.Marshal(EnvInviteJoinRequest{PublicKey: pubKeyB64, RequesterLabel: label})
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/env-invites/"+code+"/request", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("POST /v1/env-invites/%s/request returned %d: %s", code, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out EnvInviteRequestRecord
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListEnvInviteRequests(ctx context.Context, code, ownerToken string) ([]EnvInviteRequestRecord, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/v1/env-invites/"+code+"/requests", nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+ownerToken)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("GET /v1/env-invites/%s/requests returned %d: %s", code, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out struct {
		Requests []EnvInviteRequestRecord `json:"requests"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Requests, nil
}

func (c *Client) ApproveEnvInvite(ctx context.Context, code, ownerToken string, req ApproveEnvInviteRequest) (*EnvInviteRequestRecord, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/env-invites/"+code+"/approve", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+ownerToken)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("POST /v1/env-invites/%s/approve returned %d: %s", code, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out EnvInviteRequestRecord
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) FetchEnvGrant(ctx context.Context, code, requestID string) (*EnvGrantResponse, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/v1/env-invites/"+code+"/grant/"+requestID, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("GET /v1/env-invites/%s/grant/%s returned %d: %s", code, requestID, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out EnvGrantResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) RevokeEnvInvite(ctx context.Context, code, ownerToken string) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.BaseURL+"/v1/env-invites/"+code, nil)
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+ownerToken)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("DELETE /v1/env-invites/%s returned %d: %s", code, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}
