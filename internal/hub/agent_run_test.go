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

func TestAgentRunFailsClosedWithoutScopedProfile(t *testing.T) {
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
	err := AgentRun([]string{"claude"}, strings.NewReader(""), &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "no scoped agent profile found") {
		t.Fatalf("expected fail-closed error, got %v", err)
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
