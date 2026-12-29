package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

func assertMaxWidth(t *testing.T, label, s string, maxCols int) {
	t.Helper()
	for i, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, "doc: https://") {
			continue // Unwrapped clickable URL intentionally printed outside the box.
		}
		w := card.VisibleWidth(line)
		if w > maxCols {
			t.Errorf("%s line %d exceeded %d cols (got %d): %q", label, i+1, maxCols, w, line)
		}
	}
}

func TestAgentStoryListAndInspectWidth(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"list"},
		{"list", "--all"},
		{"inspect", "3-agents"},
		{"inspect", "28"},
		{"inspect", "vercel"},
	} {
		var out bytes.Buffer
		if err := AgentStory(args, strings.NewReader(""), &out, &out); err != nil {
			t.Fatalf("AgentStory(%v) error: %v", args, err)
		}
		assertMaxWidth(t, fmt.Sprintf("story %v", args), out.String(), 88)
	}
}

func TestAgentStoryAllFlagshipsCLIAndSetupOnly(t *testing.T) {
	for _, s := range flagshipStories {
		t.Run(s.Slug, func(t *testing.T) {
			// 1. --cli --json executes real hooks and verifies every act passes.
			var out bytes.Buffer
			if err := AgentStory([]string{s.Slug, "--cli", "--json"}, strings.NewReader(""), &out, &out); err != nil {
				t.Fatalf("story %s --cli --json failed: %v\n%s", s.Slug, err, out.String())
			}
			var rep storyRunReport
			if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
				t.Fatalf("unmarshal %s report: %v\n%s", s.Slug, err, out.String())
			}
			if !rep.OK {
				t.Fatalf("story %s report not OK: %+v", s.Slug, rep)
			}
			if len(rep.Acts) < 2 {
				t.Fatalf("story %s expected >=2 acts, got %d", s.Slug, len(rep.Acts))
			}
			for _, a := range rep.Acts {
				if !a.Passed {
					t.Errorf("story %s act %d (%s) failed: %s", s.Slug, a.Act, a.Title, a.Outcome)
				}
			}
			if len(rep.HooksVerified) == 0 {
				t.Errorf("story %s expected >=1 verified hook/check", s.Slug)
			}

			// 2. Human-readable --cli card stays <=88 cols.
			var human bytes.Buffer
			if err := AgentStory([]string{s.Slug, "--cli"}, strings.NewReader(""), &human, &human); err != nil {
				t.Fatalf("story %s --cli human failed: %v", s.Slug, err)
			}
			assertMaxWidth(t, "story "+s.Slug+" --cli", human.String(), 88)

			// 3. --setup-only prepares isolated scratch repo + .confighub-story.md.
			setupDir := filepath.Join(t.TempDir(), "setup-"+s.Slug)
			var setupOut bytes.Buffer
			if err := AgentStory([]string{s.Slug, "--setup-only", "--dir", setupDir, "--json"}, strings.NewReader(""), &setupOut, &setupOut); err != nil {
				t.Fatalf("story %s --setup-only failed: %v", s.Slug, err)
			}
			var setupRep storyRunReport
			if err := json.Unmarshal(setupOut.Bytes(), &setupRep); err != nil {
				t.Fatalf("unmarshal setup report: %v", err)
			}
			if _, err := os.Stat(filepath.Join(setupRep.Workspace, ".confighub-story.md")); err != nil {
				t.Fatalf("story %s missing .confighub-story.md: %v", s.Slug, err)
			}
			if s.Slug == "3-agents" {
				for _, wt := range []string{"wt-claude", "wt-codex", "wt-antigravity"} {
					p := setupRep.Worktrees[wt]
					if p == "" {
						t.Fatalf("3-agents missing worktree %s", wt)
					}
					if _, err := os.Stat(filepath.Join(p, "deploy-config.yaml")); err != nil {
						t.Fatalf("3-agents worktree %s missing deploy-config.yaml: %v", wt, err)
					}
				}
			}
			if s.Slug == "cold-handoff" {
				for _, wt := range []string{"wt-agent-a", "wt-agent-b"} {
					p := setupRep.Worktrees[wt]
					if p == "" {
						t.Fatalf("cold-handoff missing worktree %s", wt)
					}
					if _, err := os.Stat(filepath.Join(p, "fleet", "eu-west-1.yaml")); err != nil {
						t.Fatalf("cold-handoff worktree %s missing fleet/eu-west-1.yaml: %v", wt, err)
					}
				}
				if len(rep.Acts) < 5 {
					t.Fatalf("cold-handoff expected >=5 acts (4-layer side-by-side proof), got %d", len(rep.Acts))
				}
			}
		})
	}
}

func TestAgentStory4LayerAliasAndSideBySideProof(t *testing.T) {
	spec, _, err := resolveStory("4-layer")
	if err != nil || spec.Slug != "cold-handoff" {
		t.Fatalf("expected 4-layer alias to resolve to cold-handoff, got spec=%+v err=%v", spec, err)
	}
	var out bytes.Buffer
	if err := AgentStory([]string{"4-layer", "--cli", "--dir", filepath.Join(t.TempDir(), "four-layer")}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatalf("cub agent story 4-layer --cli failed: %v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"Sandbox 1 deleted",
		"HTTP 403 Forbidden",
		"Git+CLAUDE.md baseline: 0/3 caught",
		"ConfigHub Space: 3/3 caught",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected 4-layer proof output to contain %q, got:\n%s", want, text)
		}
	}
}

func TestAgentStoryAll36FieldStoriesAnd5Tools(t *testing.T) {
	walkthroughDir := filepath.Join("..", "..", "examples", "walkthroughs")

	// Verify all 36 numbered stories resolve by bare number 1..36 and run --cli.
	for n := 1; n <= 36; n++ {
		numStr := fmt.Sprintf("%d", n)
		t.Run("story-"+numStr, func(t *testing.T) {
			spec, _, err := resolveStory(numStr)
			if err != nil {
				t.Fatalf("resolveStory(%q) failed: %v", numStr, err)
			}
			if spec.Number != n {
				t.Fatalf("resolveStory(%q) returned number %d, want %d", numStr, spec.Number, n)
			}
			if spec.WalkthroughFile == "" {
				t.Fatalf("story %d missing WalkthroughFile", n)
			}
			if _, err := os.Stat(filepath.Join(walkthroughDir, spec.WalkthroughFile)); err != nil {
				t.Fatalf("story %d WalkthroughFile %q not found in examples/walkthroughs: %v", n, spec.WalkthroughFile, err)
			}
			var out bytes.Buffer
			if err := AgentStory([]string{numStr, "--cli", "--json"}, strings.NewReader(""), &out, &out); err != nil {
				t.Fatalf("story %s --cli failed: %v\n%s", numStr, err, out.String())
			}
			var rep storyRunReport
			if err := json.Unmarshal(out.Bytes(), &rep); err != nil || !rep.OK {
				t.Fatalf("story %s report invalid/not OK: err=%v rep=%+v", numStr, err, rep)
			}
		})
	}

	// Verify all 5 tool walkthroughs resolve and run --cli.
	for _, toolSlug := range []string{
		"tool-inventory",
		"tool-nono-daytona",
		"tool-plugin",
		"tool-cub-mini",
		"tool-record-pr-hub",
	} {
		t.Run(toolSlug, func(t *testing.T) {
			spec, _, err := resolveStory(toolSlug)
			if err != nil {
				t.Fatalf("resolveStory(%q) failed: %v", toolSlug, err)
			}
			if _, err := os.Stat(filepath.Join(walkthroughDir, spec.WalkthroughFile)); err != nil {
				t.Fatalf("tool %s WalkthroughFile %q missing: %v", toolSlug, spec.WalkthroughFile, err)
			}
			var out bytes.Buffer
			if err := AgentStory([]string{toolSlug, "--cli", "--json"}, strings.NewReader(""), &out, &out); err != nil {
				t.Fatalf("tool %s --cli failed: %v", toolSlug, err)
			}
			var rep storyRunReport
			if err := json.Unmarshal(out.Bytes(), &rep); err != nil || !rep.OK {
				t.Fatalf("tool %s report not OK: %+v", toolSlug, rep)
			}
		})
	}
}

func TestAgentStoryAll18Starters(t *testing.T) {
	all, err := loadBuiltinStarters()
	if err != nil {
		t.Fatalf("loadBuiltinStarters: %v", err)
	}
	if len(all) < 18 {
		t.Fatalf("expected >=18 built-in starters, got %d", len(all))
	}
	for _, m := range all {
		t.Run("starter-"+m.Starter, func(t *testing.T) {
			var out bytes.Buffer
			if err := AgentStory([]string{m.Starter, "--cli", "--json"}, strings.NewReader(""), &out, &out); err != nil {
				t.Fatalf("story %s --cli failed: %v\n%s", m.Starter, err, out.String())
			}
			var rep storyRunReport
			if err := json.Unmarshal(out.Bytes(), &rep); err != nil || !rep.OK {
				t.Fatalf("story %s report not OK: err=%v rep=%+v", m.Starter, err, rep)
			}
			if rep.Starter != m.Starter {
				t.Errorf("expected starter %q, got %q", m.Starter, rep.Starter)
			}
		})
	}
	// Also test overlaying a starter onto an existing flagship story via --starter.
	var overlayOut bytes.Buffer
	if err := AgentStory([]string{"rds-lock", "--starter", "nextjs-vercel", "--cli", "--json"}, strings.NewReader(""), &overlayOut, &overlayOut); err != nil {
		t.Fatalf("rds-lock --starter nextjs-vercel failed: %v", err)
	}
	var overlayRep storyRunReport
	if err := json.Unmarshal(overlayOut.Bytes(), &overlayRep); err != nil || !overlayRep.OK || overlayRep.Starter != "nextjs-vercel" {
		t.Fatalf("overlay report unexpected: %+v", overlayRep)
	}
}

func TestAgentStoryAll11Services(t *testing.T) {
	stacks := journal.SupportedStacks()
	if len(stacks) < 11 {
		t.Fatalf("expected >=11 supported stacks, got %d: %v", len(stacks), stacks)
	}
	for _, st := range stacks {
		t.Run("service-"+st, func(t *testing.T) {
			// 1. Standalone story by service name (resolves via starter or service journey).
			var out bytes.Buffer
			if err := AgentStory([]string{st, "--cli", "--json"}, strings.NewReader(""), &out, &out); err != nil {
				t.Fatalf("story %s --cli failed: %v\n%s", st, err, out.String())
			}
			var rep storyRunReport
			if err := json.Unmarshal(out.Bytes(), &rep); err != nil || !rep.OK {
				t.Fatalf("story %s report not OK: %+v", st, rep)
			}

			// 2. Composed via --with <stack> on prod-hold.
			var withOut bytes.Buffer
			if err := AgentStory([]string{"prod-hold", "--with", st, "--cli", "--json"}, strings.NewReader(""), &withOut, &withOut); err != nil {
				t.Fatalf("prod-hold --with %s --cli failed: %v", st, err)
			}
			var withRep storyRunReport
			if err := json.Unmarshal(withOut.Bytes(), &withRep); err != nil || !withRep.OK {
				t.Fatalf("prod-hold --with %s report not OK: %+v", st, withRep)
			}
			found := false
			for _, got := range withRep.Stacks {
				if got == st {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("prod-hold --with %s missing stack in %v", st, withRep.Stacks)
			}
		})
	}
}

func TestAgentStoryAll3SandboxesAndAgentRunComposition(t *testing.T) {
	sandboxes := []string{"nono", "daytona:dev-box", "coder:agent-2"}
	for _, sb := range sandboxes {
		t.Run("sandbox-"+sb, func(t *testing.T) {
			// 1. Compose with 3-agents + multiple --with stacks in --cli mode.
			var out bytes.Buffer
			if err := AgentStory([]string{"3-agents", "--in", sb, "--with", "vercel,stripe", "--cli", "--json"}, strings.NewReader(""), &out, &out); err != nil {
				t.Fatalf("3-agents --in %s --cli failed: %v\n%s", sb, err, out.String())
			}
			var rep storyRunReport
			if err := json.Unmarshal(out.Bytes(), &rep); err != nil || !rep.OK {
				t.Fatalf("3-agents --in %s report not OK: %+v", sb, rep)
			}
			if rep.Sandbox != sb {
				t.Errorf("expected sandbox %q, got %q", sb, rep.Sandbox)
			}

			// 2. Compose via `cub agent claude|codex|agy --story <slug> --in <sb> --dry-run`.
			for _, tool := range []string{"claude", "codex", "agy"} {
				var dryOut bytes.Buffer
				if err := AgentRun([]string{tool, "--story", "rds-lock", "--in", sb, "--with", "vercel", "--dry-run"}, strings.NewReader(""), &dryOut, &dryOut); err != nil {
					t.Fatalf("AgentRun %s --story rds-lock --in %s --dry-run failed: %v", tool, sb, err)
				}
				got := dryOut.String()
				if !strings.Contains(got, sb) || !strings.Contains(got, "rds-lock") {
					t.Errorf("unexpected dry-run output for %s --in %s:\n%s", tool, sb, got)
				}
				assertMaxWidth(t, tool+" --story --in "+sb, got, 88)
			}
		})
	}
}

func TestAgentStoryAILedLauncherForClaudeCodexAgy(t *testing.T) {
	origLook := agentRunLookPath
	origExec := agentRunExec
	defer func() {
		agentRunLookPath = origLook
		agentRunExec = origExec
	}()
	agentRunLookPath = func(file string) (string, error) {
		return "/mock/bin/" + file, nil
	}

	for _, tool := range []string{"claude", "codex", "agy"} {
		t.Run(tool, func(t *testing.T) {
			var gotBin string
			var gotArgs, gotEnv []string
			agentRunExec = func(bin string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
				gotBin = bin
				gotArgs = append([]string(nil), args...)
				gotEnv = append([]string(nil), env...)
				return nil
			}
			var out, errBuf bytes.Buffer
			if err := AgentRun([]string{tool, "--story", "3-agents", "--with", "vercel"}, strings.NewReader(""), &out, &errBuf); err != nil {
				t.Fatalf("AgentRun %s --story 3-agents failed: %v", tool, err)
			}
			if gotBin != "/mock/bin/"+tool {
				t.Errorf("bin = %q, want /mock/bin/%s", gotBin, tool)
			}
			if envLookup(gotEnv, "CONFIGHUB_SPACE") != "story-3-agents" {
				t.Errorf("CONFIGHUB_SPACE = %q, want story-3-agents", envLookup(gotEnv, "CONFIGHUB_SPACE"))
			}
			if !strings.Contains(envLookup(gotEnv, "CUB_MINI_CHANGES_DIR"), ".story-changes") {
				t.Errorf("expected isolated CUB_MINI_CHANGES_DIR, got %q", envLookup(gotEnv, "CUB_MINI_CHANGES_DIR"))
			}
			if !strings.HasSuffix(envLookup(gotEnv, "PWD"), "wt-claude") {
				t.Errorf("expected PWD to end with wt-claude, got %q", envLookup(gotEnv, "PWD"))
			}
			joined := strings.Join(gotArgs, " ")
			if !strings.Contains(joined, "ConfigHub Story Guide") {
				t.Errorf("expected story director prompt in args, got %v", gotArgs)
			}
			if tool == "agy" {
				hasInteractive := false
				for _, a := range gotArgs {
					if a == "-i" {
						hasInteractive = true
						break
					}
				}
				if !hasInteractive {
					t.Errorf("agy story launch must pass -i for interactive prompt, got %v", gotArgs)
				}
			}
			assertMaxWidth(t, "ai banner "+tool, errBuf.String(), 88)
		})
	}
}

func TestAgentStoryErrorAndFuzzyHint(t *testing.T) {
	var out bytes.Buffer
	err := AgentStory([]string{"3-agnts"}, strings.NewReader(""), &out, &out)
	if err == nil {
		t.Fatal("expected error for misspelled story '3-agnts'")
	}
	if !strings.Contains(err.Error(), `did you mean "3-agents"`) {
		t.Errorf("expected fuzzy hint for 3-agents, got: %v", err)
	}
}

func TestNounRouterResolvesAgentStory(t *testing.T) {
	route, err := ResolveNoun([]string{"agent", "story", "3-agents", "--cli"})
	if err != nil {
		t.Fatalf("ResolveNoun(agent story) error: %v", err)
	}
	if route.Kind != RouteMini || len(route.MiniArgs) < 3 || route.MiniArgs[0] != "agent-story" {
		t.Fatalf("unexpected route: %+v", route)
	}
}

func TestAgentStoryFromRepoSecretExclusionRedactionAndHolds(t *testing.T) {
	src := t.TempDir()
	// Secret files that MUST NEVER be read or copied into /tmp.
	mustWrite := func(rel, body string) {
		t.Helper()
		full := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	liveEnvSecret := "sk_" + "live_MUST_NEVER_COPY_12345"
	inlineSecret := "sk_" + "live_INLINE_LEAK_67890"
	mustWrite(".env", "STRIPE_KEY="+liveEnvSecret+"\nDB_MAX_CONNS=50\n")
	mustWrite(".env.local", "SECRET_TOKEN=local_secret_999\n")
	mustWrite("prod.key", "-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----\n")
	mustWrite("service-secret.yaml", "api_key: supersecret\n")
	// Safe config file containing both a real operational knob and an accidental inline secret.
	mustWrite("deploy-config.yaml", "service: billing\nmax_connections: 40\nstripe_token: "+inlineSecret+"\napi_password: supersecret123\n")
	mustWrite(".env.example", "CACHE_TTL_SEC=30\nAPI_KEY=your_key_here\n")

	// 1. Setup-only verifies zero secrets copied or leaked, and real knob selected.
	outDir := filepath.Join(t.TempDir(), "rehearse-3agents")
	var setupBuf bytes.Buffer
	if err := AgentStory([]string{"3-agents", "--from-repo", src, "--setup-only", "--dir", outDir, "--json"}, strings.NewReader(""), &setupBuf, &setupBuf); err != nil {
		t.Fatalf("3-agents --from-repo --setup-only failed: %v\n%s", err, setupBuf.String())
	}
	var setupRep storyRunReport
	if err := json.Unmarshal(setupBuf.Bytes(), &setupRep); err != nil {
		t.Fatalf("unmarshal setup report: %v", err)
	}
	if setupRep.Rehearsal == nil {
		t.Fatalf("expected non-nil Rehearsal info: %+v", setupRep)
	}
	if setupRep.Rehearsal.SkippedSecret != 4 {
		t.Errorf("SkippedSecret = %d, want 4", setupRep.Rehearsal.SkippedSecret)
	}
	if setupRep.Rehearsal.Redactions < 2 {
		t.Errorf("expected >=2 inline redactions, got %d", setupRep.Rehearsal.Redactions)
	}
	if setupRep.Rehearsal.TargetFile != "deploy-config.yaml" || setupRep.Rehearsal.TargetKey != "max_connections" {
		t.Errorf("unexpected target: file=%q key=%q", setupRep.Rehearsal.TargetFile, setupRep.Rehearsal.TargetKey)
	}
	// Walk every file created under outDir: verify zero secret filenames and zero secret values leaked!
	_ = filepath.WalkDir(outDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		base := d.Name()
		if base == ".env" || base == ".env.local" || base == "prod.key" || base == "service-secret.yaml" {
			t.Errorf("secret file leaked into rehearsal dir: %s", p)
		}
		if strings.Contains(p, "/.git/") {
			return nil
		}
		raw, _ := os.ReadFile(p)
		s := string(raw)
		for _, forbidden := range []string{liveEnvSecret, inlineSecret, "supersecret123", "local_secret_999"} {
			if strings.Contains(s, forbidden) {
				t.Errorf("secret value %q leaked into %s", forbidden, p)
			}
		}
		return nil
	})

	// 2. --cli mode verifies real Codex + Antigravity PreToolUse holds on user's copied deploy-config.yaml!
	var cliBuf bytes.Buffer
	if err := AgentStory([]string{"3-agents", "--from-repo", src, "--cli", "--json"}, strings.NewReader(""), &cliBuf, &cliBuf); err != nil {
		t.Fatalf("3-agents --from-repo --cli failed: %v\n%s", err, cliBuf.String())
	}
	var cliRep storyRunReport
	if err := json.Unmarshal(cliBuf.Bytes(), &cliRep); err != nil || !cliRep.OK {
		t.Fatalf("3-agents --from-repo --cli not OK: err=%v rep=%+v", err, cliRep)
	}
	if len(cliRep.HooksVerified) < 2 {
		t.Errorf("expected both codex + agy rehearsal holds, got %v", cliRep.HooksVerified)
	}

	// 3. Human-readable --cli card on rds-lock --from-repo stays <=88 cols and mentions secret-free copy.
	var humanBuf bytes.Buffer
	if err := AgentStory([]string{"rds-lock", "--from-repo", src, "--cli"}, strings.NewReader(""), &humanBuf, &humanBuf); err != nil {
		t.Fatalf("rds-lock --from-repo --cli failed: %v", err)
	}
	if !strings.Contains(humanBuf.String(), "secret-free rehearsal copy") {
		t.Errorf("expected clear mode banner in human output:\n%s", humanBuf.String())
	}
	assertMaxWidth(t, "rds-lock --from-repo --cli", humanBuf.String(), 88)

	// 4. Empty source dir falls back gracefully without crashing.
	emptySrc := t.TempDir()
	var emptyBuf bytes.Buffer
	if err := AgentStory([]string{"rds-lock", "--from-repo", emptySrc, "--cli", "--json"}, strings.NewReader(""), &emptyBuf, &emptyBuf); err != nil {
		t.Fatalf("rds-lock --from-repo empty dir failed: %v", err)
	}
	var emptyRep storyRunReport
	if err := json.Unmarshal(emptyBuf.Bytes(), &emptyRep); err != nil || !emptyRep.OK || emptyRep.Rehearsal == nil || emptyRep.Rehearsal.FallbackNote == "" {
		t.Fatalf("expected clean fallback note for empty repo, got %+v", emptyRep)
	}

	// 5. AgentRun composition: `cub agent claude --story 3-agents --from-repo <src> --dry-run`.
	var dryBuf bytes.Buffer
	if err := AgentRun([]string{"claude", "--story", "3-agents", "--from-repo", src, "--dry-run"}, strings.NewReader(""), &dryBuf, &dryBuf); err != nil {
		t.Fatalf("AgentRun claude --story 3-agents --from-repo --dry-run failed: %v", err)
	}
	if !strings.Contains(dryBuf.String(), "secret-free rehearsal copy") {
		t.Errorf("expected secret-free rehearsal mode in dry-run:\n%s", dryBuf.String())
	}
	assertMaxWidth(t, "claude --story --from-repo --dry-run", dryBuf.String(), 88)
}
