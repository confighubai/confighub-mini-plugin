package journal

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSandboxExecCaptureAndList(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())

	proj := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	cfgPath := filepath.Join(proj, "app-config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"BATCH_SIZE": "120", "API_SECRET": "old-secret-value"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = SandboxExec([]string{
		"--app", "shop",
		"--env", "daytona",
		"--file", "app-config.json",
		"--reason", "Queue spike load test",
		"--capture",
		"--",
		"sh", "-c", `printf '{"BATCH_SIZE": "240", "API_SECRET": "new-secret-value"}' > app-config.json`,
	}, &out)
	if err != nil {
		t.Fatalf("SandboxExec failed: %v\n%s", err, out.String())
	}

	got := out.String()
	for _, want := range []string{
		"ConfigHub · Sandbox handoff · shop",
		"BATCH_SIZE: 120 → 240",
		"API_SECRET: changed (credential hidden)",
		"⏳ waiting · handoff kept (survives sandbox deletion)",
		"Queue spike load test",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("handoff card missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "new-secret-value") || strings.Contains(got, "old-secret-value") {
		t.Fatalf("secret leaked in card output:\n%s", got)
	}

	// Verify --list reads back the durable handoff with secrets redacted.
	var listOut bytes.Buffer
	if err := SandboxExec([]string{"--app", "shop", "--list"}, &listOut); err != nil {
		t.Fatalf("SandboxExec --list failed: %v", err)
	}
	for _, want := range []string{"Waiting sandbox handoffs · shop", "daytona", "BATCH_SIZE: 120 → 240", "Queue spike load test"} {
		if !strings.Contains(listOut.String(), want) {
			t.Fatalf("list output missing %q:\n%s", want, listOut.String())
		}
	}
	if strings.Contains(listOut.String(), "new-secret-value") {
		t.Fatalf("secret leaked in handoff list:\n%s", listOut.String())
	}
}

func TestSandboxExecTestModeBlocksLiveKey(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("STRIPE_SECRET_KEY", "sk_" + "live_51RealProdKeyShouldBeBlocked")

	proj := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	marker := filepath.Join(proj, "should-not-exist")
	var out bytes.Buffer
	err = SandboxExec([]string{
		"--app", "shop",
		"--mode", "test",
		"--",
		"sh", "-c", "touch " + marker,
	}, &out)
	if err == nil {
		t.Fatalf("expected test-mode guardrail error, got nil")
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("child command executed despite test-mode live-key guardrail")
	}
	for _, want := range []string{"Test-mode guardrail blocked boot", "STRIPE_SECRET_KEY", "no command was executed"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("guardrail card missing %q:\n%s", want, out.String())
		}
	}
}

func TestSandboxExecServiceConnectionEnvInjectionAndRedaction(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	const testSecret = "sk_" + "test_51InjectedOnlyIntoChild999"
	const opSecret = "sbp_sandbox_1passwordResolvedSecret888"
	t.Setenv("STRIPE_TEST_KEY", testSecret)

	mockBin := t.TempDir()
	mockOP := filepath.Join(mockBin, "op")
	if err := os.WriteFile(mockOP, []byte("#!/bin/sh\necho '"+opSecret+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", mockBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	proj := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.WriteFile(filepath.Join(proj, ".env"), []byte("STRIPE_MODE=test\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	childEnvOut := filepath.Join(proj, "child-env.txt")
	var out bytes.Buffer
	err = SandboxExec([]string{
		"--app", "shop",
		"--mode", "test",
		"--conn", "stripe=test:env://STRIPE_TEST_KEY",
		"--conn", "openai=test:host://OPENAI_API_KEY",
		"--conn", "supabase=sandbox:1password://Engineering/Supabase/url",
		"--capture",
		"--",
		"sh", "-c", `printf '%s' "$STRIPE_TEST_KEY" > child-env.txt && printf 'STRIPE_MODE=test\nOPENAI_MODEL=gpt-4o-mini\nLEAKED_VAL=%s\n' "$STRIPE_TEST_KEY" > .env`,
	}, &out)
	if err != nil {
		t.Fatalf("SandboxExec failed: %v\n%s", err, out.String())
	}

	gotChild, err := os.ReadFile(childEnvOut)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotChild) != testSecret {
		t.Fatalf("child command did not receive resolved env:// secret: got %q, want %q", string(gotChild), testSecret)
	}

	gotCard := out.String()
	for _, want := range []string{
		"ConfigHub · Sandbox handoff · shop",
		"stripe (test · env://STRIPE_TEST_KEY)",
		"openai (test · host://OPENAI_API_KEY)",
		"supabase (sandbox · 1password://Engineering/Supabase/url)",
		"LEAKED_VAL: changed (credential hidden)",
	} {
		if !strings.Contains(gotCard, want) {
			t.Fatalf("handoff card missing %q:\n%s", want, gotCard)
		}
	}
	if strings.Contains(gotCard, testSecret) || strings.Contains(gotCard, opSecret) {
		t.Fatalf("resolved secret leaked into card output:\n%s", gotCard)
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	handoffs, err := filepath.Glob(filepath.Join(handoffsDir(wd), "*.json"))
	if err != nil || len(handoffs) != 1 {
		t.Fatalf("expected 1 handoff file, got %v (err=%v)", handoffs, err)
	}
	rawHandoff, err := os.ReadFile(handoffs[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawHandoff), testSecret) || strings.Contains(string(rawHandoff), opSecret) {
		t.Fatalf("resolved secret leaked into persisted handoff JSON:\n%s", string(rawHandoff))
	}
	for _, want := range []string{`"stripe"`, `"env://STRIPE_TEST_KEY"`, `"1password://Engineering/Supabase/url"`} {
		if !strings.Contains(string(rawHandoff), want) {
			t.Fatalf("persisted handoff JSON missing %s:\n%s", want, string(rawHandoff))
		}
	}

	var listOut bytes.Buffer
	if err := SandboxExec([]string{"--app", "shop", "--list"}, &listOut); err != nil {
		t.Fatalf("SandboxExec --list failed: %v", err)
	}
	if strings.Contains(listOut.String(), testSecret) {
		t.Fatalf("resolved secret leaked in --list output:\n%s", listOut.String())
	}
}

func TestSandboxExecServiceConnectionGuardrails(t *testing.T) {
	cases := []struct {
		name     string
		envKey   string
		envVal   string
		args     []string
		wantCard []string
	}{
		{
			name:   "test-mode blocks sk_" + "live_ from env://",
			envKey: "STRIPE_TEST_KEY",
			envVal: "sk_" + "live_51RealSecretBlocked",
			args:   []string{"--app", "shop", "--mode", "test", "--conn", "stripe=test:env://STRIPE_TEST_KEY"},
			wantCard: []string{
				"╭─",
				"╰─",
				"Test-mode guardrail blocked boot",
				"stripe (env://STRIPE_TEST_KEY)",
				"no command was executed",
			},
		},
		{
			name:   "sandbox env blocks rk_" + "live_ from env://",
			envKey: "STRIPE_RESTRICTED_KEY",
			envVal: "rk_" + "live_51RestrictedBlocked",
			args:   []string{"--app", "shop", "--env", "sandbox", "--conn", "stripe=test:env://STRIPE_RESTRICTED_KEY"},
			wantCard: []string{
				"Test-mode guardrail blocked boot",
				"--env sandbox",
				"stripe (env://STRIPE_RESTRICTED_KEY)",
			},
		},
		{
			name:   "staging env blocks pk_" + "live_ from env://",
			envKey: "STRIPE_PUB_KEY",
			envVal: "pk_" + "live_51PublishableBlocked",
			args:   []string{"--app", "shop", "--env", "staging", "--conn", "stripe=staging:env://STRIPE_PUB_KEY"},
			wantCard: []string{
				"Test-mode guardrail blocked boot",
				"--env staging",
				"stripe (env://STRIPE_PUB_KEY)",
			},
		},
		{
			name: "test-mode blocks prod secret_ref even on 1password://",
			args: []string{"--app", "shop", "--mode", "test", "--conn", "stripe=test:1password://Engineering/prod/stripe-key"},
			wantCard: []string{
				"Test-mode guardrail blocked boot",
				"stripe (test:1password://Engineering/prod/stripe-key)",
				"prod secret_ref/mode is refused",
			},
		},
		{
			name:   "staging env blocks prod mode connection",
			envKey: "STRIPE_PROD_KEY",
			envVal: "sk_" + "test_safeValueButProdRef",
			args:   []string{"--app", "shop", "--env", "staging", "--conn", "stripe=prod:env://STRIPE_PROD_KEY"},
			wantCard: []string{
				"Test-mode guardrail blocked boot",
				"--env staging",
				"stripe (prod:env://STRIPE_PROD_KEY)",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", "1")
			t.Setenv("HOME", t.TempDir())
			if tc.envKey != "" {
				t.Setenv(tc.envKey, tc.envVal)
			}

			proj := t.TempDir()
			origWD, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chdir(proj); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Chdir(origWD) }()

			marker := filepath.Join(proj, "should-not-exist")
			fullArgs := append(append([]string{}, tc.args...), "--", "sh", "-c", "touch "+marker)
			var out bytes.Buffer
			err = SandboxExec(fullArgs, &out)
			if err == nil {
				t.Fatalf("expected guardrail error, got nil\n%s", out.String())
			}
			if _, statErr := os.Stat(marker); statErr == nil {
				t.Fatalf("child command executed despite guardrail block")
			}
			got := out.String()
			flatGot := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "├", " ", "└", " ", "─", " ").Replace(got)), " ")
			for _, want := range tc.wantCard {
				if !strings.Contains(got, want) && !strings.Contains(flatGot, want) {
					t.Fatalf("guardrail card missing %q:\n%s", want, got)
				}
			}
			if tc.envVal != "" && strings.Contains(got, tc.envVal) {
				t.Fatalf("secret value leaked into guardrail card:\n%s", got)
			}
		})
	}
}

func TestSandboxExecProdModeAllowsProdConnectionAndRejectsInvalidSpecs(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("STRIPE_PROD_KEY", "sk_" + "live_51AllowedInExplicitProdMode")

	proj := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	var out bytes.Buffer
	err = SandboxExec([]string{
		"--app", "shop",
		"--mode", "prod",
		"--conn", "stripe=prod:env://STRIPE_PROD_KEY",
		"--",
		"sh", "-c", `test "$STRIPE_PROD_KEY" = "sk_` + `live_51AllowedInExplicitProdMode"`,
	}, &out)
	if err != nil {
		t.Fatalf("expected --mode prod to allow prod connection, got %v\n%s", err, out.String())
	}

	for _, bad := range []string{
		"missing-equals",
		"stripe=env://STRIPE_TEST_KEY",
		"stripe=test:ftp://example.com/key",
		"stripe=test:env://",
		"stripe=test:env://UNSET_VAR_FOR_CONN_TEST",
	} {
		var badOut bytes.Buffer
		if err := SandboxExec([]string{"--mode", "test", "--conn", bad, "--", "true"}, &badOut); err == nil {
			t.Fatalf("expected error for invalid --conn %q, got nil", bad)
		}
	}
}

func TestSandboxExecCaptureSyncCallbackAndPendingQueue(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())

	proj := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	cfgPath := filepath.Join(proj, "app-config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"BATCH_SIZE": "100"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Unsynced capture remains in PendingSandboxHandoffs.
	var localOut bytes.Buffer
	if err := SandboxExecWith([]string{
		"--app", "shop", "--env", "daytona", "--file", "app-config.json",
		"--reason", "Offline sandbox run", "--capture", "--",
		"sh", "-c", `printf '{"BATCH_SIZE": "200"}' > app-config.json`,
	}, &localOut, func(string, *SandboxHandoff) (string, bool) {
		return "", false
	}); err != nil {
		t.Fatalf("unsynced SandboxExecWith failed: %v", err)
	}
	pending := PendingSandboxHandoffs(proj)
	if len(pending) != 1 || pending[0].Reason != "Offline sandbox run" {
		t.Fatalf("expected 1 pending handoff, got %+v", pending)
	}

	// Mark synced clears it from pending queue; synced capture renders hub status.
	if err := MarkSandboxHandoffSynced(proj, pending[0].ID, "proposed into shop-base"); err != nil {
		t.Fatalf("MarkSandboxHandoffSynced: %v", err)
	}
	if rem := PendingSandboxHandoffs(proj); len(rem) != 0 {
		t.Fatalf("expected 0 pending handoffs after sync mark, got %+v", rem)
	}

	var hubOut bytes.Buffer
	if err := SandboxExecWith([]string{
		"--app", "shop", "--env", "daytona", "--file", "app-config.json",
		"--reason", "Hub-connected sandbox run", "--capture", "--",
		"sh", "-c", `printf '{"BATCH_SIZE": "300"}' > app-config.json`,
	}, &hubOut, func(string, *SandboxHandoff) (string, bool) {
		return "proposed into shop-base (staging updated, prod waiting)", true
	}); err != nil {
		t.Fatalf("synced SandboxExecWith failed: %v", err)
	}
	if !strings.Contains(hubOut.String(), "proposed to hub (survives sandbox deletion)") ||
		!strings.Contains(hubOut.String(), "cub mini waiting --card") {
		t.Fatalf("expected hub-synced message in card:\n%s", hubOut.String())
	}
	if rem := PendingSandboxHandoffs(proj); len(rem) != 0 {
		t.Fatalf("synced capture should not stay in PendingSandboxHandoffs: %+v", rem)
	}
}

func TestSandboxExecBootPullAndOverride(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("STRIPE_TEST_KEY", "sk_" + "test_51ConnOverride")

	proj := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	var out bytes.Buffer
	hooks := SandboxExecHooks{
		PullOnBoot: func(project, app, envName string) (map[string]string, string, error) {
			return map[string]string{
				"BATCH_SIZE":      "180",
				"STRIPE_TEST_KEY": "sk_" + "test_from_hub_overridden",
			}, "pulled from " + app + "-staging", nil
		},
	}
	err = SandboxExecWithHooks([]string{
		"--app", "shop", "--env", "sandbox", "--mode", "test",
		"--conn", "stripe=test:env://STRIPE_TEST_KEY",
		"--",
		"sh", "-c", `test "$BATCH_SIZE" = "180" && test "$STRIPE_TEST_KEY" = "sk_` + `test_51ConnOverride"`,
	}, &out, hooks)
	if err != nil {
		t.Fatalf("SandboxExecWithHooks boot pull failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "pulled from shop-staging") {
		t.Fatalf("expected boot pull notice in output:\n%s", out.String())
	}

	// Pulled live secret prefix must still be rejected by test-mode guardrail.
	var blocked bytes.Buffer
	err = SandboxExecWithHooks([]string{
		"--app", "shop", "--mode", "test", "--", "true",
	}, &blocked, SandboxExecHooks{
		PullOnBoot: func(string, string, string) (map[string]string, string, error) {
			return map[string]string{"STRIPE_SECRET_KEY": "sk_" + "live_from_bad_pull"}, "pulled from shop-staging", nil
		},
	})
	if err == nil || !strings.Contains(blocked.String(), "Test-mode guardrail blocked boot") {
		t.Fatalf("expected guardrail block for pulled live key, got err=%v out=%s", err, blocked.String())
	}
}

func TestSandboxExecCapturesOnSIGTERM(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())

	proj := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.WriteFile(filepath.Join(proj, "app-config.json"), []byte(`{"BATCH_SIZE": "120"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(proj, "ready")

	doneSig := make(chan struct{})
	go func() {
		defer close(doneSig)
		for i := 0; i < 100; i++ {
			if _, statErr := os.Stat(ready); statErr == nil {
				_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	var synced bool
	var out bytes.Buffer
	script := `printf '{"BATCH_SIZE": "240"}' > app-config.json; trap 'exit 143' TERM; touch ready; sleep 5`
	err = SandboxExecWithHooks([]string{
		"--app", "shop", "--env", "daytona", "--file", "app-config.json",
		"--capture", "--", "sh", "-c", script,
	}, &out, SandboxExecHooks{
		OnCapture: func(_ string, h *SandboxHandoff) (string, bool) {
			synced = len(h.Changes) == 1 && h.Changes[0].New == "240"
			return "proposed into shop-base", true
		},
	})
	<-doneSig
	if err == nil {
		t.Fatalf("expected non-nil exit error on SIGTERM")
	}
	if !synced {
		t.Fatalf("expected capture callback on SIGTERM; out:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "BATCH_SIZE") || !strings.Contains(out.String(), "240") {
		t.Fatalf("expected handoff card on SIGTERM:\n%s", out.String())
	}
}

func TestSandboxShellAndCaptureBaseline(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("STRIPE_TEST_KEY", "sk_" + "test_51ShellKey")

	proj := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.WriteFile(filepath.Join(proj, "app-config.json"), []byte(`{"BATCH_SIZE": "120"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var shellOut bytes.Buffer
	err = SandboxShellWithHooks([]string{
		"--app", "shop", "--env", "sandbox", "--mode", "test",
		"--conn", "stripe=test:env://STRIPE_TEST_KEY",
		"--file", "app-config.json", "--reason", "Shell capture test",
		"--capture-on-exit",
	}, &shellOut, SandboxExecHooks{
		PullOnBoot: func(string, string, string) (map[string]string, string, error) {
			return map[string]string{"BATCH_SIZE": "120"}, "pulled from shop-staging", nil
		},
	})
	if err != nil {
		t.Fatalf("SandboxShellWithHooks: %v", err)
	}
	s := shellOut.String()
	for _, want := range []string{
		"export BATCH_SIZE='120'",
		"export STRIPE_TEST_KEY='sk_" + "test_51ShellKey'",
		"_confighub_capture_on_exit()",
		"--capture-baseline",
		"trap _confighub_capture_on_exit EXIT TERM INT",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("shell output missing %q:\n%s", want, s)
		}
	}

	// Extract baseline path and test --capture-baseline round-trip.
	var baseline string
	for _, tok := range strings.Fields(s) {
		if strings.Contains(tok, "confighub-shell-baseline-") {
			baseline = strings.Trim(tok, "'")
			break
		}
	}
	if baseline == "" {
		t.Fatalf("could not find baseline file path in:\n%s", s)
	}
	if err := os.WriteFile(filepath.Join(proj, "app-config.json"), []byte(`{"BATCH_SIZE": "360"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var capOut bytes.Buffer
	if err := SandboxExec([]string{
		"--app", "shop", "--env", "sandbox", "--file", "app-config.json",
		"--reason", "Shell capture test", "--capture", "--capture-baseline", baseline,
	}, &capOut); err != nil {
		t.Fatalf("--capture-baseline failed: %v\n%s", err, capOut.String())
	}
	if !strings.Contains(capOut.String(), "BATCH_SIZE: 120 → 360") {
		t.Fatalf("expected captured diff in card:\n%s", capOut.String())
	}
}
