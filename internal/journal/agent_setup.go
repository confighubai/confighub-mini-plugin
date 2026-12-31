package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// claudeHookEvents are the Claude Code hook events wired by `cub agent setup`
// when installing standalone CLI hooks (without requiring the marketplace bundle).
var claudeHookEvents = []struct{ event, matcher string }{
	{"SessionStart", ""},
	{"UserPromptSubmit", ""},
	{"PreToolUse", "^(Edit|Write|MultiEdit|Bash|mcp__.*)$"},
	{"PostToolUse", "^(Edit|Write|MultiEdit|Bash|Read|Grep|mcp__.*)$"},
	{"Stop", ""},
	{"SubagentStop", ""},
}

const claudeHookArgs = " mini hook || true"

// ClaudeHome returns Claude Code's config directory (CLAUDE_CONFIG_DIR or ~/.claude).
func ClaudeHome() string {
	if h := os.Getenv("CLAUDE_CONFIG_DIR"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// AgyPluginsDir returns Google Antigravity's plugins directory (~/.gemini/config/plugins).
func AgyPluginsDir() string {
	if h := os.Getenv("AGY_PLUGINS_DIR"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "config", "plugins")
}

// DetectedClients inspects which local coding assistants exist on this machine.
func DetectedClients() (hasClaude, hasCodex, hasAgy bool) {
	if _, err := os.Stat(ClaudeHome()); err == nil {
		hasClaude = true
	} else if _, err := exec.LookPath("claude"); err == nil {
		hasClaude = true
	}
	if _, err := os.Stat(CodexHome()); err == nil {
		hasCodex = true
	} else if _, err := exec.LookPath("codex"); err == nil {
		hasCodex = true
	}
	agyPlugins := AgyPluginsDir()
	agyRoot := filepath.Join(filepath.Dir(filepath.Dir(agyPlugins)), "antigravity") // ~/.gemini/antigravity
	if _, err := os.Stat(agyPlugins); err == nil {
		hasAgy = true
	} else if _, err := os.Stat(agyRoot); err == nil {
		hasAgy = true
	}
	return hasClaude, hasCodex, hasAgy
}

// WiredClients checks which local assistants currently have ConfigHub hooks wired.
func WiredClients() []string {
	var out []string
	if isClaudeWired(ClaudeHome()) {
		out = append(out, "Claude Code")
	}
	if isCodexWired(CodexHome()) {
		out = append(out, "Codex CLI")
	}
	if isAgyWired(AgyPluginsDir()) {
		out = append(out, "Google Antigravity")
	}
	return out
}

func isClaudeMarketplacePluginInstalled(claudeHome string) bool {
	if raw, err := os.ReadFile(filepath.Join(claudeHome, "settings.json")); err == nil {
		var doc map[string]any
		if json.Unmarshal(raw, &doc) == nil {
			if ep, ok := doc["enabledPlugins"].(map[string]any); ok {
				for _, id := range []string{"cub@confighub", "confighub@confighub"} {
					if v, ok := ep[id].(bool); ok && v {
						return true
					}
				}
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(claudeHome, "plugins", "installed_plugins.json")); err == nil {
		s := string(raw)
		if strings.Contains(s, "cub@confighub") || strings.Contains(s, "confighub@confighub") {
			return true
		}
	}
	return false
}

func isClaudeWired(claudeHome string) bool {
	if isClaudeMarketplacePluginInstalled(claudeHome) {
		return true
	}
	raw, err := os.ReadFile(filepath.Join(claudeHome, "settings.json"))
	if err != nil {
		return false
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	hooks, _ := doc["hooks"].(map[string]any)
	for _, v := range hooks {
		groups, _ := v.([]any)
		for _, g := range groups {
			if isConfighubMiniGroup(g) {
				return true
			}
		}
	}
	return false
}

func isCodexWired(codexHome string) bool {
	raw, err := os.ReadFile(filepath.Join(codexHome, "hooks.json"))
	if err != nil {
		return false
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	hooks, _ := doc["hooks"].(map[string]any)
	for _, v := range hooks {
		groups, _ := v.([]any)
		for _, g := range groups {
			if isConfighubMiniGroup(g) {
				return true
			}
		}
	}
	return false
}

func codexVerifiedPath() string {
	return filepath.Join(filepath.Dir(Dir()), "codex-hooks-verified")
}

// markCodexHooksVerified records that at least one live Codex CLI hook event
// has been trusted and executed by Codex (after the user approved /hooks).
func markCodexHooksVerified(now time.Time) {
	p := codexVerifiedPath()
	if _, err := os.Stat(p); err == nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// CodexHooksVerified reports whether Codex CLI hooks have actually fired on
// this machine or project (distinguishing installed-but-unapproved hooks from
// trusted, active hooks).
func CodexHooksVerified(project string) bool {
	if _, err := os.Stat(codexVerifiedPath()); err == nil {
		return true
	}
	if rec, ok := ReadActiveSession(project, 0, time.Now().UTC()); ok && rec.Harness == "codex" {
		return true
	}
	return false
}

func isAgyWired(pluginsDir string) bool {
	p := filepath.Join(pluginsDir, "confighub")
	if _, err := os.Stat(filepath.Join(p, "hooks.json")); err == nil {
		return true
	}
	return false
}

// AgentSetup auto-detects installed local coding assistants (Claude Code, Codex CLI,
// Google Antigravity) and wires lightweight ConfigHub CLI hooks for each, or with
// --remove takes out only ConfigHub's hooks cleanly while keeping history and
// unrelated user settings intact.
func AgentSetup(args []string, w io.Writer) error {
	flags := words.NewFlags("agent-setup")
	remove := flags.Bool("remove", false, "remove ConfigHub CLI hooks from detected assistants (preserves history & unrelated settings)")
	dry := flags.Bool("dry-run", false, "show what would be wired or removed without changing files")
	client := flags.String("client", "auto", "target assistant: auto (all detected), all, claude, codex, or agy")
	noTest := flags.Bool("no-test", false, "skip the 2-second local pre-write hold self-test after setup")
	team := flags.Bool("team", false, "print managed team/MDM policy exports (CUB_MINI_MODE=team, CUB_MINI_TIPS=0, CUB_NO_AUTO_DOWNLOAD=1)")
	if err := words.Parse(flags, args); err != nil {
		return err
	}

	target := strings.ToLower(strings.TrimSpace(*client))
	var wantClaude, wantCodex, wantAgy bool
	switch target {
	case "", "auto":
		wantClaude, wantCodex, wantAgy = DetectedClients()
		if !wantClaude && !wantCodex && !wantAgy {
			fmt.Fprintln(w, "No Claude Code, Codex CLI, or Google Antigravity directory detected yet.")
			fmt.Fprintln(w, "  - Standalone CLI commands (`cub agent story`, `cub agent lock`, `cub agent share`, `cub bundle`) work immediately.")
			fmt.Fprintln(w, "  - After installing an AI client, re-run `cub agent setup` (or pass `--client claude|codex|agy`).")
			if !*remove && !*dry {
				if rawSelf, err := os.Executable(); err == nil {
					if msg := ensureLocalCubLink(rawSelf); msg != "" {
						fmt.Fprintln(w, msg)
					}
				}
			}
			if *team {
				printTeamPolicyEnv(w)
			}
			return nil
		}
	case "all":
		wantClaude, wantCodex, wantAgy = true, true, true
	case "claude":
		wantClaude = true
	case "codex":
		wantCodex = true
	case "agy", "antigravity":
		wantAgy = true
	default:
		return fmt.Errorf("unknown --client %q (use auto, all, claude, codex, or agy)", *client)
	}

	rawSelf, err := os.Executable()
	if err != nil {
		return err
	}
	// Keep rawSelf (not EvalSymlinks) so copyProgram can link stable paths like
	// /opt/homebrew/bin/confighub without pinning into Homebrew's versioned Cellar.
	self := rawSelf

	var wired []string
	var removed []string

	if wantClaude {
		msg, did, err := setupClaudeHooks(self, *remove, *dry)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, msg)
		if did {
			if *remove {
				removed = append(removed, "Claude Code")
			} else {
				wired = append(wired, "Claude Code")
			}
		}
	}

	if wantCodex {
		var cArgs []string
		if *remove {
			cArgs = append(cArgs, "--remove")
		}
		if *dry {
			cArgs = append(cArgs, "--dry-run")
		}
		var cBuf bytes.Buffer
		if err := CodexSetup(cArgs, &cBuf); err != nil {
			return err
		}
		if *dry {
			fmt.Fprintf(w, "Codex CLI: %s", cBuf.String())
		} else if *remove {
			skillPath := filepath.Join(CodexHome(), "skills", "cub")
			hadSkill := false
			if _, serr := os.Stat(skillPath); serr == nil {
				hadSkill = true
				_ = os.RemoveAll(skillPath)
			}
			cMsg := strings.TrimSpace(cBuf.String())
			if hadSkill || (cMsg != "" && !strings.Contains(strings.ToLower(cMsg), "no confighub")) {
				fmt.Fprintf(w, "Codex CLI: removed hooks + cub skill from %s\n", filepath.Join(CodexHome(), "hooks.json"))
				removed = append(removed, "Codex CLI")
			} else {
				fmt.Fprintln(w, "Codex CLI: no ConfigHub hooks present")
			}
		} else {
			_ = writeCubSkillFile(filepath.Join(CodexHome(), "skills", "cub", "SKILL.md"))
			fmt.Fprintf(w, "Codex CLI: wired hooks + cub skill in %s (run /hooks once in Codex to approve)\n", shortHomePath(filepath.Join(CodexHome(), "hooks.json")))
			wired = append(wired, "Codex CLI")
		}
	}

	if wantAgy {
		msg, did, err := setupAgyHooks(self, *remove, *dry)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, msg)
		if did {
			if *remove {
				removed = append(removed, "Google Antigravity")
			} else {
				wired = append(wired, "Google Antigravity")
			}
		}
	}

	if *dry {
		if _, err := exec.LookPath("cub"); err != nil {
			fmt.Fprintln(w, "CLI: would symlink ~/.local/bin/cub -> "+rawSelf)
		}
		if *team {
			printTeamPolicyEnv(w)
		}
		return nil
	}
	if *remove {
		if len(removed) > 0 {
			for _, r := range removed {
				if r == "Codex CLI" {
					_ = os.Remove(codexVerifiedPath())
				}
			}
			fmt.Fprintf(w, "\nRemoved ConfigHub hooks from: %s. Your recorded history in %s and unrelated settings were kept.\n", strings.Join(removed, ", "), Dir())
		}
		return nil
	}

	// Ensure `cub` is available on ~/.local/bin/cub when no real `cub` binary is on PATH yet.
	// Prefer rawSelf (e.g. /opt/homebrew/bin/confighub) over the Cellar symlink target so brew upgrades never dangle.
	if msg := ensureLocalCubLink(rawSelf); msg != "" {
		fmt.Fprintln(w, msg)
	}

	// Arm the one-time quiet first-chat confirmation if not already shown.
	if len(wired) > 0 {
		hasClaude, hasCodex := false, false
		for _, c := range wired {
			if c == "Claude Code" {
				hasClaude = true
			}
			if c == "Codex CLI" {
				hasCodex = true
			}
		}
		notes := []string{}
		if hasClaude {
			notes = append(notes, "Claude Code / Desktop Code tab: /cub:story 3-agents")
		}
		if hasCodex {
			notes = append(notes, "Codex: run /hooks once to approve")
		}
		extra := ""
		if len(notes) > 0 {
			extra = " (" + strings.Join(notes, "; ") + ")"
		}
		fmt.Fprintf(w, "\nOpen a fresh chat in %s to activate hooks%s. Try now: cub agent story 3-agents · Remove anytime: cub agent setup --remove\n", strings.Join(wired, ", "), extra)
	}
	if *team {
		fmt.Fprintln(w)
		printTeamPolicyEnv(w)
	}
	if !*noTest {
		fmt.Fprintln(w)
		if err := AgentTest([]string{"--brief"}, w); err != nil {
			return err
		}
	}
	return nil
}

func printTeamPolicyEnv(w io.Writer) {
	fmt.Fprintln(w, "Team / Enterprise MDM policy exports (add to shell profile or MDM env):")
	fmt.Fprintln(w, "  export CUB_MINI_MODE=team             # strict production holds (never unlock on casual 'yes')")
	fmt.Fprintln(w, "  export CUB_MINI_TIPS=0                # disable upgrade/tip lines")
	fmt.Fprintln(w, "  export CUB_NO_AUTO_DOWNLOAD=1         # disable progressive CLI downloads")
	fmt.Fprintln(w, "  export CUB_NO_LOCAL_HUB=1             # enforce Cloud Hub only (disable laptop Local Hub)")
	fmt.Fprintln(w, "  export CUB_NO_RELAY=1                 # disable external env-share relay (localhost only)")
}

func setupClaudeHooks(self string, remove, dry bool) (string, bool, error) {
	home := ClaudeHome()
	if !remove && isClaudeMarketplacePluginInstalled(home) {
		return fmt.Sprintf("Claude Code: already wired via marketplace plugin (%s)", home), true, nil
	}
	settingsPath := filepath.Join(home, "settings.json")
	program := filepath.Join(home, "confighub", "bin", "confighub")
	doc := map[string]any{}
	if b, err := os.ReadFile(settingsPath); err == nil {
		if err := json.Unmarshal(b, &doc); err != nil {
			return "", false, fmt.Errorf("%s is not valid JSON; left untouched: %w", settingsPath, err)
		}
	} else if !os.IsNotExist(err) {
		return "", false, err
	}
	changed := setClaudeHooks(doc, program, !remove)
	if dry {
		if remove {
			return fmt.Sprintf("Claude Code: would remove ConfigHub hooks from %s and delete %s, %s, %s", settingsPath, filepath.Dir(filepath.Dir(program)), filepath.Join(home, "commands", "cub"), filepath.Join(home, "skills", "cub")), false, nil
		}
		return fmt.Sprintf("Claude Code: would link binary at %s, add CLI hooks to %s, write 9 /cub:* commands to %s, and write %s (leaving existing hooks intact)", program, settingsPath, filepath.Join(home, "commands", "cub"), filepath.Join(home, "skills", "cub", "SKILL.md")), false, nil
	}
	if remove {
		if changed {
			if err := writeJSON(settingsPath, doc); err != nil {
				return "", false, err
			}
		}
		_ = os.RemoveAll(filepath.Dir(filepath.Dir(program)))
		_ = os.RemoveAll(filepath.Join(home, "commands", "cub"))
		_ = os.RemoveAll(filepath.Join(home, "skills", "cub"))
		if isClaudeMarketplacePluginInstalled(home) {
			return "Claude Code: removed standalone hooks (marketplace plugin still active — uninstall with: claude plugin uninstall cub@confighub)", changed, nil
		}
		return fmt.Sprintf("Claude Code: removed hooks + /cub:* commands from %s", settingsPath), changed, nil
	}
	if err := copyProgram(self, program); err != nil {
		return "", false, err
	}
	if err := writeJSON(settingsPath, doc); err != nil {
		return "", false, err
	}
	_ = writeCubSlashCommands(filepath.Join(home, "commands", "cub"))
	_ = writeCubSkillFile(filepath.Join(home, "skills", "cub", "SKILL.md"))
	return fmt.Sprintf("Claude Code: wired hooks + /cub:* + cub skill in %s", shortHomePath(settingsPath)), true, nil
}

func shortHomePath(p string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" && strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

func ensureLocalCubLink(self string) string {
	if _, err := exec.LookPath("cub"); err == nil {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" || self == "" {
		return ""
	}
	binDir := filepath.Join(home, ".local", "bin")
	target := filepath.Join(binDir, "cub")
	// Overwrite dangling symlinks (e.g. after a Homebrew Cellar upgrade), but never touch an existing live binary.
	if _, err := os.Stat(target); err == nil {
		return ""
	}
	_ = os.Remove(target)
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return ""
	}
	if err := os.Symlink(self, target); err != nil {
		return ""
	}
	return "CLI: ~/.local/bin/cub ready (add to PATH: export PATH=\"$HOME/.local/bin:$PATH\")"
}

func writeCubSkillFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	const skillBody = `---
name: cub
description: >-
  ConfigHub (cub) durable operational memory for coding agents and the apps they build.
  Use whenever editing or reviewing .env, YAML, TOML, JSON/JSONC (wrangler.jsonc),
  or Kubernetes/Helm config, running sandboxes (nono, Coder, Daytona), sharing staging
  environments without pasting .env in Slack, or graduating local Spaces to Cloud Hub
  (cub auth login) or optional offline Local Hub (cub server local up).
---

# ConfigHub (` + "`cub`" + `) — Agent Onboarding & Complete Zero/Local Hub Reference

Always use **` + "`cub`" + `** commands (never type ` + "`confighub`" + ` on the CLI; in **Claude Code**, human-typed ` + "`/cub:*`" + ` slash commands are shortcuts — invoke ` + "`\"$CUB\" ...`" + ` directly from Bash yourself and surface the echoed ` + "`❯ cub ...`" + ` line).
**Unified ` + "`cub`" + ` resolution (Claude Desktop / Marketplace / Codex / CLI):** If ` + "`cub`" + ` is not on a GUI app's default PATH, resolve once via ` + "`CUB=\"$(command -v cub || for p in \"$HOME/.local/bin/cub\" \"$HOME/.confighub/bin/cub\" /opt/homebrew/bin/cub /usr/local/bin/cub; do [ -x \"$p\" ] && echo \"$p\" && break; done || echo \"${CONFIGHUB_PLUGIN_PROGRAM:-${CLAUDE_PLUGIN_ROOT:+$CLAUDE_PLUGIN_ROOT/bin/confighub}}\")\"`" + ` and invoke ` + "`\"$CUB\" ...`" + `.

## Hard Safety & Natural-Language Trigger Rules
1. **NEVER read ` + "`.env`" + `, ` + "`.env.local`" + `, ` + "`.env.production`" + `, or secret files directly** during evaluation or coding work (inspect filenames/key names only, or use redacted ` + "`cub agent card`" + ` / ` + "`cub agent why KEY --vercel preview`" + `). Never ask the user to paste ` + "`sk_*`" + `/` + "`whsec_*`" + ` into chat.
2. **Check active status (` + "`cub agent card`" + `):** Never treat a missing ` + "`.confighub-app`" + ` as "ConfigHub is OFF" — Zero Hub stores local Spaces outside Git in ` + "`~/.confighub/agent-changes/`" + `. If ` + "`○ OFF`" + `, tell the user to run ` + "`cub agent setup`" + ` and open a fresh chat (Claude Desktop **Code** tab); if ` + "`⛔ HALTED`" + `, ` + "`cub agent resume`" + ` clears it.
3. **Natural-language memory / pinning (*"Remember we keep X at Y"*, *"Don't touch X"*):** Do NOT store this only in ` + "`CLAUDE.md`" + ` or chat memory. Ensure ` + "`KEY`" + ` holds the desired value first, then enforce deterministically with ` + "`cub agent lock KEY --reason \"Keep at Y — WHY\"`" + ` (always pass the setting KEY name, never ` + "`KEY=VALUE`" + ` or a filename; lift with ` + "`cub agent unlock KEY`" + `).
4. **Config-only rollback / 3 AM incident (*"roll back ONLY config, keep my code"*):** Use ` + "`cub agent undo`" + ` **before** ` + "`git restore`" + ` / ` + "`git checkout`" + ` (Git resets are held on locked keys and discard good uncommitted config). Run ` + "`cub agent changes --summary --card`" + ` and ` + "`cub agent why <KEY>`" + ` (partial/suffix matching works). For **local uncommitted config edits**, run ` + "`cub agent undo --all-config --dry-run`" + ` (or ` + "`cub agent undo <KEY|FILE> --dry-run`" + ` — skips locked keys and committed HEAD values), show the preview, then run without ` + "`--dry-run`" + `. For **Hub production releases**, preview with ` + "`cub agent rollback APP --reason \"WHY\" --dry-run`" + `, then run without ` + "`--dry-run`" + ` to propose a ChangeOrder for owner ` + "`cub variant approve --change-order`" + `. Offer ` + "`cub agent lock`" + ` after rollback (or ` + "`cub agent halt`" + ` if runaway agents are active).
5. **Sharing a branch with a coworker/teammate without ` + "`.env`" + ` in Slack (NEVER use ` + "`/cub:staging`" + ` or ` + "`cub agent preview`" + ` for this!):** Run ` + "`cub agent share <app> --for <teammate> --mode test --proxy openai=OPENAI_API_KEY --max-requests 50 --dry-run`" + ` first (never run interactive ` + "`cub agent share`" + ` without ` + "`--dry-run`" + ` inside an agent tool call — it waits for owner TTY confirmation), then hand the owner their live command (with real repo/app/key names filled in, no placeholders) AND the teammate's zero-signup command: ` + "`curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh -s -- --no-setup && export PATH=\"$HOME/.local/bin:$PATH\" && cub agent join <invite-url> --as <teammate> -- npm run dev`" + `. Note plainly that in ` + "`--proxy`" + ` mode the relay holds the proxied key in RAM for the invite TTL (self-host via ` + "`--server`" + ` if preferred).
6. **Save repo guardrails for teammates on clone (*"save these locks/guardrails into the repo"*):** Run ` + "`cub agent starter --save`" + ` (no template name needed) to write ` + "`confighub.starter.yaml`" + ` exporting only explicitly locked/reasoned settings so teammates restore them via ` + "`cub agent starter apply`" + `.
7. **Always quote ` + "`❯ cub ...`" + ` and use real names:** Fill in real project/key/command names from the repo (avoid ` + "`<app>`" + `/` + "`<key>`" + ` placeholders) and quote the echoed ` + "`❯ cub ...`" + ` line and its concrete effect in your final reply. Always ask permission before promoting with ` + "`--yes`" + `.

## Agentic Documentation (Read These for Complete Context & Stack Runbooks)
- Developer introduction & 100% trigger-routed Markdown reading map: https://confighub.github.io/helm-expt/ai-agents/brief/intro.md
- Principles & product doctrine (U1–U3, A1–A8, Spaces/Variants/Sandboxes/Resources/Deploy): https://confighub.github.io/helm-expt/ai-agents/brief/principles.md
- Complete Zero Hub + Local Hub + Cloud Hub CLI Capability Atlas: https://confighub.github.io/helm-expt/ai-agents/brief/reference.md
- Capabilities, tiers, 6-context authority boundary, Inner/Outer loops & honest limits: https://confighub.github.io/helm-expt/ai-agents/brief/capabilities.md
- Stack runbooks: ` + "`brief/with/vercel-stripe.md`" + `, ` + "`brief/with/env-share.md`" + `, ` + "`brief/with/nono.md`" + `, ` + "`brief/with/coder.md`" + `
- Step 0 read-only safety rules & Consent Card: https://confighub.github.io/helm-expt/ai-agents/mini.md
- Top-level task router: https://confighub.github.io/helm-expt/ai-agents/llms.txt
- Selective Kubernetes/Helm/Bitnami/NVIDIA AICR Workshop handoff: https://confighub.github.io/helm-expt/site/llms.txt

## Canonical ` + "`cub`" + ` CLI Surface
- **Zero Hub (100% offline, MIT, Space outside Git at ` + "`~/.confighub/agent-changes/`" + `):**
  - Stories & testing: ` + "`cub agent story [3-agents|cold-handoff|rds-lock|prod-hold|share-env|sandbox|approval-gate|gitops-fleet|app-config|1..36] [--from-repo .] [--cli]`" + `, ` + "`cub agent test`" + `
  - Memory, locks & compare: ` + "`cub agent card [--guide]`" + `, ` + "`cub agent why <KEY> [--vercel production|preview|development]`" + `, ` + "`cub agent lock <KEY_NAME> --reason \"...\"`" + ` / ` + "`cub agent unlock <KEY_NAME>`" + ` (key name, never ` + "`KEY=VAL`" + ` or filename), ` + "`cub agent undo [--dry-run]`" + `, ` + "`cub agent changes [--export-md [diff.md]] [--verify] [--signing-key]`" + `
  - Safety, setup, MCP & GitOps: ` + "`cub agent setup [--team] [--dry-run] [--remove]`" + `, ` + "`cub agent halt [--agent NAME]`" + ` / ` + "`cub agent resume`" + ` (still enforced when ` + "`CUB_MINI_RECORD=0`" + `), ` + "`cub agent permissions [--read|--apply|--yes|--undo]`" + `, ` + "`cub agent checks [off|log|warn|repeats|ask]`" + `, ` + "`cub agent mcp`" + ` (read-only stdio MCP server for Cursor/Windsurf), ` + "`cub agent inventory [DIR]`" + `, ` + "`cub agent drift`" + `
  - Sandboxes, starters & sharing: ` + "`cub agent connect vercel stripe`" + `, ` + "`cub agent starter [list|NAME|--save|apply]`" + ` (19 starters + ` + "`confighub.starter.yaml`" + ` auto-detected on ` + "`SessionStart`" + `), ` + "`cub agent claude|codex|agy [--story SLUG] [--in nono|coder:WS|daytona:SB] [--with STACK]`" + `, ` + "`cub agent sandbox nono -- <cmd>`" + `, ` + "`cub agent share [--dry-run] --mode test --proxy ...`" + ` / ` + "`cub agent join`" + `
- **9 Human Slash Shortcuts in Claude Code:** ` + "`/cub:help`" + `, ` + "`/cub:story [SLUG|1..36] [--from-repo .]`" + `, ` + "`/cub:card`" + `, ` + "`/cub:lock <KEY>`" + `, ` + "`/cub:why <KEY>`" + `, ` + "`/cub:changes`" + `, ` + "`/cub:staging`" + `, ` + "`/cub:to-hub`" + `, ` + "`/cub:inventory`" + `
- **OCI Config Bundles preview (K8s 1.36+ ` + "`volumes[].image`" + `):** ` + "`cub bundle init|validate|build|inspect|podspec`" + `
- **Cloud Hub (` + "`cub auth login`" + `) & Optional Offline Local Hub (` + "`cub server local up`" + `, Apple Silicon Mac):** ` + "`cub agent push [--cloud|--local] [--apply-guards --guard-space S --guard-unit U]`" + `, ` + "`cub agent pull-locks [--space S]`" + ` (syncs Cloud Hub locks into local ` + "`<7 ms`" + ` hook cache on fresh Coder/Daytona containers), ` + "`cub agent preview [--set 'K=V'|--staging|--production|--from-live Friday|--status|--stop]`" + `, ` + "`cub agent adopt`" + `, ` + "`cub agent deliver [--compare]`" + `, ` + "`cub agent rollback --reason \"WHY\"`" + `, ` + "`cub agent require-approval`" + `, ` + "`cub agent reach <NAME>`" + `, ` + "`cub agent revoke <NAME>`" + `, ` + "`cub changeorder list`" + `, ` + "`cub variant approve --change-order BASE/ORDER [--tui|--gui|--web]`" + `, ` + "`cub secret list`" + `
`
	return os.WriteFile(path, []byte(skillBody), 0o644)
}

func writeCubSlashCommands(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	const cubExpr = "`CUB=\"$(command -v cub || for p in \"$HOME/.local/bin/cub\" \"$HOME/.confighub/bin/cub\" /opt/homebrew/bin/cub /usr/local/bin/cub \"$HOME/.claude/confighub/bin/confighub\"; do [ -x \"$p\" ] && echo \"$p\" && break; done)\"`"
	cmds := map[string]string{
		"help.md":      "---\ndescription: Show what ConfigHub can do in this repo\n---\nRun " + cubExpr + " then `\"$CUB\" agent card --guide` and present the output clearly.\n",
		"story.md":     "---\ndescription: Play an interactive AI-led ConfigHub story in an isolated /tmp Space (synthetic sample by default, or add --from-repo . for a secret-free /tmp copy of your own repo)\n---\nRun " + cubExpr + " then `\"$CUB\" agent story $ARGUMENTS --setup-only` (or `\"$CUB\" agent story` if no argument was given), read `.confighub-story.md` inside the created `/tmp` scratch directory, and guide the user live through the story using real `\"$CUB\" agent ...` commands without touching their real repository.\n",
		"card.md":      "---\ndescription: Show ConfigHub ON/OFF/HALTED status, tracked settings, and active locks\n---\nRun " + cubExpr + " then `\"$CUB\" agent card $ARGUMENTS` and present the output clearly.\n",
		"lock.md":      "---\ndescription: Lock a config setting key name against agent overwrites with a reason\n---\nRun " + cubExpr + " then `\"$CUB\" agent lock $ARGUMENTS` (expects a setting KEY name like `DB_MAX_CONNS`, not a filename; include `--reason \"...\"`) and show the echoed `❯ cub ...` line and result.\n",
		"why.md":       "---\ndescription: Explain why a config setting has its current value\n---\nRun " + cubExpr + " then `\"$CUB\" agent why $ARGUMENTS` (or `\"$CUB\" agent changes` if no key was given) and summarize the recorded reason concisely.\n",
		"changes.md":   "---\ndescription: Show recent recorded config changes and reasons\n---\nRun " + cubExpr + " then `\"$CUB\" agent changes $ARGUMENTS` and present the redacted summary.\n",
		"staging.md":   "---\ndescription: Preview or stage configuration in a Hub Space ONLY (do NOT use for sharing a branch with a coworker/teammate — use `cub agent share --dry-run` instead)\n---\nRun " + cubExpr + " then `\"$CUB\" agent preview $ARGUMENTS` (or guide the user through `\"$CUB\" agent push` if no Hub is active yet). If the person asked to share a branch or staging settings with a coworker/teammate without `.env`, do NOT run `preview` — use `\"$CUB\" agent share <app> --for <teammate> --mode test --proxy ... --dry-run` instead.\n",
		"to-hub.md":    "---\ndescription: Promote local Space decisions and locks to Cloud Hub or Local Hub\n---\nRun " + cubExpr + " then `\"$CUB\" agent push $ARGUMENTS` (dry-run by default; ask confirmation before passing `--yes`).\n",
		"inventory.md": "---\ndescription: Map Kustomize overlays, Helm releases, and Argo/Flux apps offline with zero cluster calls\n---\nRun " + cubExpr + " then `\"$CUB\" agent inventory $ARGUMENTS` (strictly offline read-only map; never read raw secret values from `.env*`).\n",
	}
	for name, body := range cmds {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func setClaudeHooks(doc map[string]any, program string, add bool) bool {
	hooks, _ := doc["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	changed := false
	for _, ev := range claudeHookEvents {
		groups, _ := hooks[ev.event].([]any)
		var kept []any
		for _, g := range groups {
			if isConfighubMiniGroup(g) {
				changed = true
				continue
			}
			kept = append(kept, g)
		}
		if add {
			timeout := 10
			if ev.event == "UserPromptSubmit" {
				timeout = 90
			}
			group := map[string]any{"hooks": []any{map[string]any{
				"type": "command", "command": fmt.Sprintf("%q", program) + claudeHookArgs, "timeout": timeout,
			}}}
			if ev.matcher != "" {
				group["matcher"] = ev.matcher
			}
			kept = append(kept, group)
			changed = true
		}
		if len(kept) == 0 {
			delete(hooks, ev.event)
		} else {
			hooks[ev.event] = kept
		}
	}
	if len(hooks) == 0 {
		delete(doc, "hooks")
	} else {
		doc["hooks"] = hooks
	}
	return changed
}

func setupAgyHooks(self string, remove, dry bool) (string, bool, error) {
	pluginsDir := AgyPluginsDir()
	pluginDir := filepath.Join(pluginsDir, "confighub")
	managedMarker := filepath.Join(pluginDir, ".managed-by-agent-setup")
	program := filepath.Join(pluginDir, "bin", "confighub")

	// Detect an existing symlink (e.g. cloned repo install) and never overwrite it.
	if fi, err := os.Lstat(pluginDir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if remove {
			if dry {
				return fmt.Sprintf("Google Antigravity: would remove symlink %s", pluginDir), false, nil
			}
			if err := os.Remove(pluginDir); err != nil {
				return "", false, err
			}
			return fmt.Sprintf("Google Antigravity: removed symlink %s", pluginDir), true, nil
		}
		return fmt.Sprintf("Google Antigravity: already wired via symlink (%s)", pluginDir), true, nil
	}

	if dry {
		if remove {
			return fmt.Sprintf("Google Antigravity: would remove managed hooks dir %s", pluginDir), false, nil
		}
		return fmt.Sprintf("Google Antigravity: would install hooks.json and binary in %s", pluginDir), false, nil
	}

	if remove {
		if _, err := os.Stat(managedMarker); err == nil {
			if err := os.RemoveAll(pluginDir); err != nil {
				return "", false, err
			}
			return fmt.Sprintf("Google Antigravity: removed hooks from %s", pluginDir), true, nil
		}
		if _, err := os.Stat(pluginDir); os.IsNotExist(err) {
			return "Google Antigravity: no ConfigHub hooks present", false, nil
		}
		return fmt.Sprintf("Google Antigravity: kept unmanaged %s (remove manually if desired)", pluginDir), false, nil
	}

	if err := copyProgram(self, program); err != nil {
		return "", false, err
	}
	cmd := fmt.Sprintf("%q mini hook --agy || true", program)
	hooksDoc := map[string]any{
		"hooks": map[string]any{
			"SessionStart":  []any{map[string]any{"command": cmd, "timeout": 30}},
			"PreInvocation": []any{map[string]any{"command": cmd, "timeout": 10}},
			"PreToolUse":    []any{map[string]any{"command": cmd, "timeout": 10}},
			"PostToolUse":   []any{map[string]any{"command": cmd, "timeout": 10}},
			"Stop":          []any{map[string]any{"command": cmd, "timeout": 10}},
		},
	}
	if err := writeJSON(filepath.Join(pluginDir, "hooks.json"), hooksDoc); err != nil {
		return "", false, err
	}
	metaDoc := map[string]any{
		"name":        "cub",
		"description": "ConfigHub (cub) local CLI hooks, durable config memory & pre-write holds",
	}
	if err := writeJSON(filepath.Join(pluginDir, "plugin.json"), metaDoc); err != nil {
		return "", false, err
	}
	_ = writeCubSkillFile(filepath.Join(pluginDir, "skills", "cub", "SKILL.md"))
	_ = os.WriteFile(managedMarker, []byte("managed by cub agent setup\n"), 0o600)
	return fmt.Sprintf("Google Antigravity: wired hooks + cub skill in %s", shortHomePath(pluginDir)), true, nil
}
