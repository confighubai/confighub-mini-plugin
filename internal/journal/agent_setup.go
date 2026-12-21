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
)

// claudeHookEvents are the Claude Code hook events wired by `cub agent setup`
// when installing standalone CLI hooks (without requiring the marketplace bundle).
var claudeHookEvents = []struct{ event, matcher string }{
	{"SessionStart", ""},
	{"UserPromptSubmit", ""},
	{"PreToolUse", "^(Edit|Write|MultiEdit|Bash|mcp__.*)$"},
	{"PostToolUse", "^(Edit|Write|MultiEdit|Bash|mcp__.*)$"},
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
	agyBase := filepath.Dir(filepath.Dir(AgyPluginsDir())) // ~/.gemini
	if _, err := os.Stat(AgyPluginsDir()); err == nil {
		hasAgy = true
	} else if _, err := os.Stat(agyBase); err == nil {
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
				if v, ok := ep["confighub@confighub"].(bool); ok && v {
					return true
				}
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(claudeHome, "plugins", "installed_plugins.json")); err == nil {
		if strings.Contains(string(raw), "confighub@confighub") {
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
	if err := words.Parse(flags, args); err != nil {
		return err
	}

	target := strings.ToLower(strings.TrimSpace(*client))
	var wantClaude, wantCodex, wantAgy bool
	switch target {
	case "", "auto":
		wantClaude, wantCodex, wantAgy = DetectedClients()
		// Preserve historical default: if nothing is detected yet, wire Codex so
		// `confighub agent setup` behaves deterministically on fresh machines.
		if !wantClaude && !wantCodex && !wantAgy {
			wantCodex = true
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

	self, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}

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
			fmt.Fprintf(w, "Codex CLI: removed hooks from %s\n", filepath.Join(CodexHome(), "hooks.json"))
			removed = append(removed, "Codex CLI")
		} else {
			fmt.Fprintf(w, "Codex CLI: wired hooks in %s (open codex and run /hooks once to approve)\n", filepath.Join(CodexHome(), "hooks.json"))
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
		return nil
	}
	if *remove {
		if len(removed) > 0 {
			fmt.Fprintf(w, "\nRemoved ConfigHub hooks from: %s. Your recorded history in %s and unrelated settings were kept.\n", strings.Join(removed, ", "), Dir())
		}
		return nil
	}

	// Arm the one-time quiet first-chat confirmation if not already shown.
	if len(wired) > 0 {
		fmt.Fprintf(w, "\nOpen a fresh chat to activate hooks. Remove anytime: confighub agent setup --remove\n")
	}
	if !*noTest {
		fmt.Fprintln(w)
		if err := AgentTest([]string{"--brief"}, w); err != nil {
			return err
		}
	}
	return nil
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
			return fmt.Sprintf("Claude Code: would remove ConfigHub hooks from %s and delete %s", settingsPath, filepath.Dir(filepath.Dir(program))), false, nil
		}
		return fmt.Sprintf("Claude Code: would copy binary to %s and add CLI hooks to %s (leaving existing hooks intact)", program, settingsPath), false, nil
	}
	if remove {
		if changed {
			if err := writeJSON(settingsPath, doc); err != nil {
				return "", false, err
			}
		}
		_ = os.RemoveAll(filepath.Dir(filepath.Dir(program)))
		if isClaudeMarketplacePluginInstalled(home) {
			return "Claude Code: removed standalone hooks (marketplace plugin still active — uninstall with: claude plugin uninstall confighub@confighub)", changed, nil
		}
		return fmt.Sprintf("Claude Code: removed hooks from %s", settingsPath), changed, nil
	}
	if err := copyProgram(self, program); err != nil {
		return "", false, err
	}
	if err := writeJSON(settingsPath, doc); err != nil {
		return "", false, err
	}
	return fmt.Sprintf("Claude Code: wired hooks in %s", settingsPath), true, nil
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
			"PostInvocation": []any{map[string]any{"command": cmd, "timeout": 10}},
		},
	}
	if err := writeJSON(filepath.Join(pluginDir, "hooks.json"), hooksDoc); err != nil {
		return "", false, err
	}
	metaDoc := map[string]any{
		"name":        "confighub",
		"description": "ConfigHub local CLI hooks (durable config memory & pre-write holds)",
	}
	if err := writeJSON(filepath.Join(pluginDir, "plugin.json"), metaDoc); err != nil {
		return "", false, err
	}
	_ = os.WriteFile(managedMarker, []byte("managed by confighub agent setup\n"), 0o600)
	return fmt.Sprintf("Google Antigravity: wired hooks in %s", pluginDir), true, nil
}
