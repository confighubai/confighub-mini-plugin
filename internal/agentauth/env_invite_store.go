package agentauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultEnvInviteSpace is the default ConfigHub Space used by UnitEnvInviteStore
	// when no explicit Space is configured.
	DefaultEnvInviteSpace = "ephemeral-env-invites"
)

var (
	// ErrEnvInviteNotFound indicates the requested env invite does not exist.
	ErrEnvInviteNotFound = errors.New("env invite not found")
	// ErrEnvInviteExpired indicates the requested env invite has passed its TTL.
	ErrEnvInviteExpired = errors.New("env invite expired")
)

// StoredEnvInviteRecord is the exported persistence DTO for Tier 1 + Tier 2
// zero-knowledge environment invites.
//
// Security invariants:
//   - NonSecretEnv has already passed server-side secret scanning (422) before persistence.
//   - OwnerTokenHash stores only SHA-256(owner_token); raw owner bearer tokens are never persisted.
//   - Any test keys inside Requests[].SealedCiphertext are X25519+AES-256-GCM ciphertext
//     addressed to the requester's ephemeral key and wiped on first retrieval or revocation.
type StoredEnvInviteRecord struct {
	Code           string                       `json:"invite_code"`
	OwnerTokenHash string                       `json:"owner_token_hash"`
	AppName        string                       `json:"app_name"`
	Variant        string                       `json:"variant"`
	Mode           string                       `json:"mode"`
	NonSecretEnv   map[string]string            `json:"non_secret_env,omitempty"`
	SecretKeyNames []string                     `json:"secret_key_names,omitempty"`
	Status         string                       `json:"status"` // active | revoked | expired
	ExpiresAt      time.Time                    `json:"expires_at"`
	Requests       map[string]*StoredEnvRequest `json:"requests,omitempty"`
	RequestOrder   []string                     `json:"request_order,omitempty"`
}

// StoredEnvRequest is the persisted join-request sub-record for an env invite.
type StoredEnvRequest struct {
	ID                 string    `json:"request_id"`
	RequesterLabel     string    `json:"requester_label"`
	PublicKey          string    `json:"public_key"`
	KeyFingerprint     string    `json:"key_fingerprint"`
	Status             string    `json:"status"` // pending | approved | consumed | declined
	CreatedAt          time.Time `json:"created_at"`
	EphemeralPublicKey string    `json:"ephemeral_public_key,omitempty"`
	SealedCiphertext   string    `json:"sealed_ciphertext,omitempty"`
}

// EnvInviteStore abstracts persistence of Tier 1 + Tier 2 env invite records.
type EnvInviteStore interface {
	CreateEnvInvite(ctx context.Context, rec *StoredEnvInviteRecord) error
	GetEnvInvite(ctx context.Context, code string) (*StoredEnvInviteRecord, error)
	UpdateEnvInvite(ctx context.Context, rec *StoredEnvInviteRecord) error
}

func hashInviteOwnerToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func verifyInviteOwnerToken(token, wantHash string) bool {
	tok := strings.TrimSpace(token)
	if tok == "" || wantHash == "" {
		return false
	}
	gotHash := hashInviteOwnerToken(tok)
	return subtle.ConstantTimeCompare([]byte(gotHash), []byte(wantHash)) == 1
}

func cloneStoredEnvInviteRecord(rec *StoredEnvInviteRecord) *StoredEnvInviteRecord {
	if rec == nil {
		return nil
	}
	cp := *rec
	if rec.NonSecretEnv != nil {
		cp.NonSecretEnv = make(map[string]string, len(rec.NonSecretEnv))
		for k, v := range rec.NonSecretEnv {
			cp.NonSecretEnv[k] = v
		}
	}
	if rec.SecretKeyNames != nil {
		cp.SecretKeyNames = append([]string(nil), rec.SecretKeyNames...)
	}
	if rec.RequestOrder != nil {
		cp.RequestOrder = append([]string(nil), rec.RequestOrder...)
	}
	cp.Requests = make(map[string]*StoredEnvRequest, len(rec.Requests))
	for k, req := range rec.Requests {
		if req != nil {
			reqCopy := *req
			cp.Requests[k] = &reqCopy
		}
	}
	return &cp
}

// MemoryEnvInviteStore is the default thread-safe in-memory EnvInviteStore.
type MemoryEnvInviteStore struct {
	mu      sync.RWMutex
	invites map[string]*StoredEnvInviteRecord
}

// NewMemoryEnvInviteStore creates a thread-safe in-memory EnvInviteStore.
func NewMemoryEnvInviteStore() *MemoryEnvInviteStore {
	return &MemoryEnvInviteStore{
		invites: map[string]*StoredEnvInviteRecord{},
	}
}

func (m *MemoryEnvInviteStore) CreateEnvInvite(_ context.Context, rec *StoredEnvInviteRecord) error {
	if rec == nil || strings.TrimSpace(rec.Code) == "" {
		return errors.New("memory env invite store: invite_code is required")
	}
	cp := cloneStoredEnvInviteRecord(rec)
	m.mu.Lock()
	m.invites[cp.Code] = cp
	m.mu.Unlock()
	return nil
}

func (m *MemoryEnvInviteStore) GetEnvInvite(_ context.Context, code string) (*StoredEnvInviteRecord, error) {
	m.mu.RLock()
	rec := m.invites[strings.TrimSpace(code)]
	m.mu.RUnlock()
	if rec == nil {
		return nil, ErrEnvInviteNotFound
	}
	return cloneStoredEnvInviteRecord(rec), nil
}

func (m *MemoryEnvInviteStore) UpdateEnvInvite(_ context.Context, rec *StoredEnvInviteRecord) error {
	if rec == nil || strings.TrimSpace(rec.Code) == "" {
		return errors.New("memory env invite store: invite_code is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.invites[rec.Code]; !ok {
		return ErrEnvInviteNotFound
	}
	m.invites[rec.Code] = cloneStoredEnvInviteRecord(rec)
	return nil
}

// UnitEnvInviteStoreConfig configures the PROVISIONAL ConfigHub Space/Unit HTTP
// backing adapter for Tier 1 + Tier 2 zero-knowledge env invites.
type UnitEnvInviteStoreConfig struct {
	HubURL     string
	HubToken   string
	Space      string
	HTTPClient *http.Client
}

// UnitEnvInvitePayload is the JSON payload stored in a ConfigHub Space/Unit.
type UnitEnvInvitePayload struct {
	UnitSlug string                 `json:"unit_slug"`
	Space    string                 `json:"space,omitempty"`
	Labels   map[string]string      `json:"labels,omitempty"`
	Data     *StoredEnvInviteRecord `json:"data"`
}

// UnitEnvInviteStore persists Tier 1 + Tier 2 env invites directly as ConfigHub
// Units (`env-invite-<code_lower>`) inside a ConfigHub Space, making the HTTP
// front door completely stateless with no separate database or relay domain.
type UnitEnvInviteStore struct {
	HubURL     string
	HubToken   string
	Space      string
	HTTPClient *http.Client

	mu     sync.RWMutex
	native *nativeHubClient
}

// NewUnitEnvInviteStore creates a ConfigHub Space/Unit HTTP backing adapter for env invites.
// Automatically speaks native core ConfigHub UUID REST (/api/space/{space_id}/unit/{unit_id}/data)
// when pointed at hub.confighub.com / cub-server, and falls back to provisional slug paths for
// mock/proxy endpoints.
func NewUnitEnvInviteStore(cfg UnitEnvInviteStoreConfig) *UnitEnvInviteStore {
	space := strings.TrimSpace(cfg.Space)
	if space == "" {
		space = DefaultEnvInviteSpace
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/")
	hubToken := strings.TrimSpace(cfg.HubToken)
	return &UnitEnvInviteStore{
		HubURL:     hubURL,
		HubToken:   hubToken,
		Space:      space,
		HTTPClient: client,
		native:     newNativeHubClient(hubURL, hubToken, space, client),
	}
}

func (u *UnitEnvInviteStore) nativeClient() *nativeHubClient {
	u.mu.RLock()
	nc := u.native
	u.mu.RUnlock()
	if nc != nil {
		return nc
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.native == nil {
		u.native = newNativeHubClient(u.HubURL, u.HubToken, u.spaceName(), u.client())
	}
	return u.native
}

func (u *UnitEnvInviteStore) spaceName() string {
	if s := strings.TrimSpace(u.Space); s != "" {
		return s
	}
	return DefaultEnvInviteSpace
}

func (u *UnitEnvInviteStore) client() *http.Client {
	if u.HTTPClient != nil {
		return u.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (u *UnitEnvInviteStore) baseURL() (string, error) {
	base := strings.TrimRight(strings.TrimSpace(u.HubURL), "/")
	if base == "" {
		return "", errors.New("unit env invite store: HubURL is required")
	}
	return base, nil
}

func (u *UnitEnvInviteStore) unitCollectionURL() (string, error) {
	base, err := u.baseURL()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/api/space/%s/unit", base, url.PathEscape(u.spaceName())), nil
}

func envInviteUnitSlug(code string) string {
	return "env-invite-" + strings.ToLower(strings.TrimSpace(code))
}

func (u *UnitEnvInviteStore) unitItemURL(code string) (string, error) {
	col, err := u.unitCollectionURL()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/%s", col, url.PathEscape(envInviteUnitSlug(code))), nil
}

func (u *UnitEnvInviteStore) setAuthHeaders(req *http.Request) {
	if tok := strings.TrimSpace(u.HubToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
}

func buildUnitEnvInvitePayload(space string, rec *StoredEnvInviteRecord) UnitEnvInvitePayload {
	return UnitEnvInvitePayload{
		UnitSlug: envInviteUnitSlug(rec.Code),
		Space:    space,
		Labels: map[string]string{
			"kind":        "env-invite",
			"invite_code": rec.Code,
			"app_name":    rec.AppName,
			"variant":     rec.Variant,
			"mode":        rec.Mode,
			"status":      rec.Status,
			"expires_at":  rec.ExpiresAt.UTC().Format(time.RFC3339),
		},
		Data: cloneStoredEnvInviteRecord(rec),
	}
}

func (u *UnitEnvInviteStore) CreateEnvInvite(ctx context.Context, rec *StoredEnvInviteRecord) error {
	if rec == nil || strings.TrimSpace(rec.Code) == "" {
		return errors.New("unit env invite store: invite_code is required")
	}
	nc := u.nativeClient()
	if isNative, spaceID, err := nc.useNativeREST(ctx); err != nil {
		return fmt.Errorf("unit env invite store: %w", err)
	} else if isNative {
		raw, err := json.Marshal(cloneStoredEnvInviteRecord(rec))
		if err != nil {
			return fmt.Errorf("unit env invite store: marshal record: %w", err)
		}
		slug := envInviteUnitSlug(rec.Code)
		labels := map[string]string{
			"kind":     "env-invite",
			"app_name": rec.AppName,
			"variant":  rec.Variant,
			"mode":     rec.Mode,
			"status":   rec.Status,
		}
		if err := nc.SaveUnitJSON(ctx, spaceID, slug, "Env Invite "+rec.Code, labels, raw, "create env invite "+rec.Code, false); err != nil {
			return fmt.Errorf("unit env invite store: %w", err)
		}
		return nil
	}

	endpoint, err := u.unitCollectionURL()
	if err != nil {
		return err
	}

	payload, err := json.Marshal(buildUnitEnvInvitePayload(u.spaceName(), rec))
	if err != nil {
		return fmt.Errorf("unit env invite store: marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	u.setAuthHeaders(req)

	resp, err := u.client().Do(req)
	if err != nil {
		return fmt.Errorf("unit env invite store: create request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("unit env invite store: create returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (u *UnitEnvInviteStore) GetEnvInvite(ctx context.Context, code string) (*StoredEnvInviteRecord, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, ErrEnvInviteNotFound
	}
	nc := u.nativeClient()
	if isNative, spaceID, err := nc.useNativeREST(ctx); err != nil {
		return nil, fmt.Errorf("unit env invite store: %w", err)
	} else if isNative {
		raw, err := nc.GetUnitJSON(ctx, spaceID, envInviteUnitSlug(code), MaxSealedCiphertextBytes+128*1024)
		if errors.Is(err, errNativeUnitNotFound) {
			return nil, ErrEnvInviteNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("unit env invite store: %w", err)
		}
		return decodeUnitEnvInviteRecord(raw)
	}

	endpoint, err := u.unitItemURL(code)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	u.setAuthHeaders(req)

	resp, err := u.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("unit env invite store: get request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxSealedCiphertextBytes+128*1024))
	if err != nil {
		return nil, fmt.Errorf("unit env invite store: read response failed: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrEnvInviteNotFound
	}
	if resp.StatusCode == http.StatusGone {
		return nil, ErrEnvInviteExpired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unit env invite store: get returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return decodeUnitEnvInviteRecord(body)
}

func (u *UnitEnvInviteStore) UpdateEnvInvite(ctx context.Context, rec *StoredEnvInviteRecord) error {
	if rec == nil || strings.TrimSpace(rec.Code) == "" {
		return errors.New("unit env invite store: invite_code is required")
	}
	nc := u.nativeClient()
	if isNative, spaceID, err := nc.useNativeREST(ctx); err != nil {
		return fmt.Errorf("unit env invite store: %w", err)
	} else if isNative {
		raw, err := json.Marshal(cloneStoredEnvInviteRecord(rec))
		if err != nil {
			return fmt.Errorf("unit env invite store: marshal update record: %w", err)
		}
		slug := envInviteUnitSlug(rec.Code)
		if err := nc.SaveUnitJSON(ctx, spaceID, slug, "Env Invite "+rec.Code, nil, raw, "update env invite "+rec.Code+" ("+rec.Status+")", true); err != nil {
			if errors.Is(err, errNativeUnitNotFound) {
				return ErrEnvInviteNotFound
			}
			return fmt.Errorf("unit env invite store: %w", err)
		}
		return nil
	}

	endpoint, err := u.unitItemURL(rec.Code)
	if err != nil {
		return err
	}

	payload, err := json.Marshal(buildUnitEnvInvitePayload(u.spaceName(), rec))
	if err != nil {
		return fmt.Errorf("unit env invite store: marshal update payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	u.setAuthHeaders(req)

	resp, err := u.client().Do(req)
	if err != nil {
		return fmt.Errorf("unit env invite store: update request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))

	switch resp.StatusCode {
	case http.StatusNotFound:
		return ErrEnvInviteNotFound
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		// Some ConfigHub Unit endpoints upsert on POST /api/space/{space}/unit.
		return u.CreateEnvInvite(ctx, rec)
	default:
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("unit env invite store: update returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
	}
	return nil
}

func decodeUnitEnvInviteRecord(body []byte) (*StoredEnvInviteRecord, error) {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		var rec StoredEnvInviteRecord
		if err := json.Unmarshal(envelope.Data, &rec); err == nil && rec.Code != "" {
			if rec.Requests == nil {
				rec.Requests = map[string]*StoredEnvRequest{}
			}
			return &rec, nil
		}
		var b64 string
		if err := json.Unmarshal(envelope.Data, &b64); err == nil && b64 != "" {
			if raw, err := base64.StdEncoding.DecodeString(b64); err == nil {
				var decoded StoredEnvInviteRecord
				if err := json.Unmarshal(raw, &decoded); err == nil && decoded.Code != "" {
					if decoded.Requests == nil {
						decoded.Requests = map[string]*StoredEnvRequest{}
					}
					return &decoded, nil
				}
			}
		}
	}

	var direct StoredEnvInviteRecord
	if err := json.Unmarshal(body, &direct); err == nil && direct.Code != "" {
		if direct.Requests == nil {
			direct.Requests = map[string]*StoredEnvRequest{}
		}
		return &direct, nil
	}

	return nil, errors.New("unit env invite store: response did not contain a valid StoredEnvInviteRecord")
}
