package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A Unit failing a validating Trigger is not written to the service's files.
func TestPullKeepsOutAValueThatBreaksARule(t *testing.T) {
	dir, config := t.TempDir(), t.TempDir()
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
case "$*" in
  *"unit list"*) echo '[{"Unit":{"Slug":"app","ToolchainType":"AppConfig/Env","HeadRevisionNum":5,"ValidationErrors":{"pattern-web/replicas-limit/vet-cel":true}}}]' ;;
  *"unit data"*) echo 'REPLICAS=50' ;;
  *) echo '[]' ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", config)
	t.Setenv("CUB_CONTEXT", "hub")
	err := Pull(cub, []string{"notes", "--variant", "live", "--dir", dir})
	if err == nil || !strings.Contains(err.Error(), "pattern-web/replicas-limit") || !strings.Contains(err.Error(), "nothing was written") {
		t.Errorf("want a refusal naming the rule, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "app.env")); err == nil {
		t.Error("the value reached the service's files")
	}
}

func TestPreviewWaitsForTheCurrentResultsOfEveryUnit(t *testing.T) {
	const passed = `"HeadRevisionNum":3,"ValidationPassed":{"pattern-web/no-secret-values/vet-cel":true}`
	for _, test := range []struct {
		name, units, failed string
		onlyOwn             bool
		polls               int
	}{
		{"passed", `[{"Unit":{"Slug":"app",` + passed + `}}]`, "", true, 1},
		{"other selector", `[{"Unit":{"Slug":"app",` + passed + `}}]`, "", false, 5},
		{"another unit pending", `[{"Unit":{"Slug":"app",` + passed + `}},{"Unit":{"Slug":"second",` + passed + `,"ValidationErrors":{"awaiting/triggers":true}}}]`, "awaiting/triggers", true, 1},
		{"another unit failed", `[{"Unit":{"Slug":"app",` + passed + `}},{"Unit":{"Slug":"second","ValidationErrors":{"custom/check":true}}}]`, "custom/check", true, 1},
		{"no result yet", `[{"Unit":{"Slug":"app","HeadRevisionNum":3}}]`, "", true, 5},
	} {
		t.Run(test.name, func(t *testing.T) {
			cub, log := fake(t, "cub", map[string]string{"unit list": test.units})
			c := cubclient.Client{Cub: cub, Config: t.TempDir(), Context: "test"}
			_, broken := waitForRules(c, "board-base", test.onlyOwn)
			lines, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(string(lines), "unit list"); got != test.polls || strings.Join(broken, ",") != test.failed {
				t.Fatalf("%d reads and failures %v; want %d and %q", got, broken, test.polls, test.failed)
			}
		})
	}
}

func TestPolicyRemediationHintCoversIntentionalOverrides(t *testing.T) {
	for _, want := range []string{"replicas=1", "policy-exception annotation", "--change-desc"} {
		if !strings.Contains(policyRemediationHint, want) {
			t.Errorf("policyRemediationHint missing %q: %q", want, policyRemediationHint)
		}
	}
}
