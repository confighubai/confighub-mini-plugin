package hub

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// cub plugin hook protocol environment variables (matches
// github.com/confighub/sdk/core/plugin).
const (
	cubPluginEnvHook            = "CUB_PLUGIN_HOOK"
	cubPluginEnvDir             = "CUB_PLUGIN_DIR"
	cubPluginManifestFileName   = "cub-plugin.yaml"
)

type cubPluginCommandSpec struct {
	Name    string
	Summary string
}

// cubPluginCommands lists the exact top-level `cub <noun> <verb>` nouns this
// plugin contributes when installed into `cub`. The two primary extras are
// `agent` (Free OSS Agents Tier) and `bundle` (OCI Config Bundles); `env`,
// `repo`, `local`, and `mini` remain registered as backwards-compatible aliases.
// Built-in `cub` nouns (variant, changeorder, inbox, unit, space, ...) and
// `secret` (owned by confighub/cub-secret) are intentionally omitted.
var cubPluginCommands = []cubPluginCommandSpec{
	{Name: "agent", Summary: "Free OSS Agents Tier: launch agents in a Space, lock settings, and push to Hub"},
	{Name: "bundle", Summary: "Build, verify, and inspect immutable OCI Config Bundles (K8s 1.36+)"},
	{Name: "env", Summary: "Stage, run, and share app environments (compatibility alias; see cub agent share/sandbox)"},
	{Name: "repo", Summary: "Attach hooks and adopt repository config (compatibility alias)"},
	{Name: "local", Summary: "Local Hub lifecycle & promotion helpers (compatibility alias; see cub server local / cub agent push)"},
	{Name: "mini", Summary: "Legacy ConfigHub local workflow prefix (compatibility alias)"},
}

// HandleCubPluginHook implements the `cub plugin install` / `cub plugin upgrade`
// self-description hook protocol. When CUB_PLUGIN_HOOK is set, it writes
// cub-plugin.yaml into CUB_PLUGIN_DIR and returns handled=true so main exits
// cleanly without running normal CLI dispatch.
func HandleCubPluginHook() (handled bool, err error) {
	if strings.TrimSpace(os.Getenv(cubPluginEnvHook)) == "" {
		return false, nil
	}
	dir := strings.TrimSpace(os.Getenv(cubPluginEnvDir))
	if dir == "" {
		return true, fmt.Errorf("%s is set but %s is empty", cubPluginEnvHook, cubPluginEnvDir)
	}
	entrypoint := filepath.Base(os.Args[0])
	if entrypoint == "" || entrypoint == "." || entrypoint == string(filepath.Separator) {
		entrypoint = "mini"
	}
	return true, writeCubPluginManifest(dir, entrypoint, Version)
}

// RenderCubPluginManifest renders the cub-plugin.yaml manifest declaring all
// non-colliding `cub <noun> <verb>` commands contributed by this plugin.
// Used both by the install/upgrade hook protocol and by cmd/package-plugin
// when building .tar.gz release archives for `cub plugin install`.
func RenderCubPluginManifest(entrypoint, version string) string {
	var b strings.Builder
	b.WriteString("name: mini\n")
	if v := strings.TrimSpace(version); v != "" {
		fmt.Fprintf(&b, "version: %s\n", v)
	}
	b.WriteString("commands:\n")
	for _, c := range cubPluginCommands {
		fmt.Fprintf(&b, "  - name: %s\n", c.Name)
		fmt.Fprintf(&b, "    summary: %q\n", c.Summary)
		fmt.Fprintf(&b, "    entrypoint: %s\n", entrypoint)
		fmt.Fprintf(&b, "    args: [%s]\n", c.Name)
	}
	return b.String()
}

func writeCubPluginManifest(dir, entrypoint, version string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating plugin directory: %w", err)
	}
	path := filepath.Join(dir, cubPluginManifestFileName)
	if err := os.WriteFile(path, []byte(RenderCubPluginManifest(entrypoint, version)), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", cubPluginManifestFileName, err)
	}
	return nil
}
