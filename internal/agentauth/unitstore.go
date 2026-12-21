package agentauth

import (
	"bytes"
	"context"
	"encoding/base64"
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
	// DefaultDiffSpace is the default ConfigHub Space used by UnitDiffStore.
	DefaultDiffSpace = "ephemeral-diffs"
)

var (
	// ErrDiffNotFound indicates the requested diff record does not exist or has been deleted.
	ErrDiffNotFound = errors.New("diff not found")
	// ErrDiffExpired indicates the requested diff record has passed its TTL.
	ErrDiffExpired = errors.New("diff expired")
)

// StoredDiffRecord is the exported persistence DTO for hosted redacted diffs.
// Only diffs that have already passed client-side redaction and server-side
// secret scanning (422) may be persisted via DiffStore.
type StoredDiffRecord struct {
	ID         string    `json:"diff_id"`
	ShortID    string    `json:"short_id"`
	OwnerID    string    `json:"owner_id,omitempty"`
	OrgID      string    `json:"org_id,omitempty"`
	Title      string    `json:"title"`
	Format     string    `json:"format"`
	Content    string    `json:"content"`
	SHA256     string    `json:"content_sha256"`
	Visibility string    `json:"visibility"`
	ExpiresAt  time.Time `json:"expires_at"`
	Deleted    bool      `json:"deleted,omitempty"`
}

// DiffStore abstracts persistence of already-redacted ephemeral diff records.
type DiffStore interface {
	SaveDiff(ctx context.Context, rec *StoredDiffRecord) error
	GetDiffByShortID(ctx context.Context, shortID string) (*StoredDiffRecord, error)
	MarkDiffDeleted(ctx context.Context, diffID string) error
}

type diffByIDGetter interface {
	GetDiffByID(ctx context.Context, diffID string) (*StoredDiffRecord, error)
}

func cloneStoredDiffRecord(rec *StoredDiffRecord) *StoredDiffRecord {
	if rec == nil {
		return nil
	}
	cp := *rec
	return &cp
}

// MemoryDiffStore is the default in-memory DiffStore preserving single-process behavior.
type MemoryDiffStore struct {
	mu      sync.RWMutex
	byID    map[string]*StoredDiffRecord
	byShort map[string]*StoredDiffRecord
}

// NewMemoryDiffStore creates a thread-safe in-memory DiffStore.
func NewMemoryDiffStore() *MemoryDiffStore {
	return &MemoryDiffStore{
		byID:    map[string]*StoredDiffRecord{},
		byShort: map[string]*StoredDiffRecord{},
	}
}

func (m *MemoryDiffStore) SaveDiff(_ context.Context, rec *StoredDiffRecord) error {
	if rec == nil || strings.TrimSpace(rec.ID) == "" || strings.TrimSpace(rec.ShortID) == "" {
		return errors.New("memory diff store: diff_id and short_id are required")
	}
	cp := cloneStoredDiffRecord(rec)
	m.mu.Lock()
	m.byID[cp.ID] = cp
	m.byShort[cp.ShortID] = cp
	m.mu.Unlock()
	return nil
}

func (m *MemoryDiffStore) GetDiffByShortID(_ context.Context, shortID string) (*StoredDiffRecord, error) {
	m.mu.RLock()
	rec := m.byShort[strings.TrimSpace(shortID)]
	m.mu.RUnlock()
	if rec == nil {
		return nil, ErrDiffNotFound
	}
	return cloneStoredDiffRecord(rec), nil
}

func (m *MemoryDiffStore) GetDiffByID(_ context.Context, diffID string) (*StoredDiffRecord, error) {
	m.mu.RLock()
	rec := m.byID[strings.TrimSpace(diffID)]
	m.mu.RUnlock()
	if rec == nil {
		return nil, ErrDiffNotFound
	}
	return cloneStoredDiffRecord(rec), nil
}

func (m *MemoryDiffStore) MarkDiffDeleted(_ context.Context, diffID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.byID[strings.TrimSpace(diffID)]
	if rec == nil || rec.Deleted {
		return ErrDiffNotFound
	}
	rec.Deleted = true
	return nil
}

// UnitDiffStoreConfig configures the PROVISIONAL ConfigHub Space/Unit HTTP backing adapter.
type UnitDiffStoreConfig struct {
	HubURL     string
	HubToken   string
	Space      string
	HTTPClient *http.Client
}

// UnitDiffPayload is the PROVISIONAL JSON payload stored in a ConfigHub Space/Unit.
type UnitDiffPayload struct {
	UnitSlug string            `json:"unit_slug"`
	Space    string            `json:"space,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	Data     *StoredDiffRecord `json:"data"`
}

// UnitDiffStore is a PROVISIONAL: ConfigHub Space/Unit HTTP backing adapter.
//
// It persists only already-redacted diff records as ConfigHub Units (`diff-<short_id>`)
// in a dedicated Space (default "ephemeral-diffs"). Handler still performs pre-persist
// secret scanning (422), TTL enforcement (410 Gone), and sandbox CSP headers so raw
// credentials never enter ConfigHub Unit history.
type UnitDiffStore struct {
	HubURL     string
	HubToken   string
	Space      string
	HTTPClient *http.Client

	mu          sync.RWMutex
	diffToShort map[string]string
	native      *nativeHubClient
}

// NewUnitDiffStore creates a ConfigHub Space/Unit HTTP backing adapter.
// Automatically speaks native core ConfigHub UUID REST (/api/space/{space_id}/unit/{unit_id}/data)
// when pointed at hub.confighub.com / cub-server, and falls back to provisional slug paths for
// mock/proxy endpoints.
func NewUnitDiffStore(cfg UnitDiffStoreConfig) *UnitDiffStore {
	space := strings.TrimSpace(cfg.Space)
	if space == "" {
		space = DefaultDiffSpace
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/")
	hubToken := strings.TrimSpace(cfg.HubToken)
	return &UnitDiffStore{
		HubURL:      hubURL,
		HubToken:    hubToken,
		Space:       space,
		HTTPClient:  client,
		diffToShort: map[string]string{},
		native:      newNativeHubClient(hubURL, hubToken, space, client),
	}
}

func (u *UnitDiffStore) nativeClient() *nativeHubClient {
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

func (u *UnitDiffStore) spaceName() string {
	if s := strings.TrimSpace(u.Space); s != "" {
		return s
	}
	return DefaultDiffSpace
}

func (u *UnitDiffStore) client() *http.Client {
	if u.HTTPClient != nil {
		return u.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (u *UnitDiffStore) baseURL() (string, error) {
	base := strings.TrimRight(strings.TrimSpace(u.HubURL), "/")
	if base == "" {
		return "", errors.New("unit diff store: HubURL is required")
	}
	return base, nil
}

func (u *UnitDiffStore) unitCollectionURL() (string, error) {
	base, err := u.baseURL()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/api/space/%s/unit", base, url.PathEscape(u.spaceName())), nil
}

func (u *UnitDiffStore) unitItemURL(shortID string) (string, error) {
	col, err := u.unitCollectionURL()
	if err != nil {
		return "", err
	}
	slug := "diff-" + strings.TrimSpace(shortID)
	return fmt.Sprintf("%s/%s", col, url.PathEscape(slug)), nil
}

func (u *UnitDiffStore) setAuthHeaders(req *http.Request) {
	if tok := strings.TrimSpace(u.HubToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
}

func buildUnitPayload(space string, rec *StoredDiffRecord) UnitDiffPayload {
	return UnitDiffPayload{
		UnitSlug: "diff-" + rec.ShortID,
		Space:    space,
		Labels: map[string]string{
			"short_id":       rec.ShortID,
			"diff_id":        rec.ID,
			"expires_at":     rec.ExpiresAt.UTC().Format(time.RFC3339),
			"owner_id":       rec.OwnerID,
			"format":         rec.Format,
			"content_sha256": rec.SHA256,
		},
		Data: cloneStoredDiffRecord(rec),
	}
}

func (u *UnitDiffStore) SaveDiff(ctx context.Context, rec *StoredDiffRecord) error {
	if rec == nil || strings.TrimSpace(rec.ID) == "" || strings.TrimSpace(rec.ShortID) == "" {
		return errors.New("unit diff store: diff_id and short_id are required")
	}
	nc := u.nativeClient()
	if isNative, spaceID, err := nc.useNativeREST(ctx); err != nil {
		return fmt.Errorf("unit diff store: %w", err)
	} else if isNative {
		raw, err := json.Marshal(cloneStoredDiffRecord(rec))
		if err != nil {
			return fmt.Errorf("unit diff store: marshal record: %w", err)
		}
		slug := "diff-" + strings.ToLower(strings.TrimSpace(rec.ShortID))
		labels := map[string]string{
			"kind":     "ephemeral-diff",
			"short_id": rec.ShortID,
			"format":   rec.Format,
		}
		if err := nc.SaveUnitJSON(ctx, spaceID, slug, rec.Title, labels, raw, "save redacted diff "+rec.ShortID, false); err != nil {
			return fmt.Errorf("unit diff store: %w", err)
		}
		u.mu.Lock()
		if u.diffToShort == nil {
			u.diffToShort = map[string]string{}
		}
		u.diffToShort[rec.ID] = rec.ShortID
		u.mu.Unlock()
		return nil
	}

	endpoint, err := u.unitCollectionURL()
	if err != nil {
		return err
	}

	payload, err := json.Marshal(buildUnitPayload(u.spaceName(), rec))
	if err != nil {
		return fmt.Errorf("unit diff store: marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	u.setAuthHeaders(req)

	resp, err := u.client().Do(req)
	if err != nil {
		return fmt.Errorf("unit diff store: save request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("unit diff store: save returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	u.mu.Lock()
	if u.diffToShort == nil {
		u.diffToShort = map[string]string{}
	}
	u.diffToShort[rec.ID] = rec.ShortID
	u.mu.Unlock()
	return nil
}

func (u *UnitDiffStore) GetDiffByShortID(ctx context.Context, shortID string) (*StoredDiffRecord, error) {
	shortID = strings.TrimSpace(shortID)
	if shortID == "" {
		return nil, ErrDiffNotFound
	}
	nc := u.nativeClient()
	if isNative, spaceID, err := nc.useNativeREST(ctx); err != nil {
		return nil, fmt.Errorf("unit diff store: %w", err)
	} else if isNative {
		slug := "diff-" + strings.ToLower(shortID)
		raw, err := nc.GetUnitJSON(ctx, spaceID, slug, MaxDiffBytes+64*1024)
		if errors.Is(err, errNativeUnitNotFound) {
			return nil, ErrDiffNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("unit diff store: %w", err)
		}
		rec, err := decodeUnitDiffRecord(raw)
		if err != nil {
			return nil, err
		}
		if rec.ID != "" && rec.ShortID != "" {
			u.mu.Lock()
			if u.diffToShort == nil {
				u.diffToShort = map[string]string{}
			}
			u.diffToShort[rec.ID] = rec.ShortID
			u.mu.Unlock()
		}
		return rec, nil
	}

	endpoint, err := u.unitItemURL(shortID)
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
		return nil, fmt.Errorf("unit diff store: get request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxDiffBytes+64*1024))
	if err != nil {
		return nil, fmt.Errorf("unit diff store: read response failed: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrDiffNotFound
	}
	if resp.StatusCode == http.StatusGone {
		return nil, ErrDiffExpired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unit diff store: get returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	rec, err := decodeUnitDiffRecord(body)
	if err != nil {
		return nil, err
	}
	if rec.ID != "" && rec.ShortID != "" {
		u.mu.Lock()
		if u.diffToShort == nil {
			u.diffToShort = map[string]string{}
		}
		u.diffToShort[rec.ID] = rec.ShortID
		u.mu.Unlock()
	}
	return rec, nil
}

func (u *UnitDiffStore) GetDiffByID(ctx context.Context, diffID string) (*StoredDiffRecord, error) {
	u.mu.RLock()
	shortID := u.diffToShort[strings.TrimSpace(diffID)]
	u.mu.RUnlock()
	if shortID == "" {
		return nil, ErrDiffNotFound
	}
	return u.GetDiffByShortID(ctx, shortID)
}

func (u *UnitDiffStore) MarkDiffDeleted(ctx context.Context, diffID string) error {
	diffID = strings.TrimSpace(diffID)
	u.mu.RLock()
	shortID := u.diffToShort[diffID]
	u.mu.RUnlock()
	if shortID == "" {
		return ErrDiffNotFound
	}

	nc := u.nativeClient()
	if isNative, spaceID, err := nc.useNativeREST(ctx); err != nil {
		return fmt.Errorf("unit diff store: %w", err)
	} else if isNative {
		slug := "diff-" + strings.ToLower(shortID)
		if err := nc.DeleteUnit(ctx, spaceID, slug); err != nil {
			if errors.Is(err, errNativeUnitNotFound) {
				return ErrDiffNotFound
			}
			return fmt.Errorf("unit diff store: %w", err)
		}
		u.mu.Lock()
		delete(u.diffToShort, diffID)
		u.mu.Unlock()
		return nil
	}

	endpoint, err := u.unitItemURL(shortID)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	u.setAuthHeaders(req)

	resp, err := u.client().Do(req)
	if err != nil {
		return fmt.Errorf("unit diff store: delete request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))

	switch resp.StatusCode {
	case http.StatusNotFound:
		return ErrDiffNotFound
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		if err := u.fallbackMarkDeleted(ctx, endpoint, diffID, shortID); err != nil {
			return err
		}
	default:
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("unit diff store: delete returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
	}

	u.mu.Lock()
	delete(u.diffToShort, diffID)
	u.mu.Unlock()
	return nil
}

func (u *UnitDiffStore) fallbackMarkDeleted(ctx context.Context, itemEndpoint, diffID, shortID string) error {
	rec, err := u.GetDiffByShortID(ctx, shortID)
	if err != nil {
		if !errors.Is(err, ErrDiffNotFound) {
			return err
		}
		rec = &StoredDiffRecord{ID: diffID, ShortID: shortID}
	}
	rec.Deleted = true

	payload, err := json.Marshal(buildUnitPayload(u.spaceName(), rec))
	if err != nil {
		return fmt.Errorf("unit diff store: marshal fallback delete: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, itemEndpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	u.setAuthHeaders(req)

	resp, err := u.client().Do(req)
	if err != nil {
		return fmt.Errorf("unit diff store: fallback mark request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode == http.StatusNotFound {
		return ErrDiffNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("unit diff store: fallback mark returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func decodeUnitDiffRecord(body []byte) (*StoredDiffRecord, error) {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		var rec StoredDiffRecord
		if err := json.Unmarshal(envelope.Data, &rec); err == nil && rec.ShortID != "" {
			return &rec, nil
		}
		var b64 string
		if err := json.Unmarshal(envelope.Data, &b64); err == nil && b64 != "" {
			if raw, err := base64.StdEncoding.DecodeString(b64); err == nil {
				var decoded StoredDiffRecord
				if err := json.Unmarshal(raw, &decoded); err == nil && decoded.ShortID != "" {
					return &decoded, nil
				}
			}
		}
	}

	var direct StoredDiffRecord
	if err := json.Unmarshal(body, &direct); err == nil && direct.ShortID != "" {
		return &direct, nil
	}

	return nil, errors.New("unit diff store: response did not contain a valid StoredDiffRecord")
}
