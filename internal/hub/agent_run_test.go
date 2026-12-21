package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentRunClaudeStripsOwnerEnvAndUsesScopedSettings(t *testing.T) {
	home := t.TempDir()
	baseCfg := filepath.Join(home, ".confighub")
	agentDir := baseCfg + "-agent-bot"
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(agentDir, "claude-settings.json")
	if err := os.WriteFile(settings, []byte(`{"env":{"CUB_CONFIG":"`+agentDir+`","CUB_CONTEXT":"bot"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	origLook := agentRunLookPath
	agentRunLookPath = func(file string) (string, error) { return "/usr/local/bin/" + file, nil }
	t.Cleanup(func() { agentRunLookPath = origLook })

	var gotBin string
	var gotArgs, gotEnv []string
	origExec := agentRunExec
	agentRunExec = func(bin string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
		gotBin, gotArgs, gotEnv = bin, args, env
		return nil
	}
	t.Cleanup(func() { agentRunExec = origExec })

	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", baseCfg)
	t.Setenv("CUB_CONTEXT", "owner-admin")

	var out, errBuf bytes.Buffer
	if err := AgentRun([]string{"claude", "--agent", "bot", "--", "-p", "check staging"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("AgentRun failed: %v", err)
	}
	if gotBin != "/usr/local/bin/claude" {
		t.Fatalf("binary = %q, want /usr/local/bin/claude", gotBin)
	}
	wantArgs := []string{"--settings", settings, "-p", "check staging"}
	if strings.Join(gotArgs, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
	}
	for _, kv := range gotEnv {
		if strings.HasPrefix(kv, "CUB_CONFIG=") || strings.HasPrefix(kv, "CUB_CONTEXT=") {
			t.Fatalf("owner env leaked into child: %s", kv)
		}
	}
}

func TestAgentRunAutoDiscoversRegisteredFolderProfileAndDryRun(t *testing.T) {
	home := t.TempDir()
	baseCfg := filepath.Join(home, ".confighub")
	agentDir := baseCfg + "-agent-release-bot"
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(agentDir, "claude-settings.json")
	if err := os.WriteFile(settings, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	localSettings, _ := json.Marshal(map[string]any{
		"env": map[string]string{
			"CUB_CONFIG":  agentDir,
			"CUB_CONTEXT": "release-bot",
		},
	})
	if err := os.WriteFile(filepath.Join(repo, ".claude", "settings.local.json"), localSettings, 0o600); err != nil {
		t.Fatal(err)
	}

	origLook := agentRunLookPath
	agentRunLookPath = func(file string) (string, error) { return "/opt/bin/" + file, nil }
	t.Cleanup(func() { agentRunLookPath = origLook })

	origWD, _ := os.Getwd()
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", baseCfg)
	t.Setenv("CUB_CONTEXT", "owner-admin")

	var out, errBuf bytes.Buffer
	if err := AgentRun([]string{"claude", "--dry-run"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("AgentRun --dry-run failed: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"agent:   release-bot",
		"profile: " + settings,
		"unset:   CUB_CONFIG, CUB_CONTEXT",
		"command: /opt/bin/claude --settings " + settings,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run output missing %q, got:\n%s", want, got)
		}
	}
}

func TestAgentRunCodexUsesRunCodexLauncher(t *testing.T) {
	home := t.TempDir()
	baseCfg := filepath.Join(home, ".confighub")
	agentDir := baseCfg + "-agent-bot"
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(agentDir, "run-codex")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var gotBin string
	var gotArgs []string
	origExec := agentRunExec
	agentRunExec = func(bin string, args, _ []string, _ io.Reader, _, _ io.Writer) error {
		gotBin, gotArgs = bin, args
		return nil
	}
	t.Cleanup(func() { agentRunExec = origExec })

	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", baseCfg)
	t.Setenv("CUB_CONTEXT", "owner")

	var out, errBuf bytes.Buffer
	if err := AgentRun([]string{"codex", "--agent", "bot", "exec", "check staging"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("AgentRun codex failed: %v", err)
	}
	if gotBin != launcher {
		t.Fatalf("binary = %q, want %q", gotBin, launcher)
	}
	if strings.Join(gotArgs, "|") != "exec|check staging" {
		t.Fatalf("args = %v, want [exec check staging]", gotArgs)
	}
}

func TestAgentRunExplicitAgentFailsClosedWhenMissing(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", filepath.Join(home, ".confighub"))

	var out, errBuf bytes.Buffer
	err := AgentRun([]string{"claude", "--agent", "missing-bot"}, strings.NewReader(""), &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "no scoped profile for agent") {
		t.Fatalf("expected fail-closed error for explicit --agent, got %v", err)
	}
}

func TestAgentRunClaudeZeroHubSessionScopedTouchesNoGlobalClaudeDir(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	origLook := agentRunLookPath
	agentRunLookPath = func(file string) (string, error) { return "/usr/local/bin/" + file, nil }
	t.Cleanup(func() { agentRunLookPath = origLook })

	origSelf := agentRunSelfExe
	agentRunSelfExe = func() (string, error) { return "/opt/homebrew/bin/confighub", nil }
	t.Cleanup(func() { agentRunSelfExe = origSelf })

	var gotBin string
	var gotArgs, gotEnv []string
	var settingsDuringRun string
	origExec := agentRunExec
	agentRunExec = func(bin string, args, env []string, _ io.Reader, _, _ io.Writer) error {
		gotBin, gotArgs, gotEnv = bin, args, env
		if len(args) >= 2 && args[0] == "--settings" {
			b, err := os.ReadFile(args[1])
			if err != nil {
				return err
			}
			settingsDuringRun = string(b)
		}
		return nil
	}
	t.Cleanup(func() { agentRunExec = origExec })

	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", filepath.Join(home, ".confighub"))
	t.Setenv("CUB_TOKEN", "owner-secret-token")
	t.Setenv("STRIPE_KEY", "sk_"+"test_safe")

	var out, errBuf bytes.Buffer
	if err := AgentRun([]string{"claude", "--space", "shop-staging", "--test", "--", "-p", "fix timeout"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("AgentRun claude zero-hub failed: %v", err)
	}
	if gotBin != "/usr/local/bin/claude" {
		t.Fatalf("binary = %q, want /usr/local/bin/claude", gotBin)
	}
	if len(gotArgs) < 4 || gotArgs[0] != "--settings" || gotArgs[2] != "-p" || gotArgs[3] != "fix timeout" {
		t.Fatalf("unexpected args: %v", gotArgs)
	}
	if !strings.Contains(settingsDuringRun, "/opt/homebrew/bin/confighub mini hook") || !strings.Contains(settingsDuringRun, `"CONFIGHUB_SPACE": "shop-staging"`) {
		t.Fatalf("session settings missing hook or space:\n%s", settingsDuringRun)
	}
	// Ephemeral settings file must be cleaned up on exit, and ~/.claude untouched.
	if _, err := os.Stat(gotArgs[1]); !os.IsNotExist(err) {
		t.Fatalf("ephemeral settings survived exit: %s", gotArgs[1])
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("global ~/.claude was created unexpectedly")
	}
	var sawSpace, sawAgent bool
	for _, kv := range gotEnv {
		if strings.HasPrefix(kv, "CUB_TOKEN=") || strings.HasPrefix(kv, "CUB_CONFIG=") {
			t.Fatalf("owner token leaked: %s", kv)
		}
		if kv == "CONFIGHUB_SPACE=shop-staging" {
			sawSpace = true
		}
		if kv == "CONFIGHUB_AGENT=claude" {
			sawAgent = true
		}
	}
	if !sawSpace || !sawAgent {
		t.Fatalf("missing env attribution: sawSpace=%v sawAgent=%v", sawSpace, sawAgent)
	}
}

func TestAgentRunCodexZeroHubSessionScopedTouchesNoGlobalCodexDir(t *testing.T) {
	home := t.TempDir()
	realCodex := filepath.Join(home, ".codex")
	if err := os.MkdirAll(realCodex, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realCodex, "auth.json"), []byte(`{"token":"ok"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	origLook := agentRunLookPath
	agentRunLookPath = func(file string) (string, error) { return "/usr/local/bin/" + file, nil }
	t.Cleanup(func() { agentRunLookPath = origLook })

	origSelf := agentRunSelfExe
	agentRunSelfExe = func() (string, error) { return "/opt/homebrew/bin/confighub", nil }
	t.Cleanup(func() { agentRunSelfExe = origSelf })

	var sessionCodexHome, hooksDuringRun string
	var authTarget string
	origExec := agentRunExec
	agentRunExec = func(bin string, args, env []string, _ io.Reader, _, _ io.Writer) error {
		sessionCodexHome = envLookup(env, "CODEX_HOME")
		b, err := os.ReadFile(filepath.Join(sessionCodexHome, "hooks.json"))
		if err != nil {
			return err
		}
		hooksDuringRun = string(b)
		authTarget, _ = os.Readlink(filepath.Join(sessionCodexHome, "auth.json"))
		return nil
	}
	t.Cleanup(func() { agentRunExec = origExec })

	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", realCodex)
	t.Setenv("CUB_CONFIG", filepath.Join(home, ".confighub"))

	var out, errBuf bytes.Buffer
	if err := AgentRun([]string{"codex", "--space", "shop-staging", "--test", "exec", "check staging"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("AgentRun codex zero-hub failed: %v", err)
	}
	if sessionCodexHome == "" || sessionCodexHome == realCodex {
		t.Fatalf("expected isolated CODEX_HOME, got %q", sessionCodexHome)
	}
	if !strings.Contains(hooksDuringRun, "mini hook --codex") {
		t.Fatalf("session hooks.json missing codex hook:\n%s", hooksDuringRun)
	}
	if authTarget != filepath.Join(realCodex, "auth.json") {
		t.Fatalf("auth.json symlink = %q, want %q", authTarget, filepath.Join(realCodex, "auth.json"))
	}
	// Real ~/.codex must never get a hooks.json written into it.
	if _, err := os.Stat(filepath.Join(realCodex, "hooks.json")); !os.IsNotExist(err) {
		t.Fatalf("global ~/.codex/hooks.json was modified unexpectedly")
	}
	// Ephemeral CODEX_HOME cleaned up on exit.
	if _, err := os.Stat(sessionCodexHome); !os.IsNotExist(err) {
		t.Fatalf("ephemeral CODEX_HOME survived exit: %s", sessionCodexHome)
	}
}

func TestAgentRunRejectsInvalidSpaceSlug(t *testing.T) {
	var out, errBuf bytes.Buffer
	err := AgentRun([]string{"claude", "--space", "bad space/name"}, strings.NewReader(""), &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "invalid --space") {
		t.Fatalf("expected invalid --space error, got %v", err)
	}
}

func TestAgentRunSpaceReportsHubStateWithoutLeakingOwnerTokens(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	origLook := agentRunLookPath
	agentRunLookPath = func(file string) (string, error) { return "/usr/local/bin/" + file, nil }
	t.Cleanup(func() { agentRunLookPath = origLook })

	origProbe := agentRunProbeSpace
	agentRunProbeSpace = func(space string, _ []string) string {
		if space == "shop-staging" {
			return "hub space · context local"
		}
		return "local space · zero-hub"
	}
	t.Cleanup(func() { agentRunProbeSpace = origProbe })

	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", filepath.Join(home, ".confighub"))
	t.Setenv("CUB_TOKEN", "owner-token-must-strip")

	var out, errBuf bytes.Buffer
	if err := AgentRun([]string{"claude", "--space", "shop-staging", "--test", "--dry-run"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("AgentRun --dry-run failed: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"space:   shop-staging (hub space · context local)",
		"mode:    zero-hub (session-scoped, no global edits)",
		"unset:   CUB_CONFIG, CUB_CONTEXT, CUB_TOKEN",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run missing %q:\n%s", want, got)
		}
	}
}

func TestAgentRunAgyZeroHubStripsCloudTokensAndBlocksLiveKeysInTestMode(t *testing.T) {
	home := t.TempDir()
	origLook := agentRunLookPath
	agentRunLookPath = func(file string) (string, error) { return "/usr/local/bin/" + file, nil }
	t.Cleanup(func() { agentRunLookPath = origLook })

	var gotBin string
	var gotEnv []string
	origExec := agentRunExec
	agentRunExec = func(bin string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
		gotBin, gotEnv = bin, env
		return nil
	}
	t.Cleanup(func() { agentRunExec = origExec })

	t.Setenv("HOME", home)
	t.Setenv("VERCEL_TOKEN", "vcp_owner_secret")
	t.Setenv("FLY_API_TOKEN", "fly_owner_secret")
	t.Setenv("STRIPE_KEY", "sk_" + "live_should_block")

	var out, errBuf bytes.Buffer
	// 1. --test refuses live Stripe keys before launching.
	err := AgentRun([]string{"agy", "--test"}, strings.NewReader(""), &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "live production credential") {
		t.Fatalf("expected --test live key refusal, got: %v", err)
	}

	// 2. With test key, agy runs cleanly in Zero Hub mode with cloud tokens stripped and session stamped.
	t.Setenv("STRIPE_KEY", "sk_" + "test_safe")
	if err := AgentRun([]string{"agy", "--test"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("AgentRun agy --test failed: %v", err)
	}
	if gotBin != "/usr/local/bin/agy" {
		t.Fatalf("binary = %q, want /usr/local/bin/agy", gotBin)
	}
	var sawAgent, sawSession bool
	for _, kv := range gotEnv {
		if strings.HasPrefix(kv, "VERCEL_TOKEN=") || strings.HasPrefix(kv, "FLY_API_TOKEN=") {
			t.Fatalf("cloud token leaked into child env: %s", kv)
		}
		if kv == "CONFIGHUB_AGENT=antigravity" {
			sawAgent = true
		}
		if strings.HasPrefix(kv, "CONFIGHUB_SESSION_ID=sess-") {
			sawSession = true
		}
	}
	if !sawAgent || !sawSession {
		t.Fatalf("missing session attribution: sawAgent=%v sawSession=%v", sawAgent, sawSession)
	}
}
