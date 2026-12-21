package hub

import (
	"bytes"
	"strings"
	"testing"
)

func TestRequireApprovalHelpNamesAgentAndPreviewWithoutAHub(t *testing.T) {
	t.Setenv("CUB_CONFIG", "")
	t.Setenv("CUB_CONTEXT", "")
	var out bytes.Buffer
	_ = captureStdout(&out, func() error {
		return Plugin([]string{"require-approval", "--help"})
	})
	for _, required := range []string{"--agent NAME", "--try NAME", "--dir DIR", "--dry-run"} {
		if !strings.Contains(out.String(), required) {
			t.Errorf("require-approval help is missing %s", required)
		}
	}
}
