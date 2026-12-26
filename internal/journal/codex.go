package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"strings"
)

// Codex runs the hooks in its own configuration, not those a plugin carries:
// Codex 0.163 lists plugin hooks as removed. CodexSetup is "cub mini
// codex-setup": it copies this program to a place of its own in Codex's home
// and adds the ConfigHub plugin's hooks to Codex's hooks.json, beside any hooks already
// there, so that Codex keeps the same record Claude Code does. The hooks name
// the copy, which stays where it is, so that Codex's approval of them, which is
// pinned to what they say, outlasts an update of the program.

// codexHook is the command every confighub-mini hook in Codex runs.
const codexHookArgs = " mini hook --codex || true"

// Codex accepts a denial but currently rejects a hook-driven ask decision and
// then continues the call. Keep the person's chosen ask level effective: stop
// the action and say that an approval prompt could not be requested here.
// Claude Code uses Hook directly and keeps its native approval prompt.
func CodexHook(in io.Reader, out io.Writer) {
	var response bytes.Buffer
	hookForClient(in, &response, true)
	if response.Len() == 0 {
		return
	}
	var reply map[string]any
	if json.Unmarshal(response.Bytes(), &reply) != nil {
		_, _ = out.Write(response.Bytes())
		return
	}
	specific, _ := reply["hookSpecificOutput"].(map[string]any)
	if specific["hookEventName"] == "PreToolUse" && specific["permissionDecision"] == "ask" {
		specific["permissionDecision"] = "deny"
		reason, _ := specific["permissionDecisionReason"].(string)
		specific["permissionDecisionReason"] = reason + "\nThe ConfigHub plugin stopped this action: Codex cannot show this hook's approval prompt. Run the action yourself, or choose another checks level from your terminal. The plugin has not granted approval."
		_ = json.NewEncoder(out).Encode(reply)
		return
	}
	_, _ = out.Write(response.Bytes())
}

// codexEvents are the events the ConfigHub plugin's hooks are for in Codex, and their
// matchers; they are those of the plugin's hooks/codex-hooks.json.
var codexEvents = []struct{ event, matcher string }{
	{"SessionStart", ""},
	{"UserPromptSubmit", ""},
	{"PreToolUse", "^(Bash|apply_patch|mcp__.*)$"},
	{"PostToolUse", "^(Bash|apply_patch|mcp__.*)$"},
	{"Stop", ""},
	{"SubagentStop", ""},
}

// CodexHome is Codex's home: CODEX_HOME, or ~/.codex.
func CodexHome() string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// CodexHooks is the plugin's hook document for a separately configured agent.
// The program is an existing trusted binary; no login or configuration is copied.
func CodexHooks(program string) map[string]any {
	doc := map[string]any{}
	setCodexHooks(doc, program, true)
	return doc
}

// CodexSetup adds the ConfigHub plugin's hooks to Codex, or with --remove takes them out.
func CodexSetup(args []string, w io.Writer) error {
	flags := words.NewFlags("codex-setup")
	remove := flags.Bool("remove", false, "take out the ConfigHub hooks, app workflow and program copy")
	dry := flags.Bool("dry-run", false, "say what would be done, and change nothing")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	home := CodexHome()
	program := filepath.Join(home, "confighub", "bin", "confighub")
	// Before the plugin was named confighub, codex-setup copied the program here.
	legacy := filepath.Join(home, "confighub-mini")
	hooksFile := filepath.Join(home, "hooks.json")
	doc := map[string]any{}
	if b, err := os.ReadFile(hooksFile); err == nil {
		if err := json.Unmarshal(b, &doc); err != nil {
			return fmt.Errorf("%s is not JSON Codex can read; it was left as it is: %w", hooksFile, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	changed := setCodexHooks(doc, program, !*remove)
	workflowErr := checkCodexWorkflow(home)
	if workflowErr != nil && !*remove {
		return workflowErr
	}
	if *dry {
		switch {
		case *remove:
			fmt.Fprintf(w, "Would take the ConfigHub plugin's hooks out of %s and remove %s. The app workflow in %s is removed only if unedited and owned by ConfigHub.\n", hooksFile, filepath.Dir(filepath.Dir(program)), workflowPath(home))
		default:
			fmt.Fprintf(w, "Would link this program at %s, add the ConfigHub plugin's hooks to %s beside any there, and install the app workflow in %s.\n", program, hooksFile, workflowPath(home))
		}
		return nil
	}
	if *remove {
		if workflowErr == nil {
			if err := removeCodexWorkflow(home); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(w, "Kept the personal or edited workflow in %s.\n", workflowPath(home))
		}
		switch {
		case changed && len(doc) == 0:
			// Nothing but the ConfigHub plugin's hooks was in it.
			if err := os.Remove(hooksFile); err != nil && !os.IsNotExist(err) {
				return err
			}
		case changed:
			if err := writeJSON(hooksFile, doc); err != nil {
				return err
			}
		}
		if err := os.RemoveAll(filepath.Dir(filepath.Dir(program))); err != nil {
			return err
		}
		if err := os.RemoveAll(legacy); err != nil {
			return err
		}
		fmt.Fprintf(w, "Took the ConfigHub plugin's hooks out of %s, and removed its program copy. Unedited ConfigHub workflow files were removed. The record already kept stays in %s; cub mini changes --forget removes a folder's.\n", hooksFile, Dir())
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	if err := copyProgram(self, program); err != nil {
		return err
	}
	if err := InstallCodexWorkflow(home, program); err != nil {
		return err
	}
	if err := os.RemoveAll(legacy); err != nil {
		return err
	}
	if err := writeJSON(hooksFile, doc); err != nil {
		return err
	}
	fmt.Fprintf(w, `the ConfigHub plugin's hooks are in %s, running %s.
The app workflow is in %s. Start a fresh session to discover it; ordinary app requests can use it without naming a skill.
Codex asks before it runs a hook it has not seen: open Codex in any folder and type /hooks to approve the ConfigHub plugin's, once.
From then on, Codex keeps a record of what it changes in configuration, and why, as Claude Code does with the plugin:
  %s mini changes            in a repository, what the latest session changed
  %s mini changes --why NAME  every recorded change to one value
To take it out again: %s mini codex-setup --remove
`, hooksFile, program, workflowPath(home), program, program, program)
	return nil
}

// setCodexHooks puts the ConfigHub plugin's hooks into a hooks.json document, in place of
// any confighub-mini hooks already there, or takes them out, and leaves every other
// hook as it is. It says whether the document changed.
func setCodexHooks(doc map[string]any, program string, add bool) bool {
	hooks, _ := doc["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	changed := false
	for _, ev := range codexEvents {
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
				"type": "command", "command": fmt.Sprintf("%q", program) + codexHookArgs, "timeout": timeout,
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

// isConfighubMiniGroup is whether a matcher group is confighub-mini's: its one hook runs
// confighub-mini's program, as codex-setup writes it.
func isConfighubMiniGroup(g any) bool {
	m, _ := g.(map[string]any)
	hs, _ := m["hooks"].([]any)
	if len(hs) != 1 {
		return false
	}
	h, _ := hs[0].(map[string]any)
	cmd, _ := h["command"].(string)
	for _, program := range []string{filepath.Join("confighub", "bin", "confighub"), filepath.Join("confighub-mini", "bin", "confighub-mini")} {
		for _, args := range []string{codexHookArgs, " mini hook || true"} {
			if strings.HasSuffix(cmd, program+`"`+args) {
				return true
			}
		}
	}
	return false
}

// stableBinaryTarget picks the cleanest durable symlink target for rawSelf:
//   - If invoked via `~/.local/bin/cub` symlinked to `~/.local/bin/confighub`,
//     prefer `confighub` so progressive downloads replacing `~/.local/bin/cub`
//     never break AI client hooks.
//   - If invoked via a Homebrew bin symlink (e.g. `/opt/homebrew/bin/confighub`
//     -> `/opt/homebrew/Cellar/...`), keep rawSelf so `brew upgrade` updates
//     every client automatically without dangling links.
func stableBinaryTarget(rawSelf string) string {
	target := strings.TrimSpace(rawSelf)
	if target == "" {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil || resolved == "" {
		return target
	}
	// Never pin into Homebrew's versioned Cellar directory.
	if strings.Contains(resolved, string(os.PathSeparator)+"Cellar"+string(os.PathSeparator)) {
		return target
	}
	// If invoked via the `cub` shim symlink pointing to sibling `confighub`,
	// point client hooks at `confighub` so upgrading `cub` keeps hooks intact.
	if filepath.Base(target) == "cub" && filepath.Base(resolved) != "cub" {
		return resolved
	}
	return target
}

func isEphemeralBinary(path string) bool {
	if path == "" {
		return true
	}
	clean := filepath.Clean(path)
	if strings.HasSuffix(clean, ".test") || strings.Contains(clean, "go-build") {
		return true
	}
	for _, prefix := range []string{os.TempDir(), "/tmp", "/private/tmp", "/var/folders"} {
		p := filepath.Clean(prefix)
		if p != "" && p != "/" && (clean == p || strings.HasPrefix(clean, p+string(os.PathSeparator))) {
			return true
		}
	}
	return false
}

// copyProgram installs `to` for an AI client's hook dir: for stable laptop
// installs (~/.local/bin/confighub, /opt/homebrew/bin/confighub, etc.) it
// creates a symlink so there is only ONE binary on disk (zero 3x 16 MB copies,
// cleaner MDM/Santa allowlisting, automatic upgrades). For ephemeral/test
// binaries (e.g. /tmp or go test), or if symlinking fails, it falls back to
// an atomic file copy.
func copyProgram(from, to string) error {
	target := stableBinaryTarget(from)
	if target == "" {
		return fmt.Errorf("cannot locate confighub binary")
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if absTarget, err1 := filepath.Abs(target); err1 == nil {
		if absTo, err2 := filepath.Abs(to); err2 == nil && absTarget == absTo {
			return nil
		}
	}
	if !isEphemeralBinary(target) {
		tmp := to + ".link.new"
		_ = os.Remove(tmp)
		if err := os.Symlink(target, tmp); err == nil {
			if err := os.Rename(tmp, to); err == nil {
				return nil
			}
			_ = os.Remove(tmp)
		}
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	tmp := to + ".new"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, to)
}

func writeJSON(path string, doc map[string]any) error {
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	perm := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		perm = fi.Mode().Perm()
	}
	return os.WriteFile(path, append(b, '\n'), perm)
}
