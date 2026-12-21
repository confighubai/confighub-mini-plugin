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

// The request names the new password, and the agent's answer names both. The
// record must say the value changed and keep neither, anywhere.
func TestCredentialInWords(t *testing.T) {
	cfg, proj := t.TempDir(), t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	secret := filepath.Join(proj, "secret.yaml")
	before := "apiVersion: v1\nkind: Secret\nmetadata: {name: db}\nstringData:\n  DB_PASSWORD: old-pass-2025\n"
	after := strings.Replace(before, "old-pass-2025", "Shop-New-Pass-2026", 1)
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "c1", proj
		b, _ := json.Marshal(ev)
		Hook(bytes.NewReader(b), io.Discard)
	}
	_ = os.WriteFile(secret, []byte(before), 0o644)
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Rotate the database password in secret.yaml to Shop-New-Pass-2026."})
	_ = os.WriteFile(secret, []byte(after), 0o644)
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": secret, "old_string": "old-pass-2025", "new_string": "Shop-New-Pass-2026"}})
	send(map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Changed DB_PASSWORD from `old-pass-2025` to `Shop-New-Pass-2026`."})

	var out bytes.Buffer
	_ = Changes([]string{"--dir", proj}, &out)
	if !strings.Contains(out.String(), "looks like a credential") {
		t.Errorf("the change is not shown:\n%s", out.String())
	}
	_ = filepath.Walk(cfg, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			b, _ := os.ReadFile(p)
			for _, pw := range []string{"Shop-New-Pass-2026", "old-pass-2025"} {
				if bytes.Contains(b, []byte(pw)) {
					t.Errorf("%s holds %s", p, pw)
				}
			}
		}
		return nil
	})
}
