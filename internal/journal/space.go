package journal

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var validLocalSpaceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ActiveSpace returns the sanitized ConfigHub Space name from CONFIGHUB_SPACE,
// or empty when running in default folder-scoped mode. In Zero Hub mode, a
// Space scopes durable config memory, decision reasons, and field locks across
// local config files (.env, TOML, YAML, JSON/JSONC, tfvars) and across separate
// worktrees or sandboxes attached to that Space.
func ActiveSpace() string {
	s := strings.TrimSpace(os.Getenv("CONFIGHUB_SPACE"))
	if s == "" || !validLocalSpaceRe.MatchString(s) {
		return ""
	}
	return s
}

// SpaceKey returns the directory key under Dir() for a named local Space.
func SpaceKey(space string) string {
	return "space-" + space
}

// LocalConfigFiles returns the filenames of tracked local configuration files
// (such as .env, pyproject.toml, config.toml, wrangler.jsonc, config.yaml,
// docker-compose.yml, values.yaml) present at the root of project. It inspects
// filenames only and never reads secret values.
func LocalConfigFiles(project string) []string {
	entries, err := os.ReadDir(project)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if isLocalConfigFilename(name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func isLocalConfigFilename(name string) bool {
	if isBackup(name) {
		return false
	}
	low := strings.ToLower(name)
	if low == ".env" || strings.HasPrefix(low, ".env.") {
		return true
	}
	if low == "package-lock.json" || low == "pnpm-lock.yaml" || low == "yarn.lock" || low == "cargo.lock" || low == "go.sum" {
		return false
	}
	switch filepath.Ext(low) {
	case ".toml", ".yaml", ".yml", ".jsonc", ".tfvars", ".ini", ".properties":
		return true
	}
	switch low {
	case "config.json", "app-config.json", "appsettings.json", "wrangler.json", "vercel.json", "fly.toml":
		return true
	}
	return false
}

// spaceStorageDir returns the canonical directory for the active Space, if set.
func spaceStorageDir() string {
	if sp := ActiveSpace(); sp != "" {
		return filepath.Join(Dir(), SpaceKey(sp))
	}
	return ""
}
