package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONCParsingAndHookLockProtection(t *testing.T) {
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CUB_MINI_TIPS", "0")
	project := t.TempDir()

	wrangler := `{
  // Cloudflare Worker config with comments, URLs, and trailing commas
  "name": "edge-api",
  /* Block comment before vars */
  "vars": {
    "API_BASE": "https://api.example.com/v1", // keep URL intact
    "RATE_LIMIT": "600",
  },
}
`
	wranglerPath := filepath.Join(project, "wrangler.jsonc")
	if err := os.WriteFile(wranglerPath, []byte(wrangler), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := Kind(wranglerPath, []byte(wrangler)); got != "JSON" {
		t.Fatalf("Kind(wrangler.jsonc) = %q, want JSON", got)
	}
	vals, ok := Flat(wranglerPath, []byte(wrangler))
	if !ok {
		t.Fatal("Flat(wrangler.jsonc) failed")
	}
	if vals["vars.API_BASE"] != "https://api.example.com/v1" {
		t.Fatalf("stripJSONC corrupted URL in string: got %q", vals["vars.API_BASE"])
	}
	if vals["vars.RATE_LIMIT"] != "600" {
		t.Fatalf("expected vars.RATE_LIMIT=600, got %+v", vals)
	}

	// Lock RATE_LIMIT and test Claude Code PreToolUse Edit across all 6 config formats.
	if err := FieldLocks([]string{"RATE_LIMIT", "--reason", "Launch surge", "--dir", project, "--card=false"}, io.Discard); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		body      string
		oldStr    string
		newStr    string
	}{
		{"config.yaml", "RATE_LIMIT: 600\n", "RATE_LIMIT: 600", "RATE_LIMIT: 100"},
		{".env", "RATE_LIMIT=600\n", "RATE_LIMIT=600", "RATE_LIMIT=100"},
		{"docker-compose.yml", "services:\n  api:\n    environment:\n      RATE_LIMIT: \"600\"\n", "RATE_LIMIT: \"600\"", "RATE_LIMIT: \"100\""},
		{"pyproject.toml", "[tool.app]\nRATE_LIMIT = 600\n", "RATE_LIMIT = 600", "RATE_LIMIT = 100"},
		{"values.yaml", "env:\n  RATE_LIMIT: 600\n", "RATE_LIMIT: 600", "RATE_LIMIT: 100"},
		{"wrangler.jsonc", wrangler, `"RATE_LIMIT": "600"`, `"RATE_LIMIT": "100"`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(project, tc.name)
			if err := os.WriteFile(p, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			payload, _ := json.Marshal(map[string]any{
				"session_id":      "jsonc-test",
				"cwd":             project,
				"hook_event_name": "PreToolUse",
				"tool_name":       "Edit",
				"tool_use_id":     "tu-" + tc.name,
				"tool_input": map[string]any{
					"file_path":  p,
					"old_string": tc.oldStr,
					"new_string": tc.newStr,
				},
			})
			var reply bytes.Buffer
			Hook(bytes.NewReader(payload), &reply)
			out := reply.String()
			if !strings.Contains(out, `"permissionDecision":"deny"`) && !strings.Contains(out, `"permissionDecision": "deny"`) {
				t.Fatalf("%s locked RATE_LIMIT edit was not denied:\n%s", tc.name, out)
			}
			if !strings.Contains(out, "Launch surge") {
				t.Fatalf("%s denial omitted lock reason:\n%s", tc.name, out)
			}
		})
	}
}
