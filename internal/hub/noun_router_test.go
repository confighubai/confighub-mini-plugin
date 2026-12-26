package hub

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTopLevelAndPerNounHelp(t *testing.T) {
	// Top-level help must be concise (~15..30 lines) and cover Zero/Local/Cloud Hub + our 2 public plugin extras (cub agent, cub bundle).
	lines := strings.Split(strings.TrimSpace(TopLevelHelp), "\n")
	if len(lines) < 15 || len(lines) > 30 {
		t.Errorf("TopLevelHelp has %d lines, want ~15..30 concise lines", len(lines))
	}
	for _, want := range []string{"Zero Hub", "Local Hub", "Cloud Hub", "cub agent", "cub bundle", "cub agent push", "cub changeorder list", "cub variant approve [--change-order BASE/ORDER | --tui | --gui | --web]"} {
		if !strings.Contains(TopLevelHelp, want) {
			t.Errorf("TopLevelHelp missing %q", want)
		}
	}
	for _, banned := range []string{"cub env", "cub mini --help", "cub inbox", "cub approve", "cub run"} {
		if strings.Contains(TopLevelHelp, banned) {
			t.Errorf("TopLevelHelp must not advertise %q:\n%s", banned, TopLevelHelp)
		}
	}

	for _, args := range [][]string{{}, {"--help"}, {"-h"}, {"help"}} {
		r, err := ResolveNoun(args)
		if err != nil {
			t.Fatalf("ResolveNoun(%v): %v", args, err)
		}
		if r.Kind != RouteTopHelp || r.Help != TopLevelHelp {
			t.Errorf("ResolveNoun(%v) = %+v, want RouteTopHelp", args, r)
		}
	}

	wantNouns := map[string][]string{
		"env":    {"share", "join", "exec", "shell", "preview", "keep-preview", "try", "tries"},
		"bundle": {"init", "validate", "build", "inspect", "podspec"},
		"agent":  {"claude", "codex", "agy", "connect", "starter", "sandbox", "share", "join", "preview", "push", "why", "changes", "lock", "undo", "halt", "resume", "card", "inventory", "drift", "adopt", "deliver", "rollback", "permissions", "checks", "require-approval", "reach", "revoke", "auth", "setup", "test", "hook", "ask"},
		"repo":   {"attach", "inventory", "review", "adopt", "deliver", "rollback", "upload", "set", "status", "copies", "check", "drift", "upgrade", "receipts", "record-pr", "starter", "starter-export", "need", "provide", "needs", "deploy-from-hub", "back-to-git", "promote"},
		"secret": {"set", "list", "files", "pull", "pull-key"},
		"inbox":  {"list", "approve", "refuse", "review"},
		"local":  {"start", "stop", "status", "open", "uninstall", "push", "connect", "offer", "offers", "copy", "to-hub", "staging", "start-from", "key", "handover", "shim"},
	}

	for _, noun := range CanonicalNouns() {
		for _, args := range [][]string{{noun}, {noun, "--help"}, {noun, "-h"}, {noun, "help"}, {"help", noun}} {
			r, err := ResolveNoun(args)
			if err != nil {
				t.Fatalf("ResolveNoun(%v): %v", args, err)
			}
			if r.Kind != RouteNounHelp || r.Noun != noun {
				t.Errorf("ResolveNoun(%v) = kind %v noun %q, want RouteNounHelp %q", args, r.Kind, r.Noun, noun)
			}
			for _, verb := range wantNouns[noun] {
				if !strings.Contains(r.Help, verb) {
					t.Errorf("help for %q missing verb %q", noun, verb)
				}
			}
		}
	}
}

func TestResolveAllSevenNounsAndMiniBackwardsCompat(t *testing.T) {
	cases := []struct {
		name     string
		in       []string
		wantKind RouteKind
		wantArgs []string
	}{
		// 1. env, variant approve UX & agent run (strict <noun> <verb>)
		{"top attach compat", []string{"attach", "--json"}, RouteMini, []string{"attach", "--json"}},
		{"variant approve tui", []string{"variant", "approve", "--tui"}, RouteMini, []string{"approve", "--tui"}},
		{"variant approve gui", []string{"variant", "approve", "--gui"}, RouteMini, []string{"approve", "--gui"}},
		{"variant approve web", []string{"variant", "approve", "--web", "--bind", "127.0.0.1:8787"}, RouteMini, []string{"approve", "--web", "--bind", "127.0.0.1:8787"}},
		{"agent run claude", []string{"agent", "run", "claude", "--dry-run"}, RouteMini, []string{"agent-run", "claude", "--dry-run"}},
		{"agent run codex", []string{"agent", "run", "codex", "--test"}, RouteMini, []string{"agent-run", "codex", "--test"}},
		{"agent run agy", []string{"agent", "run", "agy", "--dry-run"}, RouteMini, []string{"agent-run", "agy", "--dry-run"}},
		{"agent claude shorthand", []string{"agent", "claude", "--in", "nono", "--with", "vercel", "--dry-run"}, RouteMini, []string{"agent-run", "--auto-space", "claude", "--in", "nono", "--with", "vercel", "--dry-run"}},
		{"agent codex shorthand", []string{"agent", "codex", "--space", "shop"}, RouteMini, []string{"agent-run", "--auto-space", "codex", "--space", "shop"}},
		{"agent agy shorthand", []string{"agent", "agy", "--in", "coder:agent-2"}, RouteMini, []string{"agent-run", "--auto-space", "agy", "--in", "coder:agent-2"}},
		{"agent connect", []string{"agent", "connect", "vercel", "stripe"}, RouteMini, []string{"agent-connect", "vercel", "stripe"}},
		{"agent sandbox", []string{"agent", "sandbox", "nono", "--", "npm", "test"}, RouteMini, []string{"agent-sandbox", "nono", "--", "npm", "test"}},
		{"agent share alias", []string{"agent", "share", "shop", "--mode", "test"}, RouteMini, []string{"share-env", "shop", "--mode", "test"}},
		{"agent join alias", []string{"agent", "join", "https://x/env/1", "--", "env"}, RouteMini, []string{"env-join", "https://x/env/1", "--", "env"}},
		{"agent preview alias", []string{"agent", "preview", "--staging"}, RouteMini, []string{"preview", "--staging"}},
		{"agent push alias", []string{"agent", "push", "--cloud", "--yes"}, RouteMini, []string{"to-hub", "--cloud", "--yes"}},
		{"repo attach", []string{"repo", "attach", "--write-agents"}, RouteMini, []string{"attach", "--write-agents"}},
		{"env share", []string{"env", "share", "shop", "--mode", "test"}, RouteMini, []string{"share-env", "shop", "--mode", "test"}},
		{"env join", []string{"env", "join", "https://x/env/1", "--", "env"}, RouteMini, []string{"env-join", "https://x/env/1", "--", "env"}},
		{"env exec", []string{"env", "exec", "--mode", "test", "--", "npm", "test"}, RouteMini, []string{"exec", "--mode", "test", "--", "npm", "test"}},
		{"env shell", []string{"env", "shell", "--capture-on-exit"}, RouteMini, []string{"shell", "--capture-on-exit"}},
		{"env preview", []string{"env", "preview", "--staging"}, RouteMini, []string{"preview", "--staging"}},
		{"env keep-preview", []string{"env", "keep-preview"}, RouteMini, []string{"keep-preview"}},
		{"env try", []string{"env", "try", "shop", "fast"}, RouteMini, []string{"try", "shop", "fast"}},
		{"env tries", []string{"env", "tries", "shop"}, RouteMini, []string{"tries", "shop"}},

		// 2. bundle
		{"bundle init", []string{"bundle", "init", "--app", "pay"}, RouteMini, []string{"bundle", "init", "--app", "pay"}},
		{"bundle validate", []string{"bundle", "validate", "./cfg"}, RouteMini, []string{"bundle", "validate", "./cfg"}},
		{"bundle build", []string{"bundle", "build", "./cfg", "--out", "./oci"}, RouteMini, []string{"bundle", "build", "./cfg", "--out", "./oci"}},
		{"bundle inspect", []string{"bundle", "inspect", "./oci"}, RouteMini, []string{"bundle", "inspect", "./oci"}},
		{"bundle podspec", []string{"bundle", "podspec", "--ref", "ghcr.io/a/b@sha256:00"}, RouteMini, []string{"bundle", "podspec", "--ref", "ghcr.io/a/b@sha256:00"}},

		// 3. agent
		{"agent why key", []string{"agent", "why", "replicas"}, RouteMini, []string{"changes", "--why", "replicas"}},
		{"agent why key with trailing flags", []string{"agent", "why", "RATE_LIMIT", "--dir", "/tmp/app", "--card"}, RouteMini, []string{"changes", "--why", "RATE_LIMIT", "--dir", "/tmp/app", "--card"}},
		{"agent why key with leading flags", []string{"agent", "why", "--dir", "/tmp/app", "--card", "RATE_LIMIT"}, RouteMini, []string{"changes", "--why", "RATE_LIMIT", "--dir", "/tmp/app", "--card"}},
		{"agent why explicit --why", []string{"agent", "why", "--why", "replicas", "--dir", "/tmp/app"}, RouteMini, []string{"changes", "--why", "replicas", "--dir", "/tmp/app"}},
		{"agent changes", []string{"agent", "changes", "--all"}, RouteMini, []string{"changes", "--all"}},
		{"agent lock", []string{"agent", "lock", "RATE_LIMIT", "--reason", "holiday"}, RouteMini, []string{"lock", "RATE_LIMIT", "--reason", "holiday"}},
		{"agent undo", []string{"agent", "undo", "cache"}, RouteMini, []string{"undo", "cache"}},
		{"agent halt", []string{"agent", "halt", "--agent", "shop-agent"}, RouteMini, []string{"halt", "--agent", "shop-agent"}},
		{"agent resume", []string{"agent", "resume"}, RouteMini, []string{"resume"}},
		{"agent starter", []string{"agent", "starter", "vercel"}, RouteMini, []string{"agent-starter", "vercel"}},
		{"agent card", []string{"agent", "card", "--dir", "/tmp/app"}, RouteMini, []string{"card", "--dir", "/tmp/app"}},
		{"agent inventory alias", []string{"agent", "inventory", "."}, RouteMini, []string{"inventory", "."}},
		{"agent drift alias", []string{"agent", "drift"}, RouteMini, []string{"drift"}},
		{"agent adopt alias", []string{"agent", "adopt", "."}, RouteMini, []string{"adopt", "."}},
		{"agent deliver alias", []string{"agent", "deliver", "shop", "--compare"}, RouteMini, []string{"deliver", "shop", "--compare"}},
		{"agent rollback alias", []string{"agent", "rollback", "shop", "--reason", "revert"}, RouteMini, []string{"rollback", "shop", "--reason", "revert"}},
		{"agent permissions", []string{"agent", "permissions", "--read"}, RouteMini, []string{"permissions", "--read"}},
		{"agent checks", []string{"agent", "checks", "warn"}, RouteMini, []string{"checks", "warn"}},
		{"agent require-approval", []string{"agent", "require-approval", "shop", "--variant", "live"}, RouteMini, []string{"require-approval", "shop", "--variant", "live"}},
		{"agent reach", []string{"agent", "reach", "shop-agent"}, RouteMini, []string{"reach", "shop-agent"}},
		{"agent revoke", []string{"agent", "revoke", "shop-agent"}, RouteMini, []string{"revoke-agent", "shop-agent"}},
		{"agent auth", []string{"agent", "auth", "--agent", "bot"}, RouteMini, []string{"agent-auth", "--agent", "bot"}},
		{"agent mcp", []string{"agent", "mcp"}, RouteMini, []string{"mcp"}},
		{"agent setup", []string{"agent", "setup"}, RouteMini, []string{"agent-setup"}},
		{"agent test", []string{"agent", "test", "--json"}, RouteMini, []string{"agent-test", "--json"}},
		{"agent hook", []string{"agent", "hook"}, RouteMini, []string{"hook"}},
		{"agent ask", []string{"agent", "ask", "shop"}, RouteMini, []string{"ask", "shop"}},

		// 4. repo
		{"repo inventory", []string{"repo", "inventory", "."}, RouteMini, []string{"inventory", "."}},
		{"repo review", []string{"repo", "review", "--markdown"}, RouteMini, []string{"review", "--markdown"}},
		{"repo adopt", []string{"repo", "adopt", "."}, RouteMini, []string{"adopt", "."}},
		{"repo deliver", []string{"repo", "deliver", "shop"}, RouteMini, []string{"deliver", "shop"}},
		{"repo rollback", []string{"repo", "rollback", "shop-live"}, RouteMini, []string{"rollback", "shop-live"}},
		{"repo upload", []string{"repo", "upload", "."}, RouteMini, []string{"upload", "."}},
		{"repo set", []string{"repo", "set", "shop", "PORT=8080"}, RouteMini, []string{"set", "shop", "PORT=8080"}},
		{"repo status", []string{"repo", "status", "shop"}, RouteMini, []string{"status", "shop"}},
		{"repo copies", []string{"repo", "copies", "shop"}, RouteMini, []string{"copies", "shop"}},
		{"repo check", []string{"repo", "check", "shop"}, RouteMini, []string{"check", "shop"}},
		{"repo drift", []string{"repo", "drift", "--dir", "."}, RouteMini, []string{"drift", "--dir", "."}},
		{"repo upgrade", []string{"repo", "upgrade", "shop"}, RouteMini, []string{"upgrade", "shop"}},
		{"repo receipts", []string{"repo", "receipts", "shop", "--setup"}, RouteMini, []string{"receipts", "shop", "--setup"}},
		{"repo record-pr", []string{"repo", "record-pr", "--list"}, RouteMini, []string{"record-pr", "--list"}},
		{"repo starter", []string{"repo", "starter", "propose", "web", "app.yaml"}, RouteMini, []string{"starter", "propose", "web", "app.yaml"}},
		{"repo starter-export", []string{"repo", "starter-export", "--dir", "."}, RouteMini, []string{"starter-export", "--dir", "."}},
		{"repo need", []string{"repo", "need", "shop", "postgres"}, RouteMini, []string{"need", "shop", "postgres"}},
		{"repo provide", []string{"repo", "provide", "pg", "postgres"}, RouteMini, []string{"provide", "pg", "postgres"}},
		{"repo needs", []string{"repo", "needs", "shop"}, RouteMini, []string{"needs", "shop"}},
		{"repo deploy-from-hub", []string{"repo", "deploy-from-hub", "shop", "--variant", "live"}, RouteMini, []string{"deploy-from-hub", "shop", "--variant", "live"}},
		{"repo back-to-git", []string{"repo", "back-to-git", "shop", "--variant", "live"}, RouteMini, []string{"back-to-git", "shop", "--variant", "live"}},
		{"repo promote", []string{"repo", "promote", "shop-live"}, RouteMini, []string{"promote", "shop-live"}},

		// 5. secret
		{"secret set", []string{"secret", "set", "shop", "DB_PASS", "--variant", "live"}, RouteMini, []string{"secret", "set", "shop", "DB_PASS", "--variant", "live"}},
		{"secret list", []string{"secret", "list", "shop", "--variant", "live"}, RouteMini, []string{"secret", "list", "shop", "--variant", "live"}},
		{"secret files", []string{"secret", "files", "shop", "--variant", "live", "--dir", "/run/secrets"}, RouteMini, []string{"secret", "files", "shop", "--variant", "live", "--dir", "/run/secrets"}},
		{"secret pull", []string{"secret", "pull", "shop", "--variant", "live", "--dir", "/etc/shop"}, RouteMini, []string{"pull", "shop", "--variant", "live", "--dir", "/etc/shop"}},
		{"secret pull-key", []string{"secret", "pull-key", "shop"}, RouteMini, []string{"pull-key", "shop"}},

		// 6. inbox
		{"inbox list", []string{"inbox", "list", "--card"}, RouteMini, []string{"waiting", "--card"}},
		{"inbox approve", []string{"inbox", "approve", "shop-base/order-1", "--yes"}, RouteMini, []string{"approve", "shop-base/order-1", "--yes"}},
		{"inbox refuse", []string{"inbox", "refuse", "shop-base/order-1", "--reason", "too high"}, RouteMini, []string{"refuse", "shop-base/order-1", "--reason", "too high"}},
		{"inbox review", []string{"inbox", "review", "shop-base/order-1"}, RouteMini, []string{"review-orders", "shop-base/order-1"}},

		// 7. local
		{"local start", []string{"local", "start", "--use"}, RouteMini, []string{"install", "--use"}},
		{"local stop", []string{"local", "stop"}, RouteMini, []string{"stop"}},
		{"local status", []string{"local", "status"}, RouteMini, []string{"status"}},
		{"local uninstall", []string{"local", "uninstall", "--delete-data"}, RouteMini, []string{"uninstall", "--delete-data"}},
		{"local connect", []string{"local", "connect", "--to-context", "team"}, RouteMini, []string{"connect", "--to-context", "team"}},
		{"local offer", []string{"local", "offer", "--to-context", "team"}, RouteMini, []string{"offer", "--to-context", "team"}},
		{"local offers", []string{"local", "offers"}, RouteMini, []string{"offers"}},
		{"local copy", []string{"local", "copy", "shop", "--to-dir", "/tmp/out"}, RouteMini, []string{"copy", "shop", "--to-dir", "/tmp/out"}},
		{"local to-hub", []string{"local", "to-hub", "--yes"}, RouteMini, []string{"to-hub", "--yes"}},
		{"local staging", []string{"local", "staging", "."}, RouteMini, []string{"staging", "."}},
		{"local start-from", []string{"local", "start-from", "shop"}, RouteMini, []string{"start-from", "shop"}},
		{"local key", []string{"local", "key", "owner2"}, RouteMini, []string{"key", "owner2"}},
		{"local handover", []string{"local", "handover", "--to-key", "pub.jwk"}, RouteMini, []string{"handover", "--to-key", "pub.jwk"}},
		{"local get", []string{"local", "get"}, RouteMini, []string{"get"}},

		// Backwards-compatible mini ...
		{"mini help", []string{"mini", "--help"}, RouteMini, []string{"--help"}},
		{"mini waiting", []string{"mini", "waiting", "--card"}, RouteMini, []string{"waiting", "--card"}},
		{"mini bundle build", []string{"mini", "bundle", "build", "."}, RouteMini, []string{"bundle", "build", "."}},
		{"mini changes why", []string{"mini", "changes", "--why", "replicas"}, RouteMini, []string{"changes", "--why", "replicas"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ResolveNoun(tc.in)
			if err != nil {
				t.Fatalf("ResolveNoun(%v) unexpected error: %v", tc.in, err)
			}
			if r.Kind != tc.wantKind {
				t.Fatalf("ResolveNoun(%v) kind=%v, want %v", tc.in, r.Kind, tc.wantKind)
			}
			if !reflect.DeepEqual(r.MiniArgs, tc.wantArgs) {
				t.Errorf("ResolveNoun(%v) MiniArgs=%q, want %q", tc.in, r.MiniArgs, tc.wantArgs)
			}
		})
	}

	// local shim routes to RouteShim
	r, err := ResolveNoun([]string{"local", "shim", "--dry-run"})
	if err != nil || r.Kind != RouteShim || !reflect.DeepEqual(r.ShimArgs, []string{"--dry-run"}) {
		t.Errorf("local shim: got route=%+v err=%v", r, err)
	}

	// agent why --help returns focused help; agent why without key returns usage error
	if r, err := ResolveNoun([]string{"agent", "why", "--help"}); err != nil || r.Kind != RouteNounHelp || !strings.Contains(r.Help, "cub agent why KEY") {
		t.Errorf("agent why --help: got route=%+v err=%v", r, err)
	}
	if _, err := ResolveNoun([]string{"agent", "why"}); err == nil {
		t.Errorf("agent why with no key should fail")
	}

	// Unknown verb under valid noun returns clear error naming cub <noun> --help
	if _, err := ResolveNoun([]string{"inbox", "nope"}); err == nil || !strings.Contains(err.Error(), "cub inbox --help") {
		t.Errorf("inbox nope: got %v", err)
	}

	for _, args := range [][]string{{"--version"}, {"-v"}} {
		r, err := ResolveNoun(args)
		if err != nil {
			t.Fatalf("ResolveNoun(%v): %v", args, err)
		}
		if r.Kind != RouteVersion || !strings.Contains(r.Help, Version) {
			t.Errorf("ResolveNoun(%v) = %+v, want RouteVersion containing %q", args, r, Version)
		}
	}

	// Core cub commands route to RouteCoreCub (including standard cub variant approve --change-order)
	for _, cmd := range []string{"space", "unit", "variant", "release", "audit", "draft", "helm", "argo", "auth"} {
		r, err := ResolveNoun([]string{cmd, "list"})
		if err != nil || r.Kind != RouteCoreCub || !reflect.DeepEqual(r.CoreArgs, []string{cmd, "list"}) {
			t.Errorf("core cub %q: got route=%+v err=%v", cmd, r, err)
		}
	}
	if r, err := ResolveNoun([]string{"variant", "approve", "--change-order", "app-base/ord-1"}); err != nil || r.Kind != RouteCoreCub {
		t.Errorf("cub variant approve --change-order must route to core cub: got route=%+v err=%v", r, err)
	}
	if _, err := ResolveNoun([]string{"approve", "--gui"}); err == nil {
		t.Errorf("bare cub approve must not invent a top-level verb")
	}
}

func TestLocalShimNeverClobbersRealCub(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	self := filepath.Join(dir, "confighub-plugin")
	if err := os.WriteFile(self, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	shimDir := filepath.Join(home, ".local", "bin")
	shimPath := filepath.Join(shimDir, "cub")

	// 1. When no real cub exists on PATH, shim links ~/.local/bin/cub -> self
	var buf bytes.Buffer
	if err := runLocalShim(nil, self, home, "/usr/bin:/bin", &buf); err != nil {
		t.Fatalf("runLocalShim create: %v", err)
	}
	gotTarget, err := os.Readlink(shimPath)
	if err != nil {
		t.Fatalf("readlink shim: %v", err)
	}
	if !sameExecutable(gotTarget, self) {
		t.Errorf("shim points to %q, want %q", gotTarget, self)
	}
	if !strings.Contains(buf.String(), "export PATH=") {
		t.Errorf("expected PATH hint when shimDir not on PATH, got %q", buf.String())
	}

	// 2. Idempotent on second run
	buf.Reset()
	if err := runLocalShim(nil, self, home, shimDir+":/usr/bin", &buf); err != nil {
		t.Fatalf("runLocalShim idempotent: %v", err)
	}
	if !strings.Contains(buf.String(), "already linked") {
		t.Errorf("expected idempotent message, got %q", buf.String())
	}

	// 3. --status reports shim
	buf.Reset()
	if err := runLocalShim([]string{"--status"}, self, home, shimDir+":/usr/bin", &buf); err != nil {
		t.Fatalf("runLocalShim status: %v", err)
	}
	if !strings.Contains(buf.String(), "cub: shim at") {
		t.Errorf("expected shim status, got %q", buf.String())
	}

	// 4. --remove cleans up our symlink
	buf.Reset()
	if err := runLocalShim([]string{"--remove"}, self, home, shimDir+":/usr/bin", &buf); err != nil {
		t.Fatalf("runLocalShim remove: %v", err)
	}
	if _, err := os.Lstat(shimPath); !os.IsNotExist(err) {
		t.Errorf("shim was not removed: %v", err)
	}

	// 5. When a real cub binary exists on PATH, NEVER create or overwrite shim
	realBinDir := filepath.Join(dir, "realbin")
	if err := os.MkdirAll(realBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realCub := filepath.Join(realBinDir, "cub")
	if err := os.WriteFile(realCub, []byte("#!/bin/sh\necho real-cub\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := runLocalShim(nil, self, home, realBinDir+":/usr/bin", &buf); err != nil {
		t.Fatalf("runLocalShim with real cub: %v", err)
	}
	if !strings.Contains(buf.String(), "Real cub already installed") {
		t.Errorf("expected real cub guard message, got %q", buf.String())
	}
	if _, err := os.Lstat(shimPath); !os.IsNotExist(err) {
		t.Errorf("must not create shim when real cub exists on PATH")
	}

	// 6. Refuse to overwrite or remove a non-shim file at target path
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shimPath, []byte("#!/bin/sh\necho custom\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runLocalShim(nil, self, home, "/usr/bin", &buf); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Errorf("expected refusal to overwrite existing file, got %v", err)
	}
	if err := runLocalShim([]string{"--remove"}, self, home, "/usr/bin", &buf); err == nil || !strings.Contains(err.Error(), "refusing to remove") {
		t.Errorf("expected refusal to remove non-shim file, got %v", err)
	}
}

func TestPluginBinarySupportsSevenNounsMiniAndCoreForwarding(t *testing.T) {
	dir := t.TempDir()
	pluginBin := filepath.Join(dir, "confighub-plugin")
	if out, err := exec.Command("go", "build", "-o", pluginBin, "github.com/confighubai/confighub-mini-plugin/cmd/confighub-plugin").CombinedOutput(); err != nil {
		t.Fatalf("build confighub-plugin: %v\n%s", err, out)
	}

	emptyHome := filepath.Join(dir, "home")
	os.MkdirAll(emptyHome, 0o755)
	emptyCfg := filepath.Join(dir, "cubcfg")
	os.MkdirAll(emptyCfg, 0o755)
	workDir := filepath.Join(dir, "app")
	os.MkdirAll(workDir, 0o755)

	cleanEnv := []string{
		"HOME=" + emptyHome,
		"CUB_CONFIG=" + emptyCfg,
		"PATH=/nonexistent-empty-path",
		"NO_COLOR=1",
	}

	for _, tc := range []struct {
		name string
		bin  string
	}{
		{"confighub-plugin", pluginBin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Top-level --help
			cmd := exec.Command(tc.bin, "--help")
			cmd.Env = cleanEnv
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("--help failed: %v\n%s", err, out)
			}
			for _, want := range []string{"Zero Hub", "Local Hub", "Cloud Hub", "cub agent", "cub bundle"} {
				if !strings.Contains(string(out), want) {
					t.Errorf("--help missing %q:\n%s", want, out)
				}
			}

			// All 7 per-noun --help
			for _, noun := range CanonicalNouns() {
				cmd := exec.Command(tc.bin, noun, "--help")
				cmd.Env = cleanEnv
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%s --help failed: %v\n%s", noun, err, out)
				}
				if !strings.Contains(string(out), "cub "+noun+":") {
					t.Errorf("%s --help missing header:\n%s", noun, out)
				}
			}

			// Backwards-compatible mini --help still prints full miniHelp
			cmd = exec.Command(tc.bin, "mini", "--help")
			cmd.Env = cleanEnv
			out, err = cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("mini --help failed: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "cub mini install") {
				t.Errorf("mini --help missing legacy help:\n%s", out)
			}

			// --version, -v, and version print embedded version cleanly without error
			for _, vArgs := range [][]string{{"--version"}, {"-v"}, {"version"}} {
				cmd := exec.Command(tc.bin, vArgs...)
				cmd.Env = cleanEnv
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%v failed: %v\n%s", vArgs, err, out)
				}
				if !strings.Contains(string(out), Version) {
					t.Errorf("%v output %q missing version %q", vArgs, string(out), Version)
				}
			}

			// Live Zero Hub command through 6-noun syntax: agent card
			cmd = exec.Command(tc.bin, "agent", "card", "--dir", workDir)
			cmd.Env = cleanEnv
			out, err = cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("agent card failed: %v\n%s", err, out)
			}

			// Core cub command without real cub offers progressive open-source cub CLI install
			// and exits cleanly without installing when stdin is non-interactive.
			cmd = exec.Command(tc.bin, "space", "list")
			cmd.Env = cleanEnv
			out, err = cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("expected non-zero exit for space list without cub, got output: %s", out)
			}
			gotMissing := strings.TrimSpace(string(out))
			for _, want := range []string{"❯ cub space list", "full cub binary", "hub.confighub.com/cub/install.sh"} {
				if !strings.Contains(gotMissing, want) {
					t.Errorf("space list without cub missing %q:\ngot: %q", want, gotMissing)
				}
			}

			// Core cub command WITH a real cub on PATH echoes and forwards transparently
			fakePathDir := filepath.Join(dir, "fakepath-"+tc.name)
			os.MkdirAll(fakePathDir, 0o755)
			fakeCub := filepath.Join(fakePathDir, "cub")
			os.WriteFile(fakeCub, []byte("#!/bin/sh\necho \"FORWARDED: $*\"\n"), 0o755)
			cmd = exec.Command(tc.bin, "audit", "report", "SpaceChanges")
			cmd.Env = []string{
				"HOME=" + emptyHome,
				"CUB_CONFIG=" + emptyCfg,
				"PATH=" + fakePathDir + ":/usr/bin:/bin",
			}
			out, err = cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("audit forward failed: %v\n%s", err, out)
			}
			wantFwd := "❯ cub audit report SpaceChanges\nFORWARDED: audit report SpaceChanges"
			if got := strings.TrimSpace(string(out)); got != wantFwd {
				t.Errorf("forwarded output = %q, want %q", got, wantFwd)
			}
		})
	}

	// Symlinked as `cub` on PATH: running `cub space list` with NO other cub must NOT infinite loop
	shimDir := filepath.Join(dir, "shimbin")
	os.MkdirAll(shimDir, 0o755)
	shimCub := filepath.Join(shimDir, "cub")
	if err := os.Symlink(pluginBin, shimCub); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(shimCub, "space", "list")
	cmd.Env = []string{
		"HOME=" + emptyHome,
		"CUB_CONFIG=" + emptyCfg,
		"PATH=" + shimDir,
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit when shim cub has no real cub")
	}
	gotShim := strings.TrimSpace(string(out))
	for _, want := range []string{"❯ cub space list", "full cub binary", "hub.confighub.com/cub/install.sh"} {
		if !strings.Contains(gotShim, want) {
			t.Errorf("shim cub space list missing %q:\ngot: %q", want, gotShim)
		}
	}
}

func TestStandaloneCubNote(t *testing.T) {
	dir := t.TempDir()
	fakeCub := filepath.Join(dir, "cub")
	if err := os.WriteFile(fakeCub, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Standalone confighub with no cub on PATH gets the 1-line orientation note.
	if got := standaloneCubNote("/opt/homebrew/bin/confighub", "/nonexistent-dir"); !strings.Contains(got, `run "confighub agent setup"`) {
		t.Errorf("expected standalone note when cub missing from PATH, got %q", got)
	}
	// When cub IS on PATH, no extra note is added.
	if got := standaloneCubNote("/opt/homebrew/bin/confighub", dir); got != "" {
		t.Errorf("expected empty note when cub is on PATH, got %q", got)
	}
	// When invoked as cub directly, no extra note is added.
	if got := standaloneCubNote("/usr/local/bin/cub", "/nonexistent-dir"); got != "" {
		t.Errorf("expected empty note when invoked as cub, got %q", got)
	}
}

func TestDispatchCoreCubRespectsNoLocalHub(t *testing.T) {
	t.Setenv("CUB_NO_LOCAL_HUB", "1")
	var out bytes.Buffer
	err := dispatchCoreCubTo([]string{"server", "local", "up"}, &out)
	if err == nil || !strings.Contains(err.Error(), "CUB_NO_LOCAL_HUB=1") {
		t.Fatalf("expected CUB_NO_LOCAL_HUB=1 refusal for cub server local up, got err=%v", err)
	}
}
