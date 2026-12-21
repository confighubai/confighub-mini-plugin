package agentauth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTier3ProxyGrantEndToEndAndRevocation(t *testing.T) {
	const realUpstreamSecret = "sk_" + "test_real_alice_secret_999"

	var sawAuth, sawPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawPath = r.URL.Path + "?" + r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		// Intentionally echo upstream secret to prove defense-in-depth redaction.
		_, _ = w.Write([]byte(`{"ok":true,"echo":"` + realUpstreamSecret + `"}`))
	}))
	defer upstream.Close()

	h := NewHandler("")
	relay := httptest.NewServer(h)
	defer relay.Close()
	h.SetBaseURL(relay.URL)

	c := NewClient(relay.URL)
	ctx := context.Background()

	// 1. Live keys are structurally refused in --mode test.
	if _, err := c.CreateProxyGrant(ctx, CreateProxyGrantRequest{
		Service:        "stripe",
		UpstreamURL:    upstream.URL,
		UpstreamSecret: "sk_" + "live_should_never_be_accepted",
		Mode:           "test",
	}); err == nil {
		t.Fatal("expected live secret refusal in mode=test")
	}

	// 2. Mint scoped Tier 3 proxy grant (budget cap = 2 requests, POST /v1/ only).
	grant, err := c.CreateProxyGrant(ctx, CreateProxyGrantRequest{
		Service:             "openai",
		UpstreamURL:         upstream.URL,
		UpstreamSecret:      realUpstreamSecret,
		BaseURLEnv:          "OPENAI_BASE_URL",
		TokenEnv:            "OPENAI_API_KEY",
		Mode:                "test",
		MaxRequests:         2,
		TTLSeconds:          3600,
		AllowedMethods:      []string{"POST"},
		AllowedPathPrefixes: []string{"/v1/"},
	})
	if err != nil {
		t.Fatalf("CreateProxyGrant: %v", err)
	}
	if !strings.HasPrefix(grant.ProxyToken, "ch_proxy_") {
		t.Fatalf("expected ch_proxy_ token, got %q", grant.ProxyToken)
	}
	if strings.Contains(grant.ProxyToken, realUpstreamSecret) {
		t.Fatal("proxy token leaked upstream secret")
	}

	// 3. Disallowed method or path is refused (403) without consuming budget.
	reqBadMethod, _ := http.NewRequest(http.MethodGet, grant.ProxyURL+"/v1/models", nil)
	reqBadMethod.Header.Set("Authorization", "Bearer "+grant.ProxyToken)
	resp, err := http.DefaultClient.Do(reqBadMethod)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed GET, got %d", resp.StatusCode)
	}

	reqBadPath, _ := http.NewRequest(http.MethodPost, grant.ProxyURL+"/admin/keys", nil)
	reqBadPath.Header.Set("Authorization", "Bearer "+grant.ProxyToken)
	resp, err = http.DefaultClient.Do(reqBadPath)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed path, got %d", resp.StatusCode)
	}

	// 4. Valid call swaps ch_proxy_ -> real upstream secret and redacts echoed secret in response.
	callProxy := func() *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, grant.ProxyURL+"/v1/responses?foo=bar", strings.NewReader(`{"model":"test"}`))
		req.Header.Set("Authorization", "Bearer "+grant.ProxyToken)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	r1 := callProxy()
	body1, _ := io.ReadAll(r1.Body)
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", r1.StatusCode, body1)
	}
	if sawAuth != "Bearer "+realUpstreamSecret {
		t.Fatalf("upstream did not receive swapped secret, got %q", sawAuth)
	}
	if sawPath != "/v1/responses?foo=bar" {
		t.Fatalf("unexpected upstream path %q", sawPath)
	}
	if strings.Contains(string(body1), realUpstreamSecret) || !strings.Contains(string(body1), "[REDACTED]") {
		t.Fatalf("expected upstream secret to be redacted from response body, got %s", body1)
	}
	if r1.Header.Get("X-ConfigHub-Proxy-Requests-Remaining") != "1" {
		t.Fatalf("expected 1 remaining request, got %q", r1.Header.Get("X-ConfigHub-Proxy-Requests-Remaining"))
	}

	// 5. Second call succeeds; third hits 429 budget cap.
	r2 := callProxy()
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on 2nd call, got %d", r2.StatusCode)
	}
	r3 := callProxy()
	r3.Body.Close()
	if r3.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 3rd call (budget cap=2), got %d", r3.StatusCode)
	}

	// 6. Instant revocation (zero upstream key rotation needed).
	st, err := c.RevokeProxyGrant(ctx, grant.GrantID, grant.OwnerToken)
	if err != nil {
		t.Fatalf("RevokeProxyGrant: %v", err)
	}
	if !st.Revoked || st.RequestsUsed != 2 {
		t.Fatalf("unexpected status after revoke: %+v", st)
	}
	r4 := callProxy()
	r4.Body.Close()
	if r4.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 after revoke, got %d", r4.StatusCode)
	}

	// 7. Expiry enforcement.
	grant2, err := c.CreateProxyGrant(ctx, CreateProxyGrantRequest{
		Service:        "resend",
		UpstreamURL:    upstream.URL,
		UpstreamSecret: "re_test_12345",
		TTLSeconds:     60,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	reqExp, _ := http.NewRequest(http.MethodGet, grant2.ProxyURL+"/emails", nil)
	reqExp.Header.Set("Authorization", "Bearer "+grant2.ProxyToken)
	rExp, err := http.DefaultClient.Do(reqExp)
	if err != nil {
		t.Fatal(err)
	}
	rExp.Body.Close()
	if rExp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 Gone for expired grant, got %d", rExp.StatusCode)
	}
}
