package promote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A value the person's file for an environment sets is that copy's own,
// whatever it equals. Set to what the copy already holds, such as the
// pattern's LOG_LEVEL=info, the function changes nothing and so protected
// nothing, and the adopt order then gave production the base's debug. Each
// value is protected by name as well, which changes no value.
func TestAnOwnValueEqualToWhatTheCopyHoldsIsKept(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	cub := filepath.Join(dir, "cub")
	if err := os.WriteFile(cub, []byte("#!/bin/sh\necho \"$*\" >> "+calls+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := cubclient.Client{Cub: cub, Config: dir, Context: "test"}
	if err := keepOwn(c, "a-live", map[string]string{"LOG_LEVEL": "info"}, "a's live, from .env.production"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(calls)
	if want := "unit set-protection app --space a-live --protect NoSchema:app:LOG_LEVEL"; !strings.Contains(string(b), want) {
		t.Errorf("cub was run with:\n%s\nwithout %q", b, want)
	}
}

// The same for a value .env holds too: .env.production saying GREETING=Welcome
// beside .env saying the same is production's own, so production has it from
// the start and not only once the person approves the adopt order. So for
// .env.staging, and a Terraform folder's var files, which take the same path.
func TestAnOwnFilesValueEqualToTheBaseIsTheCopysOwn(t *testing.T) {
	base := map[string]string{"GREETING": "Welcome to Lumen", "LOG_LEVEL": "info", "PORT": "8080"}
	own := map[string]ownFile{
		"live":    {File: ".env.production", Values: map[string]string{"GREETING": "Welcome to Lumen", "LOG_LEVEL": "info", "API_TOKEN": "abc"}},
		"staging": {File: "staging.tfvars", Values: map[string]string{"PORT": "8080"}},
	}
	got, secrets := copiesOwn(base, own)
	if got["live"]["GREETING"] != "Welcome to Lumen" || got["live"]["LOG_LEVEL"] != "info" || got["staging"]["PORT"] != "8080" {
		t.Errorf("own values: %v", got)
	}
	if _, ok := got["live"]["API_TOKEN"]; ok || len(secrets) != 1 {
		t.Errorf("a secret's value went in: %v, %v", got, secrets)
	}
}

func TestPreviewBulkBaselineProtectsEveryNamedValue(t *testing.T) {
	dir := t.TempDir()
	cub := filepath.Join(dir, "cub")
	calls := filepath.Join(dir, "calls")
	t.Setenv("PREVIEW_TEST_CALLS", calls)
	if err := os.WriteFile(cub, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$PREVIEW_TEST_CALLS\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"LOG_LEVEL": "info", "GREETING": "Tea, then \"coffee\""}
	if err := keepPreviewValues(cubclient.Client{Cub: cub, Config: dir, Context: "owner"}, "shop-live", values, "From production's file"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	param := ""
	for i, arg := range lines {
		if arg == "set-attributes" && i+1 < len(lines) {
			param = lines[i+1]
		}
	}
	var attrs []map[string]string
	if err := json.Unmarshal([]byte(param), &attrs); err != nil {
		t.Fatal(err)
	}
	if len(attrs) != len(values) {
		t.Fatalf("attributes: %v", attrs)
	}
	for _, attr := range attrs {
		key := attr["Path"]
		expected, exists := values[key]
		if !exists || attr["Value"] != expected || attr["DataType"] != "string" || !strings.Contains(string(raw), "--protect\nNoSchema:app:"+key+"\n") {
			t.Fatalf("missing value or protection for %q", key)
		}
		delete(values, key)
	}
	if len(values) != 0 || !strings.Contains(string(raw), "--change-desc\nFrom production's file\n") {
		t.Fatalf("incomplete baseline: %s", raw)
	}
}

func TestPreviewRefusesToAllowAnExistingOpenWorkflow(t *testing.T) {
	dir := t.TempDir()
	cub := filepath.Join(dir, "cub")
	marker := filepath.Join(dir, "allowed")
	t.Setenv("PREVIEW_TEST_ALLOWED", marker)
	script := `#!/bin/sh
case "$*" in
 *"changeworkflow create"*"shop-try-preview"*) exit 1;;
 *"component update"*) touch "$PREVIEW_TEST_ALLOWED";;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := preparePreviewWays(cubclient.Client{Cub: cub, Config: dir, Context: "owner"}, "shop"); err == nil {
		t.Fatal("accepted existing workflow")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("changed the component after a refused workflow")
	}
}

func TestFirstPreviewNeedsAnIdentifiedOwnerBeforeCreatingEitherApproval(t *testing.T) {
	dir := t.TempDir()
	cub, calls := filepath.Join(dir, "cub"), filepath.Join(dir, "calls")
	t.Setenv("PREVIEW_TEST_CALLS", calls)
	script := `#!/bin/sh
echo "$*" >> "$PREVIEW_TEST_CALLS"
case "$*" in
  *"api GET me"*) echo '{}';;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	err := createPreviewApproval(cubclient.Client{Cub: cub, Config: dir, Context: "owner"}, "shop-live", "shop-file-proposals", "shop-file-review")
	if err == nil || !strings.Contains(err.Error(), "identify the owner") {
		t.Fatalf("missing owner: %v", err)
	}
	data, err := os.ReadFile(calls)
	if err != nil || strings.Contains(string(data), "changeworkflow create") {
		t.Fatalf("created policy with unknown owner: %s (%v)", data, err)
	}
}
