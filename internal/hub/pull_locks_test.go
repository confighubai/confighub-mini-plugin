package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func TestPullLocksFromHubCachesAndEnforcesPreToolUseInFreshContainer(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_CHANGES_DIR", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("CONFIGHUB_SPACE", "shop-staging")

	const hubYAML = `# ConfigHub field locks promoted from local plugin (cub local to-hub)
schema_version: 1
project: checkout
locks:
  - key: DB_MAX_CONNS
    reason: "RDS connection ceiling (locked by agent-1)"
    locked_by: "platform-lead"
    locked_at: 2026-12-26T10:00:00Z
  - key: STRIPE_MODE
    reason: "Keep test mode in staging"
`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-proposer-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/api/space" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"SpaceID":"11111111-1111-1111-1111-111111111111","Slug":"shop-staging"}]`))
		case r.URL.Path == "/api/space/11111111-1111-1111-1111-111111111111/unit" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"UnitID":"22222222-2222-2222-2222-222222222222","Slug":"field-locks"}]`))
		case r.URL.Path == "/api/space/11111111-1111-1111-1111-111111111111/unit/22222222-2222-2222-2222-222222222222/data" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/yaml")
			_, _ = w.Write([]byte(hubYAML))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("CUB_TOKEN", "test-proposer-token")
	t.Setenv("CUB_SERVER", srv.URL)

	// Fresh agent-2 container directory: ZERO local locks.json, ZERO confighub.starter.yaml!
	agent2Dir := t.TempDir()
	cfgPath := filepath.Join(agent2Dir, "deploy-config.yaml")
	if err := os.WriteFile(cfgPath, []byte("service: checkout\nDB_MAX_CONNS: 50\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Pull locks directly via HTTPS (no full cub binary needed!).
	var out bytes.Buffer
	if err := PullLocksFromHub([]string{"--dir", agent2Dir, "--space", "shop-staging"}, &out); err != nil {
		t.Fatalf("PullLocksFromHub failed: %v", err)
	}
	if !strings.Contains(out.String(), "Synced 2 field lock(s)") || !strings.Contains(out.String(), "DB_MAX_CONNS") {
		t.Fatalf("unexpected pull-locks output:\n%s", out.String())
	}
	var cardOut bytes.Buffer
	t.Setenv("NO_COLOR", "1")
	if err := journal.StatusCard([]string{"--dir", agent2Dir}, &cardOut); err != nil {
		t.Fatalf("StatusCard failed: %v", err)
	}
	if !strings.Contains(cardOut.String(), "by platform-lead") {
		t.Fatalf("expected synced StatusCard to preserve locked_by from Cloud Hub YAML, got:\n%s", cardOut.String())
	}

	// 2. Verify PreToolUse holds an Edit to DB_MAX_CONNS completely offline (<7 ms) using cached hub-locks.json!
	t.Setenv("CUB_SERVER", "http://127.0.0.1:1") // prove PreToolUse never touches network
	payload, _ := json.Marshal(map[string]any{
		"session_id":      "agent-2-sess",
		"cwd":             agent2Dir,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"tool_input": map[string]any{
			"file_path":  cfgPath,
			"old_string": "DB_MAX_CONNS: 50",
			"new_string": "DB_MAX_CONNS: 80",
		},
	})
	var hookOut bytes.Buffer
	journal.Hook(bytes.NewReader(payload), &hookOut)
	got := hookOut.String()
	if !strings.Contains(got, `"deny"`) || !strings.Contains(got, "RDS connection ceiling (locked by agent-1)") {
		t.Fatalf("expected PreToolUse to hold DB_MAX_CONNS with Cloud Hub lock reason, got:\n%s", got)
	}
}
