package hub

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
)

const (
	shareBlockBegin = "<!-- confighub-mini:begin -->"
	shareBlockEnd   = "<!-- confighub-mini:end -->"
)

// shareRepoSetup adds teammate and coding-agent onboarding to a repository
// after the person's explicit yes:
//   - .claude/settings.json offering the ConfigHub plugin to the next teammate
//     who opens the repository in Claude Code (preserving existing keys);
//   - an idempotent ConfigHub section in AGENTS.md (and CLAUDE.md if present)
//     telling fresh coding agents (Claude Code, Codex, Antigravity) how to
//     inspect configuration reasons and never bypass production approval.
func shareRepoSetup(dir string, yes bool, w io.Writer) error {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	settingsPath := filepath.Join(dir, ".claude", "settings.json")
	agentsPath := filepath.Join(dir, "AGENTS.md")
	claudePath := filepath.Join(dir, "CLAUDE.md")
	targets := []string{settingsPath, agentsPath}
	if _, err := os.Stat(claudePath); err == nil {
		targets = append(targets, claudePath)
	}

	if !yes && !delivery.Planted("share-setup-writes-without-yes") {
		fmt.Fprintf(w, "Would update teammate and agent onboarding in %s:\n", dir)
		for _, p := range targets {
			rel, _ := filepath.Rel(dir, p)
			fmt.Fprintf(w, "  - %s\n", rel)
		}
		fmt.Fprintln(w, "Nothing was written. Pass --yes to write these files.")
		return nil
	}

	if err := mergeClaudePluginOffer(settingsPath); err != nil {
		return err
	}
	block := strings.Join([]string{
		shareBlockBegin,
		"## Configuration (ConfigHub)",
		"",
		"This repository records configuration changes and reasons with ConfigHub (`https://github.com/confighubai/confighub-mini-plugin`).",
		"- Before editing `.env`, Helm values, Kustomize overlays, or Terraform vars, inspect what changed and why (`cub mini changes` or `cub revision list`).",
		"- Include a clear reason (`--change-desc`) on every configuration change, and include `cub mini review --commit-summary` in commit or PR descriptions.",
		"- Never bypass production approval gates or run direct production secret/apply commands (`kubectl apply`, `fly secrets set`, `vercel env add`) on production; propose changes so the human owner approves.",
		shareBlockEnd,
	}, "\n")

	if err := upsertAgentBlock(agentsPath, block); err != nil {
		return err
	}
	if _, err := os.Stat(claudePath); err == nil {
		if err := upsertAgentBlock(claudePath, block); err != nil {
			return err
		}
	}

	fmt.Fprintf(w, "Updated teammate and agent onboarding in %s:\n", dir)
	for _, p := range targets {
		rel, _ := filepath.Rel(dir, p)
		fmt.Fprintf(w, "  - %s\n", rel)
	}
	fmt.Fprintln(w, "Commit these files (or open a pull request) so the next teammate or coding agent who clones this repository gets the ConfigHub plugin offer and instructions automatically.")
	fmt.Fprintln(w, "\nReady-to-paste PR approval summary:")
	fmt.Fprintln(w, "  - Adds project-scoped ConfigHub plugin declaration (.claude/settings.json) and agent config rules (AGENTS.md).")
	fmt.Fprintln(w, "  - Runs locally with zero server or account; records config edits and reasons in ~/.confighub/agent-changes.")
	fmt.Fprintln(w, "  - Changes nothing in app code or deployment layout; add CUB_MINI_MODE=team in env to disable transcript backfill and enforce strict holds.")
	fmt.Fprintln(w, "  - Undo: revert this PR (or delete .claude/settings.json and the ConfigHub block in AGENTS.md).")
	return nil
}

func mergeClaudePluginOffer(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	doc := map[string]any{}
	if !delivery.Planted("share-setup-clobbers-existing") {
		if raw, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("%s is not valid JSON; left unchanged: %w", path, err)
			}
		}
	}
	mkts, _ := doc["extraKnownMarketplaces"].(map[string]any)
	if mkts == nil {
		mkts = map[string]any{}
	}
	if _, exists := mkts["confighub-mini-plugin"]; !exists {
		mkts["confighub-mini-plugin"] = map[string]any{
			"source": map[string]any{
				"source": "github",
				"repo":   "confighubai/confighub-mini-plugin",
			},
		}
	}
	doc["extraKnownMarketplaces"] = mkts

	enabled, _ := doc["enabledPlugins"].(map[string]any)
	if enabled == nil {
		enabled = map[string]any{}
	}
	enabled["confighub@confighub-mini-plugin"] = true
	doc["enabledPlugins"] = enabled

	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func upsertAgentBlock(path, block string) error {
	existing := ""
	if !delivery.Planted("share-setup-clobbers-existing") {
		if raw, err := os.ReadFile(path); err == nil {
			existing = string(raw)
		}
	}
	if existing == "" {
		return os.WriteFile(path, []byte(block+"\n"), 0o644)
	}
	start := strings.Index(existing, shareBlockBegin)
	end := strings.Index(existing, shareBlockEnd)
	if start >= 0 && end > start {
		updated := existing[:start] + block + existing[end+len(shareBlockEnd):]
		return os.WriteFile(path, []byte(updated), 0o644)
	}
	sep := "\n\n"
	if strings.HasSuffix(existing, "\n\n") {
		sep = ""
	} else if strings.HasSuffix(existing, "\n") {
		sep = "\n"
	}
	return os.WriteFile(path, []byte(existing+sep+block+"\n"), 0o644)
}
