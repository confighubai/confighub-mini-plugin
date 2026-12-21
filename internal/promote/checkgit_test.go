package promote

import (
	"os"
	"path/filepath"
	"testing"
)

// The status names who approved a copy's values, as CHANGES.md records it.
func TestApprovalsIn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "CHANGES.md")
	text := "| Space | Resource | Value | Now | Why | Who, when | Protected |\n|---|---|---|---|---|---|---|\n" +
		"| api-base | Deployment/api | `spec.replicas` | `6` | Six, to be safe | bot, 2026-10-25 | yes |\n" +
		"| api-live | Deployment/api | `spec.replicas` | `4` | Four for Friday's sale (approved by dana: Checked: four is right) | bot, 2026-10-25 | yes |\n"
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	got := approvalsIn(p)
	if got["api-live"] != "approved by dana: Checked: four is right" || got["api-base"] != "" {
		t.Errorf("approvals: %q", got)
	}
}
