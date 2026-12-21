package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func TestAdoptTargetDir(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"/tmp/myapp", "--name", "myapp"}, "/tmp/myapp"},
		{[]string{"--name", "myapp", "/tmp/myapp"}, "/tmp/myapp"},
		{[]string{"--name=myapp", "--approve", "/tmp/other"}, "/tmp/other"},
		{[]string{"--", "/tmp/dash"}, "/tmp/dash"},
	}
	for _, tc := range cases {
		if got := adoptTargetDir(tc.args); got != tc.want {
			t.Errorf("adoptTargetDir(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestCarryLocalRecordAfterAdoptSkipsDryRunAndEmptyHistory(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CUB_MINI_CHANGES_DIR", filepath.Join(tmp, "changes"))
	t.Setenv("CUB_CONFIG", filepath.Join(tmp, "cfg"))
	t.Setenv("CUB_CONTEXT", "local")

	called := false
	prev := copyRecordForAdopt
	copyRecordForAdopt = func(cub string, args []string) error {
		called = true
		return nil
	}
	t.Cleanup(func() { copyRecordForAdopt = prev })

	var out bytes.Buffer
	carryLocalRecordAfterAdopt("/usr/bin/cub", []string{tmp, "--dry-run"}, &out)
	if called || out.Len() != 0 {
		t.Fatalf("dry-run should not carry or print; called=%v out=%q", called, out.String())
	}

	carryLocalRecordAfterAdopt("/usr/bin/cub", []string{tmp}, &out)
	if called || out.Len() != 0 {
		t.Fatalf("empty history should not carry or print; called=%v out=%q", called, out.String())
	}
}

func TestCarryLocalRecordAfterAdoptCarriesUncopiedHistory(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "checkout-api")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(repo, ".env")
	if err := os.WriteFile(envPath, []byte("RATE_LIMIT=100\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	changesDir := filepath.Join(tmp, "changes")
	t.Setenv("CUB_MINI_CHANGES_DIR", changesDir)
	t.Setenv("CUB_CONFIG", filepath.Join(tmp, "cfg"))
	t.Setenv("CUB_CONTEXT", "cloud-prod")

	sendHook := func(ev map[string]any) {
		ev["session_id"] = "s1"
		ev["cwd"] = repo
		b, _ := json.Marshal(ev)
		journal.Hook(bytes.NewReader(b), io.Discard)
	}
	sendHook(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Raise RATE_LIMIT to 600 for Friday flash sale"})
	sendHook(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": envPath}})
	if err := os.WriteFile(envPath, []byte("RATE_LIMIT=600\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sendHook(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": envPath}})

	var gotArgs []string
	prev := copyRecordForAdopt
	copyRecordForAdopt = func(cub string, args []string) error {
		gotArgs = append([]string(nil), args...)
		return nil
	}
	t.Cleanup(func() { copyRecordForAdopt = prev })

	wantDir := journal.Project(repo)
	var out bytes.Buffer
	carryLocalRecordAfterAdopt("/usr/bin/cub", []string{repo, "--name", "checkout-api"}, &out)
	if len(gotArgs) != 3 || gotArgs[0] != "--from-record" || gotArgs[1] != "--dir" || gotArgs[2] != wantDir {
		t.Fatalf("copyRecordForAdopt args = %v, want [--from-record --dir %s]", gotArgs, wantDir)
	}
	if !strings.Contains(out.String(), "Carried local agent change history into cloud-prod.") {
		t.Fatalf("unexpected output: %q", out.String())
	}
}
