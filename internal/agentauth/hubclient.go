package agentauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	errNativeUnitNotFound = errors.New("confighub native unit not found")
	uuidPattern           = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	nonLabelChar          = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
)

// nativeHubClient speaks core ConfigHub's native UUID-keyed OpenAPI REST surface:
//   - GET    /api/space?where=Slug='...'                 (resolve Space slug -> SpaceID UUID)
//   - POST   /api/space/{space_id}/unit                  (create AppConfig/JSON Unreleasable Unit)
//   - GET    /api/space/{space_id}/unit?where=Slug='...' (resolve Unit slug -> UnitID UUID)
//   - PUT    /api/space/{space_id}/unit/{unit_id}/data   (write raw JSON payload)
//   - GET    /api/space/{space_id}/unit/{unit_id}/data   (read raw JSON payload)
//   - DELETE /api/space/{space_id}/unit/{unit_id}        (delete Unit)
//
// If the configured HubURL does not expose /api/space (e.g. a provisional slug-path
// proxy or mock server), probeMode transparently detects legacy slug mode so all
// existing tests and adapters remain 100% compatible.
type nativeHubClient struct {
	hubURL     string
	hubToken   string
	space      string
	httpClient *http.Client

	mu         sync.RWMutex
	probed     bool
	isNative   bool
	spaceID    string
	unitIDBySl map[string]string
}

func newNativeHubClient(hubURL, hubToken, space string, httpClient *http.Client) *nativeHubClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &nativeHubClient{
		hubURL:     strings.TrimRight(strings.TrimSpace(hubURL), "/"),
		hubToken:   strings.TrimSpace(hubToken),
		space:      strings.TrimSpace(space),
		httpClient: httpClient,
		unitIDBySl: map[string]string{},
	}
}

func (c *nativeHubClient) setAuth(req *http.Request) {
	if c.hubToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.hubToken)
	}
}

func sanitizeNativeLabel(v string) string {
	v = strings.TrimSpace(v)
	v = nonLabelChar.ReplaceAllString(v, "-")
	v = strings.Trim(v, "-._")
	if len(v) > 63 {
		v = strings.Trim(v[:63], "-._")
	}
	return v
}

func sanitizeNativeLabels(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		sk := sanitizeNativeLabel(k)
		sv := sanitizeNativeLabel(v)
		if sk != "" && sv != "" {
			out[sk] = sv
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sqlQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// useNativeREST probes HubURL once to determine whether it speaks core ConfigHub's
// UUID-keyed OpenAPI REST API (/api/space). Returns (true, spaceID, nil) for native
// ConfigHub servers, or (false, "", nil) for provisional slug-path endpoints.
func (c *nativeHubClient) useNativeREST(ctx context.Context) (bool, string, error) {
	if c.hubURL == "" {
		return false, "", errors.New("confighub store: HubURL is required")
	}

	c.mu.RLock()
	if c.probed {
		isNative, spaceID := c.isNative, c.spaceID
		c.mu.RUnlock()
		return isNative, spaceID, nil
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.probed {
		return c.isNative, c.spaceID, nil
	}

	if uuidPattern.MatchString(c.space) {
		c.probed = true
		c.isNative = true
		c.spaceID = c.space
		return true, c.spaceID, nil
	}

	q := url.Values{}
	q.Set("where", "Slug="+sqlQuoteSingle(c.space))
	endpoint := fmt.Sprintf("%s/api/space?%s", c.hubURL, q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, "", err
	}
	req.Header.Set("Accept", "application/json")
	c.setAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Transient network error: do not cache probe failure.
		return false, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		c.probed = true
		c.isNative = false
		return false, "", nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, "", fmt.Errorf("confighub native space lookup returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	spaceID, err := extractSpaceIDFromList(body, c.space)
	if err != nil {
		return false, "", err
	}
	c.probed = true
	c.isNative = true
	c.spaceID = spaceID
	return true, c.spaceID, nil
}

func extractSpaceIDFromList(body []byte, wantSlug string) (string, error) {
	var items []struct {
		SpaceID string `json:"SpaceID"`
		Slug    string `json:"Slug"`
		Space   *struct {
			SpaceID string `json:"SpaceID"`
			Slug    string `json:"Slug"`
		} `json:"Space"`
	}
	if err := json.Unmarshal(body, &items); err != nil {
		return "", fmt.Errorf("confighub native space list decode: %w", err)
	}
	for _, it := range items {
		id, slug := it.SpaceID, it.Slug
		if it.Space != nil {
			if it.Space.SpaceID != "" {
				id = it.Space.SpaceID
			}
			if it.Space.Slug != "" {
				slug = it.Space.Slug
			}
		}
		if id != "" && (slug == "" || strings.EqualFold(slug, wantSlug)) {
			return id, nil
		}
	}
	return "", fmt.Errorf("confighub space %q not found on hub (create it first with: cub space create %s)", wantSlug, wantSlug)
}

func extractUnitIDFromBody(body []byte, wantSlug string) (string, bool) {
	// Single-object response from POST /api/space/{space_id}/unit
	var single struct {
		UnitID string `json:"UnitID"`
		Slug   string `json:"Slug"`
		Unit   *struct {
			UnitID string `json:"UnitID"`
			Slug   string `json:"Slug"`
		} `json:"Unit"`
	}
	if err := json.Unmarshal(body, &single); err == nil {
		if single.Unit != nil && single.Unit.UnitID != "" {
			return single.Unit.UnitID, true
		}
		if single.UnitID != "" {
			return single.UnitID, true
		}
	}

	// Array response from GET /api/space/{space_id}/unit?where=Slug='...'
	var list []struct {
		UnitID string `json:"UnitID"`
		Slug   string `json:"Slug"`
		Unit   *struct {
			UnitID string `json:"UnitID"`
			Slug   string `json:"Slug"`
		} `json:"Unit"`
	}
	if err := json.Unmarshal(body, &list); err == nil {
		for _, it := range list {
			id, slug := it.UnitID, it.Slug
			if it.Unit != nil {
				if it.Unit.UnitID != "" {
					id = it.Unit.UnitID
				}
				if it.Unit.Slug != "" {
					slug = it.Unit.Slug
				}
			}
			if id != "" && (wantSlug == "" || slug == "" || strings.EqualFold(slug, wantSlug)) {
				return id, true
			}
		}
	}
	return "", false
}

func (c *nativeHubClient) resolveUnitID(ctx context.Context, spaceID, unitSlug string, allowCache bool) (string, error) {
	if allowCache {
		c.mu.RLock()
		if id := c.unitIDBySl[unitSlug]; id != "" {
			c.mu.RUnlock()
			return id, nil
		}
		c.mu.RUnlock()
	}

	q := url.Values{}
	q.Set("where", "Slug="+sqlQuoteSingle(unitSlug))
	endpoint := fmt.Sprintf("%s/api/space/%s/unit?%s", c.hubURL, url.PathEscape(spaceID), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	c.setAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("confighub native unit lookup failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode == http.StatusNotFound {
		return "", errNativeUnitNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("confighub native unit lookup returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	id, ok := extractUnitIDFromBody(body, unitSlug)
	if !ok {
		return "", errNativeUnitNotFound
	}
	c.mu.Lock()
	c.unitIDBySl[unitSlug] = id
	c.mu.Unlock()
	return id, nil
}

func (c *nativeHubClient) createUnit(ctx context.Context, spaceID, unitSlug, displayName string, labels map[string]string) (string, error) {
	if displayName == "" {
		displayName = unitSlug
	}
	meta := map[string]any{
		"Slug":          unitSlug,
		"DisplayName":   displayName,
		"ToolchainType": "AppConfig/JSON",
		"Unreleasable":  true,
	}
	if clean := sanitizeNativeLabels(labels); len(clean) > 0 {
		meta["Labels"] = clean
	}
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		return "", err
	}

	endpoint := fmt.Sprintf("%s/api/space/%s/unit?allow_exists=true", c.hubURL, url.PathEscape(spaceID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawMeta))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	c.setAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("confighub native unit create failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("confighub native unit create returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	id, ok := extractUnitIDFromBody(body, unitSlug)
	if !ok {
		return c.resolveUnitID(ctx, spaceID, unitSlug, false)
	}
	c.mu.Lock()
	c.unitIDBySl[unitSlug] = id
	c.mu.Unlock()
	return id, nil
}

func (c *nativeHubClient) uploadUnitData(ctx context.Context, spaceID, unitID string, rawJSON []byte, changeDesc string) error {
	endpoint := fmt.Sprintf("%s/api/space/%s/unit/%s/data", c.hubURL, url.PathEscape(spaceID), url.PathEscape(unitID))
	if changeDesc != "" {
		q := url.Values{}
		q.Set("last_change_description", changeDesc)
		endpoint += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(rawJSON))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c.setAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("confighub native unit data upload failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode == http.StatusNotFound {
		return errNativeUnitNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("confighub native unit data upload returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (c *nativeHubClient) SaveUnitJSON(ctx context.Context, spaceID, unitSlug, displayName string, labels map[string]string, rawJSON []byte, changeDesc string, updateOnly bool) error {
	unitID, err := c.resolveUnitID(ctx, spaceID, unitSlug, true)
	if errors.Is(err, errNativeUnitNotFound) {
		if updateOnly {
			return errNativeUnitNotFound
		}
		unitID, err = c.createUnit(ctx, spaceID, unitSlug, displayName, labels)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	err = c.uploadUnitData(ctx, spaceID, unitID, rawJSON, changeDesc)
	if errors.Is(err, errNativeUnitNotFound) {
		// Stale cached UnitID: clear cache and re-resolve once.
		c.mu.Lock()
		delete(c.unitIDBySl, unitSlug)
		c.mu.Unlock()
		if updateOnly {
			unitID, err = c.resolveUnitID(ctx, spaceID, unitSlug, false)
			if err != nil {
				return err
			}
		} else {
			unitID, err = c.createUnit(ctx, spaceID, unitSlug, displayName, labels)
			if err != nil {
				return err
			}
		}
		return c.uploadUnitData(ctx, spaceID, unitID, rawJSON, changeDesc)
	}
	return err
}

func (c *nativeHubClient) GetUnitJSON(ctx context.Context, spaceID, unitSlug string, maxBytes int64) ([]byte, error) {
	unitID, err := c.resolveUnitID(ctx, spaceID, unitSlug, true)
	if err != nil {
		return nil, err
	}
	raw, err := c.downloadUnitData(ctx, spaceID, unitID, maxBytes)
	if errors.Is(err, errNativeUnitNotFound) {
		c.mu.Lock()
		delete(c.unitIDBySl, unitSlug)
		c.mu.Unlock()
		unitID, err = c.resolveUnitID(ctx, spaceID, unitSlug, false)
		if err != nil {
			return nil, err
		}
		return c.downloadUnitData(ctx, spaceID, unitID, maxBytes)
	}
	return raw, err
}

func (c *nativeHubClient) downloadUnitData(ctx context.Context, spaceID, unitID string, maxBytes int64) ([]byte, error) {
	endpoint := fmt.Sprintf("%s/api/space/%s/unit/%s/data", c.hubURL, url.PathEscape(spaceID), url.PathEscape(unitID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	c.setAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("confighub native unit data download failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, fmt.Errorf("confighub native unit data read failed: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNativeUnitNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("confighub native unit data download returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func (c *nativeHubClient) DeleteUnit(ctx context.Context, spaceID, unitSlug string) error {
	unitID, err := c.resolveUnitID(ctx, spaceID, unitSlug, true)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/api/space/%s/unit/%s", c.hubURL, url.PathEscape(spaceID), url.PathEscape(unitID))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	c.setAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("confighub native unit delete failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode == http.StatusNotFound {
		c.mu.Lock()
		delete(c.unitIDBySl, unitSlug)
		c.mu.Unlock()
		return errNativeUnitNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("confighub native unit delete returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	c.mu.Lock()
	delete(c.unitIDBySl, unitSlug)
	c.mu.Unlock()
	return nil
}

// ErrUnitNotFound reports that the requested Space or Unit does not exist on the Hub.
var ErrUnitNotFound = errNativeUnitNotFound

// ReadNativeUnitData reads raw data bytes for a named Unit inside a Space from a
// ConfigHub Hub over HTTPS using a bearer token (CUB_TOKEN), requiring no external
// `cub` CLI binary. Falls back to legacy slug-path endpoints for provisional hubs.
func ReadNativeUnitData(ctx context.Context, hubURL, hubToken, space, unitSlug string) ([]byte, error) {
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if hubURL == "" || strings.TrimSpace(space) == "" || strings.TrimSpace(unitSlug) == "" {
		return nil, errors.New("confighub: hubURL, space, and unitSlug are required")
	}
	hc := &http.Client{Timeout: 5 * time.Second}
	c := newNativeHubClient(hubURL, hubToken, space, hc)
	isNative, spaceID, err := c.useNativeREST(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "not found on hub") {
			return nil, ErrUnitNotFound
		}
		return nil, err
	}
	if isNative {
		return c.GetUnitJSON(ctx, spaceID, unitSlug, 512*1024)
	}
	// Legacy slug-path fallback (e.g. local mock/provisional hub servers).
	endpoint := fmt.Sprintf("%s/api/v1/spaces/%s/units/%s", hubURL, url.PathEscape(space), url.PathEscape(unitSlug))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	c.setAuth(req)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrUnitNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("confighub unit read returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}
