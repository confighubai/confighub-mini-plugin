package journal

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installMockCLI(t *testing.T, dir, name, script string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestDeclarativeConnections1PasswordAndVaultResolvers(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())

	binDir := t.TempDir()
	installMockCLI(t, binDir, "op", `if [ "$1" = "read" ]; then printf "sk_` + `test_1password_mock_987654"; exit 0; fi; exit 1`)
	installMockCLI(t, binDir, "vault", `if [ "$1" = "kv" ] && [ "$2" = "get" ] && [ "$3" = "-field=token" ]; then printf "vlt_test_vault_mock_123456"; exit 0; fi; exit 1`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	proj := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.MkdirAll(filepath.Join(proj, ".confighub"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `app: checkout-api
connections:
  stripe:
    environments:
      sandbox:
        mode: test
        env_var: STRIPE_API_KEY
        api_base: https://api.stripe.com
        secret_ref: 1password://DevVault/Stripe-Test/api_key
      prod:
        mode: live
        env_var: STRIPE_API_KEY
        secret_ref: host://fly/shop-prod/STRIPE_SECRET_KEY
  supabase:
    environments:
      sandbox:
        mode: test
        env_var: SUPABASE_SERVICE_TOKEN
        secret_ref: vault://secret/data/sandbox/supabase#token
`
	if err := os.WriteFile(filepath.Join(proj, ".confighub", "connections.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "app-config.json"), []byte(`{"BATCH_SIZE": "100"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := SandboxExec([]string{
		"--env", "sandbox",
		"--mode", "test",
		"--capture",
		"--reason", "Test op and vault injection",
		"--",
		"sh", "-c", `test "$STRIPE_API_KEY" = "sk_` + `test_1password_mock_987654" && test "$SUPABASE_SERVICE_TOKEN" = "vlt_test_vault_mock_123456" && test "$STRIPE_API_BASE" = "https://api.stripe.com" && printf '{"BATCH_SIZE": "200"}' > app-config.json`,
	}, &out)
	if err != nil {
		t.Fatalf("SandboxExec with connections.yaml failed: %v\n%s", err, out.String())
	}

	got := out.String()
	for _, want := range []string{
		"ConfigHub · Sandbox handoff · checkout-api",
		"stripe (test · 1password://DevVault/Stripe-Test/api_key)",
		"supabase (test · vault://secret/data/sandbox/supabase#token)",
		"BATCH_SIZE: 100 → 200",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in handoff card:\n%s", want, got)
		}
	}
	if strings.Contains(got, "sk_" + "test_1password_mock_987654") || strings.Contains(got, "vlt_test_vault_mock_123456") {
		t.Fatalf("resolved secret leaked into card output:\n%s", got)
	}
}

func TestDeclarativeConnectionBlocksLiveKeyFrom1Password(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())

	binDir := t.TempDir()
	installMockCLI(t, binDir, "op", `printf "sk_` + `live_accidentally_in_dev_vault_12345"`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	proj := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.MkdirAll(filepath.Join(proj, ".confighub"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `app: shop
connections:
  stripe:
    environments:
      sandbox:
        mode: test
        env_var: STRIPE_API_KEY
        secret_ref: 1password://DevVault/Misplaced/api_key
`
	if err := os.WriteFile(filepath.Join(proj, ".confighub", "connections.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	marker := filepath.Join(proj, "ran")
	var out bytes.Buffer
	err := SandboxExec([]string{"--env", "sandbox", "--mode", "test", "--", "sh", "-c", "touch " + marker}, &out)
	if err == nil {
		t.Fatalf("expected error blocking live key resolved via 1password://")
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("child command executed despite sk_" + "live_ secret from 1password://")
	}
	if !strings.Contains(out.String(), "Test-mode guardrail blocked boot") {
		t.Fatalf("missing guardrail card:\n%s", out.String())
	}
}

func TestAvailableConnectionsMetadataOnlyAndBlueprintReuse(t *testing.T) {
	proj := t.TempDir()
	t.Setenv("STRIPE_TEST_KEY", "sk_" + "test_MUST_NEVER_APPEAR_IN_METADATA")
	if err := os.WriteFile(filepath.Join(proj, ".env"), []byte("STRIPE_TEST_KEY=sk_" + "test_FILE_SECRET_MUST_NOT_LEAK\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj, ".confighub"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `app: billing-tool
connections:
  stripe:
    environments:
      staging:
        mode: test
        env_var: STRIPE_TEST_KEY
        secret_ref: 1password://TeamVault/StripeTestItem/credential
        api_base: https://user:urlpass@api.stripe.com/v1/tenant-99?token=query_secret_123
        webhook_endpoint: https://hooks.internal.example/whsec_secret_hook_token
      prod:
        mode: prod
        env_var: STRIPE_LIVE_KEY
        secret_ref: vault://secret/prod/stripe#api_key
  postgres:
    environments:
      staging:
        mode: test
        env_var: DATABASE_URL
        secret_ref: env://DATABASE_URL
`
	if err := os.WriteFile(filepath.Join(proj, ".confighub", "connections.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	items, err := AvailableConnections(proj, "")
	if err != nil {
		t.Fatalf("AvailableConnections: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d connection metadata rows, want 3: %+v", len(items), items)
	}
	// Verify sorted order and strictly origin-sanitized metadata.
	if items[0].Service != "postgres" || items[0].SecretRefKind != "env" {
		t.Fatalf("unexpected row 0: %+v", items[0])
	}
	if items[2].Service != "stripe" || items[2].Environment != "staging" || items[2].SecretRefKind != "1password" ||
		items[2].APIBaseOrigin != "https://api.stripe.com" || !items[2].HasWebhook {
		t.Fatalf("unexpected row 2: %+v", items[2])
	}

	blueprint, err := RenderConnectionsBlueprintYAML("support-queue", items)
	if err != nil {
		t.Fatalf("RenderConnectionsBlueprintYAML: %v", err)
	}
	yml := string(blueprint)
	for _, forbidden := range []string{
		"MUST_NEVER_APPEAR", "FILE_SECRET_MUST_NOT_LEAK", "TeamVault", "StripeTestItem",
		"secret/prod/stripe", "urlpass", "tenant-99", "query_secret_123", "whsec_secret_hook_token",
		"env://STRIPE_TEST_KEY",
	} {
		if strings.Contains(yml, forbidden) {
			t.Fatalf("connection blueprint leaked %q:\n%s", forbidden, yml)
		}
	}
	for _, want := range []string{
		"app: support-queue", "stripe:", "postgres:",
		"secret_ref: " + RebindRequiredSecretRef,
		"api_base: https://api.stripe.com",
	} {
		if !strings.Contains(yml, want) {
			t.Fatalf("connection blueprint missing %q:\n%s", want, yml)
		}
	}

	// Prove SandboxExec refuses to boot an unbound blueprint until credentials are explicitly rebound.
	app2 := t.TempDir()
	_ = os.MkdirAll(filepath.Join(app2, ".confighub"), 0o755)
	_ = os.WriteFile(filepath.Join(app2, ".confighub", "connections.yaml"), blueprint, 0o600)
	origWD, _ := os.Getwd()
	_ = os.Chdir(app2)
	defer func() { _ = os.Chdir(origWD) }()
	var execOut bytes.Buffer
	if err := SandboxExec([]string{"--env", "staging", "--mode", "test", "--", "sh", "-c", "echo ran"}, &execOut); err == nil {
		t.Fatalf("expected SandboxExec to refuse unbound blueprint secret_ref, output:\n%s", execOut.String())
	}
}
