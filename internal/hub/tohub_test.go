package hub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// The record goes to the hub the person's cub is signed in to: the current
// context of their configuration, or the one named. With none, it says how to
// get one, for an organization's ConfigHub and for a hub of one's own.
func TestTheRecordGoesToTheHubCubIsSignedInTo(t *testing.T) {
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
case "$*" in
  "--context acme context get -o json") echo '{"name":"acme","coordinate":{"serverURL":"https://hub.confighub.com"}}' ;;
  "--context "*) echo "no such context" >&2; exit 1 ;;
  "context get -o json") [ -f "$CUB_CONFIG/signed-in" ] || { echo "no context" >&2; exit 1; }; echo '{"name":"team","coordinate":{"serverURL":"https://hub.example.com"}}' ;;
esac
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	config := t.TempDir()
	t.Setenv("CUB_CONTEXT", "someone-elses")
	if _, _, err := hubForRecord(cub, config, ""); err == nil || !strings.Contains(err.Error(), "cub auth login") || !strings.Contains(err.Error(), "cub server local up") {
		t.Errorf("with no sign-in, want how to get one, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(config, "signed-in"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if name, server, err := hubForRecord(cub, config, ""); err != nil || name != "team" || server != "https://hub.example.com" {
		t.Errorf("the current context: got %q %q %v", name, server, err)
	}
	if name, server, err := hubForRecord(cub, config, "acme"); err != nil || name != "acme" || server != "https://hub.confighub.com" {
		t.Errorf("a named context: got %q %q %v", name, server, err)
	}
	if _, _, err := hubForRecord(cub, config, "nope"); err == nil || !strings.Contains(err.Error(), `no context "nope"`) {
		t.Errorf("an unknown context: got %v", err)
	}
}

// An MCP call that changed something goes to the hub as an ordinary Unit's
// revision, with the request as its reason, once. A read stays behind.
func TestMCPCallsGoToTheHubAsOrdinaryRevisions(t *testing.T) {
	repo, log := filepath.Join(t.TempDir(), "shop"), filepath.Join(t.TempDir(), "cub.log")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	cub := filepath.Join(t.TempDir(), "cub")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$*\" in\n  \"unit get \"*) [ -f " + log + ".made ] ;;\n  \"unit create \"*) touch " + log + ".made ;;\nesac\n"
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "s1", repo
		b, _ := json.Marshal(ev)
		journal.Hook(bytes.NewReader(b), io.Discard)
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "the customer was charged twice"})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "mcp__payments__list_charges", "tool_input": map[string]any{}})
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "mcp__payments__refund_charge", "tool_input": map[string]any{"charge": "ch_1"}})
	if err := mcpToHub(cub, repo, "team", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("cub was run without --yes")
	}
	for range 2 {
		if err := mcpToHub(cub, repo, "team", true); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if n := strings.Count(got, "unit create --space shop-mcp-calls payments"); n != 1 {
		t.Errorf("want one Unit made, got %d in:\n%s", n, got)
	}
	if !strings.Contains(got, "--toolchain AppConfig/Text --change-desc the customer was charged twice") {
		t.Errorf("no request as the reason in:\n%s", got)
	}
	if !strings.Contains(got, "(agent session s1, ") {
		t.Errorf("no session in the reason:\n%s", got)
	}
	if strings.Contains(got, "unit update") {
		t.Errorf("copied twice:\n%s", got)
	}
}

func TestFieldLocksGoToTheHubIdempotently(t *testing.T) {
	repo, log := filepath.Join(t.TempDir(), "shop"), filepath.Join(t.TempDir(), "cub.log")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", repo)
	cub := filepath.Join(t.TempDir(), "cub")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$*\" in\n  \"unit get \"*) [ -f " + log + ".made ] ;;\n  \"unit create \"*) touch " + log + ".made ;;\nesac\n"
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := journal.FieldLocks([]string{"STRIPE_MODE", "--reason", "Keep test mode", "--dir", repo, "--card=false"}, io.Discard); err != nil {
		t.Fatal(err)
	}

	// Dry run must never invoke cub.
	if err := locksToHub(cub, repo, "team", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("cub was run on dry-run locksToHub")
	}

	// Two consecutive --yes runs with unchanged locks must create once and not update.
	for range 2 {
		if err := locksToHub(cub, repo, "team", true); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if n := strings.Count(got, "unit create --space shop-locks field-locks"); n != 1 {
		t.Errorf("want 1 unit create for field-locks, got %d in:\n%s", n, got)
	}
	if !strings.Contains(got, "STRIPE_MODE (Keep test mode)") {
		t.Errorf("lock key and reason missing from change-desc:\n%s", got)
	}
	if strings.Contains(got, "unit update") {
		t.Errorf("unchanged locks should be idempotent, got update in:\n%s", got)
	}

	// Adding a second lock must write a new revision cleanly.
	if err := journal.FieldLocks([]string{"RATE_LIMIT", "--reason", "Launch surge", "--dir", repo, "--card=false"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := locksToHub(cub, repo, "team", true); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	got = string(data)
	if n := strings.Count(got, "unit update --space shop-locks field-locks"); n != 1 {
		t.Errorf("want 1 unit update after adding lock, got %d in:\n%s", n, got)
	}
	if !strings.Contains(got, "RATE_LIMIT (Launch surge)") {
		t.Errorf("second lock missing from update change-desc:\n%s", got)
	}

	// Verify server-side unit guard materialization (--apply-guards) with read-back.
	guardCub := filepath.Join(t.TempDir(), "cub-guard")
	guardScript := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  "unit set-guard "*)
    exit 0
    ;;
  "unit get app --space shop-live -o json")
    echo '{"Unit":{"ToolchainType":"AppConfig/Env","PathAnnotations":[{"Resource":{"ResourceType":"NoSchema","ResourceName":"NoName","ResourceNameWithoutScope":"NoName"},"PathAnnotationMap":{"RATE_LIMIT":{"Guard":{"Hold":"Launch-surge"}},"STRIPE_MODE":{"Guard":{"Hold":"Keep-test-mode"}}}}]}}'
    exit 0
    ;;
esac
exit 0
`
	if err := os.WriteFile(guardCub, []byte(guardScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := applyLockGuards(guardCub, repo, "shop-live", "app", "", false); err != nil {
		t.Fatal(err)
	}
	if err := applyLockGuards(guardCub, repo, "shop-live", "app", "", true); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	got = string(data)
	if !strings.Contains(got, "unit set-guard app --space shop-live --guard NoSchema:NoName:RATE_LIMIT=Hold=Launch-surge --change-desc Promote local field lock for RATE_LIMIT: Launch surge") {
		t.Errorf("missing valid RATE_LIMIT unit set-guard call:\n%s", got)
	}
	if !strings.Contains(got, "unit set-guard app --space shop-live --guard NoSchema:NoName:STRIPE_MODE=Hold=Keep-test-mode --change-desc Promote local field lock for STRIPE_MODE: Keep test mode") {
		t.Errorf("missing valid STRIPE_MODE unit set-guard call:\n%s", got)
	}
	if !strings.Contains(got, "unit get app --space shop-live -o json") {
		t.Errorf("missing read-back verification call:\n%s", got)
	}
}

func TestApplyLockGuardsRequiresExplicitDestinationAndVerifiesReadBack(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "shop")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUB_CONFIG", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", repo)

	if err := journal.FieldLocks([]string{"RATE_LIMIT", "--reason", "Launch surge", "--dir", repo, "--card=false"}, io.Discard); err != nil {
		t.Fatal(err)
	}

	// Never infer <project>-live or default unit when --guard-space or --guard-unit is missing.
	if err := applyLockGuards("/nonexistent/cub", repo, "", "app", "", false); err == nil || !strings.Contains(err.Error(), "explicit --guard-space") {
		t.Fatalf("expected error for missing --guard-space, got %v", err)
	}
	if err := applyLockGuards("/nonexistent/cub", repo, "shop-staging", "", "", false); err == nil || !strings.Contains(err.Error(), "explicit --guard-space") {
		t.Fatalf("expected error for missing --guard-unit, got %v", err)
	}
	if err := toHub([]string{"--dir", repo, "--apply-guards"}); err == nil || !strings.Contains(err.Error(), "explicit --guard-space") {
		t.Fatalf("expected toHub to reject --apply-guards without explicit destination, got %v", err)
	}

	// Explicit --guard-resource formats RESOURCE_TYPE:RESOURCE_NAME:PATH=KEY=VALUE.
	expr, rt, rn, gk, gv, err := buildGuardSpec("apps/v1/Deployment:default/api", "web", "spec.replicas", "Peak traffic (2x)")
	if err != nil {
		t.Fatalf("buildGuardSpec: %v", err)
	}
	if expr != "apps/v1/Deployment:default/api:spec.replicas=Hold=Peak-traffic-2x" || rt != "apps/v1/Deployment" || rn != "default/api" || gk != "Hold" || gv != "Peak-traffic-2x" {
		t.Fatalf("unexpected buildGuardSpec output: expr=%q rt=%q rn=%q gk=%q gv=%q", expr, rt, rn, gk, gv)
	}

	// Read-back verification must fail when the Hub does not return the guard.
	emptyReadbackCub := filepath.Join(t.TempDir(), "cub-empty-readback")
	if err := os.WriteFile(emptyReadbackCub, []byte("#!/bin/sh\ncase \"$*\" in\n  \"unit set-guard \"*) exit 0 ;;\n  \"unit get \"*) echo '{\"Unit\":{\"PathAnnotations\":[]}}' ;;\nesac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := applyLockGuards(emptyReadbackCub, repo, "shop-staging", "app", "", true); err == nil || !strings.Contains(err.Error(), "read-back verification did not find guard") {
		t.Fatalf("expected read-back verification error, got %v", err)
	}

	// Multi-resource toolchain (Kubernetes/YAML) must require explicit --guard-resource.
	k8sCub := filepath.Join(t.TempDir(), "cub-k8s")
	if err := os.WriteFile(k8sCub, []byte("#!/bin/sh\necho '{\"Unit\":{\"ToolchainType\":\"Kubernetes/YAML\"}}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := applyLockGuards(k8sCub, repo, "shop-staging", "web", "", false); err == nil || !strings.Contains(err.Error(), "--guard-resource") {
		t.Fatalf("expected Kubernetes/YAML unit without --guard-resource to fail closed, got %v", err)
	}

	// Permission denial (HTTP 403) is surfaced distinctly.
	deniedCub := filepath.Join(t.TempDir(), "cub-denied")
	if err := os.WriteFile(deniedCub, []byte("#!/bin/sh\ncase \"$*\" in\n  \"unit get \"*) echo '{\"Unit\":{\"ToolchainType\":\"AppConfig/Env\"}}'; exit 0 ;;\n  *) echo 'HTTP 403 Forbidden: insufficient permissions' >&2; exit 1 ;;\nesac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := applyLockGuards(deniedCub, repo, "shop-staging", "app", "", true); err == nil || !strings.Contains(err.Error(), "permission denied applying guard") {
		t.Fatalf("expected permission denied error, got %v", err)
	}
}

func TestAppConfigYAMLToMLJSONCPromoteToHub(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "phoneline")
	if err := os.MkdirAll(filepath.Join(repo, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := t.TempDir()
	t.Setenv("CUB_CONFIG", cfg)
	t.Setenv("CUB_CONTEXT", "team")
	t.Setenv("CLAUDE_PROJECT_DIR", repo)

	yamlPath := filepath.Join(repo, "config", "phoneline.yaml")
	tomlPath := filepath.Join(repo, "pyproject.toml")
	jsoncPath := filepath.Join(repo, "wrangler.jsonc")

	yamlBefore := "configHub:\n  configName: phoneline\n  configSchema: Phoneline\nforwarding:\n  ringSeconds: 20\n"
	yamlAfter := "configHub:\n  configName: phoneline\n  configSchema: Phoneline\nforwarding:\n  ringSeconds: 30\n"
	tomlBefore := "[database]\nmax_conns = 50\n"
	tomlAfter := "[database]\nmax_conns = 80\n"
	jsoncBefore := "{\n  // worker settings\n  \"vars\": {\n    \"RATE_LIMIT\": \"600\",\n  },\n}\n"
	jsoncAfter := "{\n  // worker settings\n  \"vars\": {\n    \"RATE_LIMIT\": \"100\",\n  },\n}\n"

	for _, f := range []struct{ p, c string }{
		{yamlPath, yamlBefore},
		{tomlPath, tomlBefore},
		{jsoncPath, jsoncBefore},
	} {
		if err := os.WriteFile(f.p, []byte(f.c), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	send := func(ev map[string]any) {
		ev["session_id"], ev["cwd"] = "s1", repo
		b, _ := json.Marshal(ev)
		journal.Hook(bytes.NewReader(b), io.Discard)
	}
	send(map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "Tune phoneline, database pool, and worker rate limit"})
	if err := os.WriteFile(yamlPath, []byte(yamlAfter), 0o600); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": yamlPath, "old_string": "ringSeconds: 20", "new_string": "ringSeconds: 30"}})
	if err := os.WriteFile(tomlPath, []byte(tomlAfter), 0o600); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": tomlPath, "old_string": "max_conns = 50", "new_string": "max_conns = 80"}})
	if err := os.WriteFile(jsoncPath, []byte(jsoncAfter), 0o600); err != nil {
		t.Fatal(err)
	}
	send(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": jsoncPath, "old_string": `"RATE_LIMIT": "600"`, "new_string": `"RATE_LIMIT": "100"`}})

	logFile := filepath.Join(t.TempDir(), "cub.log")
	cub := filepath.Join(t.TempDir(), "cub")
	script := `#!/bin/sh
echo "$*" >> ` + logFile + `
case "$*" in
  *"space get "*)
    exit 1
    ;;
  *"space list --where Slug = 'phoneline-config-phoneline-base'"*)
    echo '[{"Space":{"Slug":"phoneline-config-phoneline-base","SpaceID":"s1","ComponentID":"c1"}}]'
    ;;
  *"space list --where ComponentID = 'c1'"*)
    echo '[{"Space":{"Slug":"phoneline-config-phoneline-base","SpaceID":"s1","ComponentID":"c1"}},{"Space":{"Slug":"phoneline-config-phoneline-local","SpaceID":"s2","ComponentID":"c1","Labels":{"Variant":"local"},"Annotations":{"UpstreamSpaceID":"s1"}}}]'
    ;;
  *"unit list --space phoneline-config-phoneline-local"*)
    echo '[{"Unit":{"Slug":"phoneline","ToolchainType":"AppConfig/YAML"}}]'
    ;;
  *"space list --where Slug = 'phoneline-pyproject-base'"*)
    echo '[{"Space":{"Slug":"phoneline-pyproject-base","SpaceID":"s3","ComponentID":"c2"}}]'
    ;;
  *"space list --where ComponentID = 'c2'"*)
    echo '[{"Space":{"Slug":"phoneline-pyproject-base","SpaceID":"s3","ComponentID":"c2"}},{"Space":{"Slug":"phoneline-pyproject-local","SpaceID":"s4","ComponentID":"c2","Labels":{"Variant":"local"},"Annotations":{"UpstreamSpaceID":"s3"}}}]'
    ;;
  *"unit list --space phoneline-pyproject-local"*)
    echo '[{"Unit":{"Slug":"pyproject","ToolchainType":"AppConfig/TOML"}}]'
    ;;
  *"space list --where Slug = 'phoneline-wrangler-base'"*)
    echo '[{"Space":{"Slug":"phoneline-wrangler-base","SpaceID":"s5","ComponentID":"c3"}}]'
    ;;
  *"space list --where ComponentID = 'c3'"*)
    echo '[{"Space":{"Slug":"phoneline-wrangler-base","SpaceID":"s5","ComponentID":"c3"}},{"Space":{"Slug":"phoneline-wrangler-local","SpaceID":"s6","ComponentID":"c3","Labels":{"Variant":"local"},"Annotations":{"UpstreamSpaceID":"s5"}}}]'
    ;;
  *"unit list --space phoneline-wrangler-local"*)
    echo '[{"Unit":{"Slug":"wrangler","ToolchainType":"AppConfig/JSON"}}]'
    ;;
  *"--dry-run -o mutations"*)
    echo "Resource: Phoneline/phoneline"
    ;;
  *"-o json"*)
    echo '[]'
    ;;
esac
exit 0
`
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := copyRecord(cub, []string{"--from-record", "--dir", repo}); err != nil {
		t.Fatalf("copyRecord: %v", err)
	}
	gotBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	for _, want := range []string{
		"phoneline.yaml --component phoneline-config-phoneline --variant base",
		"--toolchain AppConfig/YAML --protect",
		"-- set-int-path Phoneline forwarding.ringSeconds 30",
		"pyproject.toml --component phoneline-pyproject --variant base",
		"--toolchain AppConfig/TOML --protect",
		"-- set-int-path NoSchema database.max_conns 80",
		"wrangler.json --component phoneline-wrangler --variant base",
		"--toolchain AppConfig/JSON --protect",
		"-- set-string-path NoSchema vars.RATE_LIMIT 100",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing expected cub invocation %q in:\n%s", want, got)
		}
	}
	// JSON has no comments, so set-path-comment must not be invoked for AppConfig/JSON.
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "AppConfig/JSON") && strings.Contains(line, "set-path-comment") {
			t.Errorf("unexpected set-path-comment on AppConfig/JSON: %s", line)
		}
	}
}

func TestResolveGuardResourceReadsAppConfigMetadata(t *testing.T) {
	yamlData := base64.StdEncoding.EncodeToString([]byte("configHub:\n  configName: phoneline\n  configSchema: Phoneline\nforwarding:\n  ringSeconds: 20\n"))
	cub := filepath.Join(t.TempDir(), "cub-schema")
	script := "#!/bin/sh\necho '{\"Unit\":{\"ToolchainType\":\"AppConfig/YAML\",\"Data\":\"" + yamlData + "\"}}'\n"
	if err := os.WriteFile(cub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := resolveGuardResource(cub, "phoneline-prod", "phoneline", "", true)
	if err != nil {
		t.Fatalf("resolveGuardResource: %v", err)
	}
	if got != "Phoneline:phoneline" {
		t.Errorf("resolveGuardResource = %q, want Phoneline:phoneline", got)
	}

	// When cub unit get omits Data, resolveGuardResource falls back to cub unit data.
	cubFallback := filepath.Join(t.TempDir(), "cub-data-fallback")
	fallbackScript := `#!/bin/sh
case "$*" in
  "unit get "*) echo '{"Unit":{"ToolchainType":"AppConfig/TOML"}}' ;;
  "unit data "*) printf '[tool.worker]\nmax_retries = 5\n\n[configHub]\nconfigName = "pyproject"\n' ;;
esac
`
	if err := os.WriteFile(cubFallback, []byte(fallbackScript), 0o755); err != nil {
		t.Fatal(err)
	}
	gotToml, err := resolveGuardResource(cubFallback, "shop-pyproject-local", "pyproject", "", true)
	if err != nil {
		t.Fatalf("resolveGuardResource(fallback): %v", err)
	}
	if gotToml != "NoSchema:pyproject" {
		t.Errorf("resolveGuardResource(fallback) = %q, want NoSchema:pyproject", gotToml)
	}
}
