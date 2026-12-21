package journal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func snapshotTree(t *testing.T, roots ...string) string {
	t.Helper()
	var lines []string
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			if d.IsDir() {
				lines = append(lines, "D:"+root+"/"+rel)
				return nil
			}
			data, _ := os.ReadFile(p)
			sum := sha256.Sum256(data)
			lines = append(lines, "F:"+root+"/"+rel+"="+hex.EncodeToString(sum[:]))
			return nil
		})
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func TestServeMCPReadOnlyToolsAndZeroSecretReads(t *testing.T) {
	cubCfg := t.TempDir()
	t.Setenv("CUB_CONFIG", cubCfg)
	t.Setenv("CUB_MINI_TIPS", "0")
	t.Setenv("KUBECONFIG", "/nonexistent")
	t.Setenv("STRIPE_TEST_KEY", "sk_" + "test_ENV_SECRET_MUST_NOT_LEAK")

	proj := t.TempDir()
	// Plant a decoy secret in .env.local that must NEVER be read or returned.
	_ = os.WriteFile(filepath.Join(proj, ".env.local"), []byte("SENTINEL_SECRET=must-never-be-read-999\n"), 0o600)
	_ = os.WriteFile(filepath.Join(proj, "vercel.json"), []byte(`{"framework":"nextjs"}`+"\n"), 0o600)
	cfgPath := filepath.Join(proj, "app-config.json")
	_ = os.WriteFile(cfgPath, []byte(`{"LATE_ORDER_HOURS":24}`+"\n"), 0o600)

	// Record one setting edit so config_why and config_changes return real history.
	for _, ev := range []map[string]any{
		{"session_id": "mcp-s1", "cwd": proj, "hook_event_name": "SessionStart"},
		{"session_id": "mcp-s1", "cwd": proj, "hook_event_name": "UserPromptSubmit", "prompt": "Raise LATE_ORDER_HOURS to 48 because Monday carrier scans lag."},
	} {
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	_ = os.WriteFile(cfgPath, []byte(`{"LATE_ORDER_HOURS":48}`+"\n"), 0o600)
	editEv, _ := json.Marshal(map[string]any{
		"session_id": "mcp-s1", "cwd": proj, "hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": cfgPath, "old_string": `"LATE_ORDER_HOURS":24`, "new_string": `"LATE_ORDER_HOURS":48`},
	})
	Hook(bytes.NewReader(editEv), io.Discard)

	// Add declarative connections.yaml with URL credentials, query token, webhook URL, and vault path.
	_ = os.MkdirAll(filepath.Join(proj, ".confighub"), 0o755)
	_ = os.WriteFile(filepath.Join(proj, ".confighub", "connections.yaml"), []byte(`app: support-desk
connections:
  stripe:
    environments:
      staging:
        mode: test
        env_var: STRIPE_TEST_KEY
        secret_ref: 1password://PrivateVault/StripeKey/credential
        api_base: https://u:secreturlpw@api.stripe.com/v1/private?tok=q_secret_777
        webhook_endpoint: https://hooks.example.com/whsec_webhook_secret_888
`), 0o600)

	// Enable the exact env vars that would trigger disk writes (tips/flows/backfill) if MCP weren't strictly read-only!
	t.Setenv("CUB_MINI_TIPS", "1")
	t.Setenv("CUB_MINI_EARLIER_SESSIONS", "1")
	beforeSnap := snapshotTree(t, cubCfg, proj)

	reqs := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "repo_fit_check", "arguments": map[string]any{"dir": proj}}},
		{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "config_why", "arguments": map[string]any{"dir": proj, "key": "LATE_ORDER_HOURS"}}},
		{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "config_changes", "arguments": map[string]any{"dir": proj, "limit": 5}}},
		{"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": map[string]any{"name": "preview_status", "arguments": map[string]any{"dir": proj}}},
		{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": "available_connections", "arguments": map[string]any{"dir": proj}}},
		{"jsonrpc": "2.0", "id": 8, "method": "tools/call", "params": map[string]any{"name": "delete_everything", "arguments": map[string]any{}}},
	}
	var in bytes.Buffer
	for _, r := range reqs {
		b, _ := json.Marshal(r)
		in.Write(b)
		in.WriteByte('\n')
	}

	var out bytes.Buffer
	err := ServeMCP(nil, &in, &out, MCPConfig{
		Version: "0.99.66-test",
		PreviewStatus: func(dir string) (bool, string, error) {
			return true, "preview running at http://127.0.0.1:49210", nil
		},
	})
	if err != nil {
		t.Fatalf("ServeMCP: %v", err)
	}

	// Prove strictly zero filesystem writes (no flow counters, no backfill files, no repo edits).
	afterSnap := snapshotTree(t, cubCfg, proj)
	if beforeSnap != afterSnap {
		t.Fatalf("ServeMCP modified the filesystem!\nBEFORE:\n%s\nAFTER:\n%s", beforeSnap, afterSnap)
	}

	rawAll := out.String()
	// Zero secrets, vault paths, URL creds/paths/queries, or webhook URLs may appear anywhere in MCP output.
	for _, secret := range []string{
		"SENTINEL_SECRET", "must-never-be-read-999", "ENV_SECRET_MUST_NOT_LEAK",
		"PrivateVault", "StripeKey", "secreturlpw", "q_secret_777", "whsec_webhook_secret_888", "hooks.example.com",
	} {
		if strings.Contains(rawAll, secret) {
			t.Fatalf("MCP output leaked sensitive data %q:\n%s", secret, rawAll)
		}
	}

	lines := strings.Split(strings.TrimSpace(rawAll), "\n")
	if len(lines) != 8 {
		t.Fatalf("got %d responses (expected 8, notification skipped), raw:\n%s", len(lines), rawAll)
	}

	// Verify tools/list exposes exactly the 5 read-only tools.
	var listResp struct {
		Result struct {
			Tools []mcpToolDef `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 5 {
		t.Fatalf("got %d tools, want 5", len(listResp.Result.Tools))
	}
	for _, tool := range listResp.Result.Tools {
		if !tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint {
			t.Fatalf("tool %q must be strictly read-only: %+v", tool.Name, tool.Annotations)
		}
	}

	decodeText := func(line string) string {
		var r struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil || len(r.Result.Content) == 0 {
			t.Fatalf("unexpected tool response %s (err=%v)", line, err)
		}
		return r.Result.Content[0].Text
	}

	// Spot-check each tool response.
	if txt := decodeText(lines[2]); !strings.Contains(txt, "vercel.json") || !strings.Contains(txt, `"secret_files_read": 0`) {
		t.Fatalf("repo_fit_check unexpected:\n%s", txt)
	}
	if txt := decodeText(lines[3]); !strings.Contains(txt, "LATE_ORDER_HOURS") || !strings.Contains(txt, "Monday carrier scans lag") {
		t.Fatalf("config_why unexpected:\n%s", txt)
	}
	if txt := decodeText(lines[4]); !strings.Contains(txt, "LATE_ORDER_HOURS") {
		t.Fatalf("config_changes unexpected:\n%s", txt)
	}
	if txt := decodeText(lines[5]); !strings.Contains(txt, "http://127.0.0.1:49210") {
		t.Fatalf("preview_status unexpected:\n%s", txt)
	}
	if txt := decodeText(lines[6]); !strings.Contains(txt, `"service": "stripe"`) || !strings.Contains(txt, `"secret_ref_kind": "1password"`) ||
		!strings.Contains(txt, `"api_base_origin": "https://api.stripe.com"`) || !strings.Contains(txt, `"has_webhook": true`) {
		t.Fatalf("available_connections unexpected:\n%s", txt)
	}
	if !strings.Contains(lines[7], "unknown tool") {
		t.Fatalf("expected invalid params error for unknown tool:\n%s", lines[7])
	}
}
