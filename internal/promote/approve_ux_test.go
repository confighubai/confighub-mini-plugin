package promote

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildConfigHubGUIURL(t *testing.T) {
	got := buildConfigHubGUIURL("https://hub.confighub.com/", "shop-base", "order-42")
	want := "https://hub.confighub.com/spaces/shop-base?changeorder=order-42"
	if got != want {
		t.Fatalf("gui url = %q, want %q", got, want)
	}
	if root := buildConfigHubGUIURL("", "", ""); root != "https://hub.confighub.com/spaces" {
		t.Fatalf("default root = %q", root)
	}
}

func TestApproveTUIApproveRejectGUIAndQuit(t *testing.T) {
	orders := []approveOrderView{
		{
			Ref:         "shop-base/order-1",
			Base:        "shop-base",
			Name:        "order-1",
			Targets:     []string{"shop-live"},
			Description: "Raise RATE_LIMIT for launch",
			Diffs:       []string{"- RATE_LIMIT=100", "+ RATE_LIMIT=600"},
			GUIURL:      "https://hub.confighub.com/spaces/shop-base?changeorder=order-1",
		},
		{
			Ref:         "shop-base/order-2",
			Base:        "shop-base",
			Name:        "order-2",
			Targets:     []string{"shop-live"},
			Description: "Disable TLS check",
			Diffs:       []string{"- TLS=on", "+ TLS=off"},
			GUIURL:      "https://hub.confighub.com/spaces/shop-base?changeorder=order-2",
		},
	}

	var approvedRefs, rejectedRefs, rejectedReasons, openedURLs []string
	actions := approveUXActions{
		list: func() ([]approveOrderView, error) { return orders, nil },
		approve: func(ref, note string) error {
			approvedRefs = append(approvedRefs, ref)
			return nil
		},
		reject: func(ref, reason string) error {
			rejectedRefs = append(rejectedRefs, ref)
			rejectedReasons = append(rejectedReasons, reason)
			return nil
		},
		openGUI: func(u string) error {
			openedURLs = append(openedURLs, u)
			return nil
		},
	}

	// Open GUI on order 1, then approve order 1; reject order 2 with reason.
	input := "g\na\nr\nTLS must remain on\n"
	var out bytes.Buffer
	if err := runApproveTUI(strings.NewReader(input), &out, actions, "Owner approved", false); err != nil {
		t.Fatalf("runApproveTUI: %v", err)
	}
	if len(openedURLs) != 1 || openedURLs[0] != orders[0].GUIURL {
		t.Fatalf("openedURLs = %v", openedURLs)
	}
	if len(approvedRefs) != 1 || approvedRefs[0] != "shop-base/order-1" {
		t.Fatalf("approvedRefs = %v", approvedRefs)
	}
	if len(rejectedRefs) != 1 || rejectedRefs[0] != "shop-base/order-2" || rejectedReasons[0] != "TLS must remain on" {
		t.Fatalf("rejected = %v / %v", rejectedRefs, rejectedReasons)
	}
	if !strings.Contains(out.String(), "Summary: 1 approved, 1 rejected, 0 skipped.") {
		t.Fatalf("unexpected TUI output:\n%s", out.String())
	}
}

func TestApproveWebHandlerEnforcesCSRFAndHandlesApproveReject(t *testing.T) {
	orders := []approveOrderView{
		{
			Ref:         "api-base/order-9",
			Base:        "api-base",
			Name:        "order-9",
			Targets:     []string{"api-live"},
			Description: "Scale replicas 2 -> 4",
			Diffs:       []string{"replicas: 2 -> 4"},
			GUIURL:      "https://hub.confighub.com/spaces/api-base?changeorder=order-9",
		},
	}
	var approved, rejected string
	h := newApproveWebHandler(approveUXActions{
		list:    func() ([]approveOrderView, error) { return orders, nil },
		approve: func(ref, note string) error { approved = ref + "|" + note; return nil },
		reject:  func(ref, reason string) error { rejected = ref + "|" + reason; return nil },
	}, "secret-csrf-token", "https://hub.confighub.com")

	// 1. HTML inbox renders Vo page with ConfigHub GUI link and order ref.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"CONFIGHUB · APPROVAL INBOX", "api-base/order-9", "Open in ConfigHub GUI", "Scale replicas 2 -&gt; 4"} {
		if !strings.Contains(body, want) {
			t.Fatalf("GET / missing %q", want)
		}
	}

	// 2. JSON waiting endpoint.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/waiting", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/waiting = %d", rec.Code)
	}
	var payload struct {
		Orders []approveOrderView `json:"orders"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || len(payload.Orders) != 1 {
		t.Fatalf("bad /api/waiting response: %v / %s", err, rec.Body.String())
	}

	// 3. POST /api/approve without CSRF must fail 403.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/approve", strings.NewReader(`{"ref":"api-base/order-9"}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF = %d, want 403", rec.Code)
	}

	// 4. POST /api/approve with CSRF succeeds.
	req := httptest.NewRequest(http.MethodPost, "/api/approve", strings.NewReader(`{"ref":"api-base/order-9","note":"LGTM"}`))
	req.Header.Set("X-CSRF-Token", "secret-csrf-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || approved != "api-base/order-9|LGTM" {
		t.Fatalf("approve = %d / %q", rec.Code, approved)
	}

	// 5. POST /api/reject with CSRF succeeds.
	req = httptest.NewRequest(http.MethodPost, "/api/reject", strings.NewReader(`{"ref":"api-base/order-9","reason":"wait till Monday"}`))
	req.Header.Set("X-CSRF-Token", "secret-csrf-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rejected != "api-base/order-9|wait till Monday" {
		t.Fatalf("reject = %d / %q", rec.Code, rejected)
	}
}
