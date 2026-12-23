package hub

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func TestAgentClaudeWithNonoAndVercelDryRun(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "checkout-app")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", filepath.Join(tmp, "empty-cub"))
	t.Setenv("CONFIGHUB_SPACE", "")

	oldLook := agentRunLookPath
	oldProbe := agentRunProbeSpace
	defer func() {
		agentRunLookPath = oldLook
		agentRunProbeSpace = oldProbe
	}()
	agentRunLookPath = func(bin string) (string, error) {
		return "/usr/local/bin/" + bin, nil
	}
	agentRunProbeSpace = func(space string, _ []string) string {
		return "local space · zero-hub"
	}

	// Add a durable lock in auto-resolved space "checkout-app" and a repo stack file.
	if err := os.WriteFile(filepath.Join(repo, "fly.toml"), []byte("app = 'checkout'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	restore, err := journal.WithSpace("checkout-app")
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.FieldLocks([]string{"DB_MAX_CONNS", "--reason", "RDS limit", "--dir", repo}, ioDiscard{}); err != nil {
		restore()
		t.Fatal(err)
	}
	restore()

	origWD, _ := os.Getwd()
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	// Simulate `cub agent claude --in nono --with vercel --dry-run`
	route, err := ResolveNoun([]string{"agent", "claude", "--in", "nono", "--with", "vercel", "--dry-run"})
	if err != nil {
		t.Fatalf("ResolveNoun: %v", err)
	}
	var out bytes.Buffer
	if err := AgentRun(route.MiniArgs[1:], strings.NewReader(""), &out, &out); err != nil {
		t.Fatalf("AgentRun: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"space:   checkout-app (local space · zero-hub)",
		"sandbox: nono",
		"stacks:  fly, vercel",
		"locks:   1",
		"command: /usr/local/bin/nono run --allow-cwd -- /usr/local/bin/claude --settings",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, got)
		}
	}
}

func TestAgentConnectPersistsAndInheritedByClaude(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "shop-api")
	os.MkdirAll(home, 0o755)
	os.MkdirAll(repo, 0o755)
	t.Setenv("HOME", home)
	t.Setenv("CUB_CONFIG", filepath.Join(tmp, "empty-cub"))
	t.Setenv("CONFIGHUB_SPACE", "")

	oldLook := agentRunLookPath
	oldProbe := agentRunProbeSpace
	defer func() {
		agentRunLookPath = oldLook
		agentRunProbeSpace = oldProbe
	}()
	agentRunLookPath = func(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }
	agentRunProbeSpace = func(string, []string) string { return "local space · zero-hub" }

	var buf bytes.Buffer
	if err := AgentConnect([]string{"vercel", "stripe", "--space", "shop-staging", "--dir", repo}, &buf); err != nil {
		t.Fatalf("AgentConnect: %v", err)
	}
	if !strings.Contains(buf.String(), "Connected: stripe, vercel") {
		t.Fatalf("unexpected AgentConnect output:\n%s", buf.String())
	}

	opts, err := parseAgentRunOptions([]string{"--auto-space", "claude", "--space", "shop-staging", "--in", "nono", "--dry-run"})
	if err != nil {
		t.Fatalf("parseAgentRunOptions: %v", err)
	}
	plan, err := buildAgentRunPlanWithOptions(opts, repo, []string{"HOME=" + home, "CUB_CONFIG=" + filepath.Join(tmp, "empty-cub")})
	if err != nil {
		t.Fatalf("buildAgentRunPlanWithOptions: %v", err)
	}
	if strings.Join(plan.Stacks, ",") != "stripe,vercel" {
		t.Errorf("plan.Stacks = %v, want [stripe vercel]", plan.Stacks)
	}
	if envLookup(plan.Env, "CONFIGHUB_STACKS") != "stripe,vercel" {
		t.Errorf("CONFIGHUB_STACKS = %q, want stripe,vercel", envLookup(plan.Env, "CONFIGHUB_STACKS"))
	}
}

func TestAgentRunRemoteSandboxesDaytonaAndCoder(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "shop")
	os.MkdirAll(home, 0o755)
	os.MkdirAll(repo, 0o755)

	oldLook := agentRunLookPath
	oldProbe := agentRunProbeSpace
	defer func() {
		agentRunLookPath = oldLook
		agentRunProbeSpace = oldProbe
	}()
	agentRunLookPath = func(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }
	agentRunProbeSpace = func(string, []string) string { return "local space · zero-hub" }

	baseEnv := []string{"HOME=" + home, "CUB_CONFIG=" + filepath.Join(tmp, "empty-cub")}

	// 1. Explicit daytona:dev-box
	opts, err := parseAgentRunOptions([]string{"codex", "--space", "shop-staging", "--in", "daytona:dev-box", "--with", "vercel", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildAgentRunPlanWithOptions(opts, repo, baseEnv)
	if err != nil {
		t.Fatalf("daytona plan: %v", err)
	}
	if plan.Binary != "/usr/local/bin/daytona" || plan.Sandbox != "daytona:dev-box" {
		t.Errorf("daytona binary=%q sandbox=%q", plan.Binary, plan.Sandbox)
	}
	cmdStr := formatShellCommand(plan.Binary, plan.Args)
	for _, want := range []string{"exec dev-box -- env", "CONFIGHUB_SPACE=shop-staging", "CONFIGHUB_STACKS=vercel", "codex"} {
		if !strings.Contains(cmdStr, want) {
			t.Errorf("daytona command missing %q: %s", want, cmdStr)
		}
	}

	// 2. Coder workspace via CODER_WORKSPACE env fallback
	opts, err = parseAgentRunOptions([]string{"claude", "--in", "coder", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	plan, err = buildAgentRunPlanWithOptions(opts, repo, append(baseEnv, "CODER_WORKSPACE=agent-2"))
	if err != nil {
		t.Fatalf("coder plan: %v", err)
	}
	if plan.Binary != "/usr/local/bin/coder" || plan.Sandbox != "coder:agent-2" {
		t.Errorf("coder binary=%q sandbox=%q", plan.Binary, plan.Sandbox)
	}
	if !strings.Contains(formatShellCommand(plan.Binary, plan.Args), "ssh agent-2 -- env") {
		t.Errorf("unexpected coder command: %s", formatShellCommand(plan.Binary, plan.Args))
	}

	// 3. Fail-closed when workspace/sandbox missing or unsupported
	for _, bad := range []string{"daytona", "coder", "unknownbox", "nono:extra"} {
		opts, err := parseAgentRunOptions([]string{"claude", "--in", bad, "--dry-run"})
		if err != nil {
			t.Fatalf("parse %q: %v", bad, err)
		}
		if _, err := buildAgentRunPlanWithOptions(opts, repo, baseEnv); err == nil {
			t.Errorf("expected fail-closed error for --in %q", bad)
		}
	}
}

func TestAgentRunAutoLiveKeyRefusalAndAllowLive(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "pay")
	os.MkdirAll(home, 0o755)
	os.MkdirAll(repo, 0o755)

	oldLook := agentRunLookPath
	oldProbe := agentRunProbeSpace
	defer func() {
		agentRunLookPath = oldLook
		agentRunProbeSpace = oldProbe
	}()
	agentRunLookPath = func(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }
	agentRunProbeSpace = func(string, []string) string { return "local space · zero-hub" }

	// Split synthetic token to avoid static secret scanner false positives.
	fakeLive := "sk_" + "live_synthetic_unit_test_only"
	liveEnv := []string{
		"HOME=" + home,
		"CUB_CONFIG=" + filepath.Join(tmp, "empty-cub"),
		"STRIPE_SECRET_KEY=" + fakeLive,
	}

	// --in nono auto-arms live key guard
	opts, err := parseAgentRunOptions([]string{"claude", "--in", "nono", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildAgentRunPlanWithOptions(opts, repo, liveEnv); err == nil || !strings.Contains(err.Error(), "live production credential") {
		t.Fatalf("expected live key refusal for --in nono, got %v", err)
	}

	// --with stripe auto-arms live key guard
	opts, err = parseAgentRunOptions([]string{"claude", "--with", "stripe", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildAgentRunPlanWithOptions(opts, repo, liveEnv); err == nil || !strings.Contains(err.Error(), "live production credential") {
		t.Fatalf("expected live key refusal for --with stripe, got %v", err)
	}

	// --allow-live explicitly overrides
	opts, err = parseAgentRunOptions([]string{"claude", "--in", "nono", "--with", "stripe", "--allow-live", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildAgentRunPlanWithOptions(opts, repo, liveEnv); err != nil {
		t.Fatalf("expected --allow-live to succeed, got %v", err)
	}
}

func TestAgentSandboxRunner(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "web")
	os.MkdirAll(home, 0o755)
	os.MkdirAll(repo, 0o755)
	t.Setenv("HOME", home)
	t.Setenv("CONFIGHUB_SPACE", "")

	oldLook := agentRunLookPath
	defer func() { agentRunLookPath = oldLook }()
	agentRunLookPath = func(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }

	origWD, _ := os.Getwd()
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	var out bytes.Buffer
	err := AgentSandbox([]string{"nono", "--with", "vercel,stripe", "--dry-run", "--", "npm", "test"}, strings.NewReader(""), &out, &out)
	if err != nil {
		t.Fatalf("AgentSandbox nono: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"space:   web",
		"sandbox: nono",
		"stacks:  stripe, vercel",
		"command: /usr/local/bin/nono run --allow-cwd -- npm test",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("AgentSandbox dry-run missing %q:\n%s", want, got)
		}
	}

	// Missing command after -- fails closed
	if err := AgentSandbox([]string{"nono"}, strings.NewReader(""), &out, &out); err == nil {
		t.Errorf("expected error when no command provided to AgentSandbox")
	}
}

func TestDryRunMissingBinaryAndDotenvLiveKeyRefusal(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "pay")
	os.MkdirAll(home, 0o755)
	os.MkdirAll(repo, 0o755)

	oldLook := agentRunLookPath
	oldProbe := agentRunProbeSpace
	defer func() {
		agentRunLookPath = oldLook
		agentRunProbeSpace = oldProbe
	}()
	agentRunLookPath = func(bin string) (string, error) { return "", os.ErrNotExist }
	agentRunProbeSpace = func(string, []string) string { return "local space · zero-hub" }

	baseEnv := []string{"HOME=" + home, "CUB_CONFIG=" + filepath.Join(tmp, "empty-cub")}

	// 1. --dry-run succeeds with warning when nono & claude are missing from PATH
	opts, err := parseAgentRunOptions([]string{"claude", "--in", "nono", "--with", "vercel", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildAgentRunPlanWithOptions(opts, repo, baseEnv)
	if err != nil {
		t.Fatalf("expected dry-run to succeed without nono on PATH, got %v", err)
	}
	if len(plan.Warnings) == 0 {
		t.Errorf("expected missing-binary warning in dry-run plan")
	}

	// 2. Non-dry-run still fails closed when binary missing
	optsLive, err := parseAgentRunOptions([]string{"claude", "--in", "nono"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildAgentRunPlanWithOptions(optsLive, repo, baseEnv); err == nil {
		t.Fatalf("expected live run to fail closed when binary missing")
	}

	// 3. Live key in repo .env (not exported in process env) is refused even on --dry-run
	fakeLive := "sk_" + "live_dotenv_unit_test_only"
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("STRIPE_SECRET_KEY="+fakeLive+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := buildAgentRunPlanWithOptions(opts, repo, baseEnv); err == nil || !strings.Contains(err.Error(), "live production credential") || !strings.Contains(err.Error(), ".env") {
		t.Fatalf("expected .env live key refusal, got %v", err)
	}

	// 4. --allow-live overrides .env live key refusal
	optsAllow, err := parseAgentRunOptions([]string{"claude", "--in", "nono", "--allow-live", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildAgentRunPlanWithOptions(optsAllow, repo, baseEnv); err != nil {
		t.Fatalf("expected --allow-live to override .env refusal, got %v", err)
	}
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }
