package journal

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

var canonicalStacks = []string{
	"vercel",
	"fly",
	"cloudflare",
	"heroku",
	"stripe",
	"supabase",
	"openai",
	"resend",
	"flux",
	"argocd",
	"sveltos",
}

var stackAliases = map[string]string{
	"vercel":     "vercel",
	"fly":        "fly",
	"flyio":      "fly",
	"fly.io":     "fly",
	"cloudflare": "cloudflare",
	"cf":         "cloudflare",
	"wrangler":   "cloudflare",
	"heroku":     "heroku",
	"stripe":     "stripe",
	"supabase":   "supabase",
	"openai":     "openai",
	"resend":     "resend",
	"flux":       "flux",
	"fluxcd":     "flux",
	"argocd":     "argocd",
	"argo":       "argocd",
	"sveltos":    "sveltos",
}

var liveKeyRiskStacks = map[string]bool{
	"vercel":     true,
	"fly":        true,
	"cloudflare": true,
	"heroku":     true,
	"stripe":     true,
	"supabase":   true,
	"openai":     true,
	"resend":     true,
}

// SupportedStacks returns the canonical list of stack names supported by
// `cub agent connect` and `--with`.
func SupportedStacks() []string {
	out := make([]string, len(canonicalStacks))
	copy(out, canonicalStacks)
	return out
}

// NormalizeStack validates and canonicalizes a stack name (for example "cf" -> "cloudflare").
func NormalizeStack(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if canon, ok := stackAliases[s]; ok {
		return canon, nil
	}
	return "", fmt.Errorf("unsupported stack %q (supported: %s)", raw, strings.Join(canonicalStacks, ", "))
}

// IsLiveKeyRiskStack reports whether a stack commonly carries live production
// API/payment keys that should trigger safe test-mode key refusal by default.
func IsLiveKeyRiskStack(stack string) bool {
	return liveKeyRiskStacks[strings.ToLower(strings.TrimSpace(stack))]
}

// DefaultSpaceName returns the automatic durable Space name for cwd:
//  1. CONFIGHUB_SPACE from baseEnv (when valid)
//  2. .confighub-app marker in cwd (first non-empty line, sanitized)
//  3. Sanitized repo/project folder basename (fallback "default").
func DefaultSpaceName(cwd string, baseEnv []string) string {
	for i := len(baseEnv) - 1; i >= 0; i-- {
		if strings.HasPrefix(baseEnv[i], "CONFIGHUB_SPACE=") {
			if s := sanitizeSpaceSlug(strings.TrimPrefix(baseEnv[i], "CONFIGHUB_SPACE=")); s != "" {
				return s
			}
			break
		}
	}
	if raw, err := os.ReadFile(filepath.Join(cwd, ".confighub-app")); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if s := sanitizeSpaceSlug(line); s != "" {
				return s
			}
			break
		}
	}
	// Prefer the Git repository's main root basename (via --git-common-dir) so
	// sibling Git worktrees all share the exact same default Space name.
	if repoName := gitCommonRepoName(cwd); repoName != "" {
		if s := sanitizeSpaceSlug(repoName); s != "" {
			return s
		}
	}
	proj := Project(cwd)
	if proj != "" {
		if s := sanitizeSpaceSlug(filepath.Base(proj)); s != "" {
			return s
		}
	}
	if s := sanitizeSpaceSlug(filepath.Base(cwd)); s != "" {
		return s
	}
	return "default"
}

func gitCommonRepoName(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ""
	}
	common := filepath.Clean(strings.TrimSpace(string(out)))
	if common == "" {
		return ""
	}
	if filepath.Base(common) == ".git" {
		return filepath.Base(filepath.Dir(common))
	}
	return filepath.Base(common)
}

func sanitizeSpaceSlug(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	var b strings.Builder
	prevDash := false
	for _, r := range raw {
		isValid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if isValid {
			if r == '-' && b.Len() == 0 {
				continue
			}
			b.WriteRune(r)
			prevDash = r == '-'
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 120 {
			break
		}
	}
	s := strings.Trim(b.String(), "-._")
	if s == "" || !validLocalSpaceRe.MatchString(s) {
		return ""
	}
	return s
}

type spaceConnectionsDoc struct {
	Stacks []string `json:"stacks"`
}

func connectionsPath(project string) string {
	return filepath.Join(Dir(), key(project), "connections.json")
}

// ListSpaceConnections returns the durable stack connections recorded for the
// active Space (or project folder when no Space is active), sorted and deduplicated.
func ListSpaceConnections(project string) []string {
	seen := map[string]bool{}
	readFile := func(d string) {
		raw, err := os.ReadFile(filepath.Join(d, "connections.json"))
		if err != nil {
			return
		}
		var doc spaceConnectionsDoc
		if json.Unmarshal(raw, &doc) != nil {
			return
		}
		for _, s := range doc.Stacks {
			if canon, err := NormalizeStack(s); err == nil {
				seen[canon] = true
			}
		}
	}
	for _, wt := range siblingWorktrees(project) {
		wtDirs := worktreeJournalDirs(wt)
		for i := len(wtDirs) - 1; i >= 0; i-- {
			readFile(wtDirs[i])
		}
	}
	dirs := projectJournalDirs(project)
	for i := len(dirs) - 1; i >= 0; i-- {
		readFile(dirs[i])
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// AddSpaceConnections merges stacks into the durable Space connections file (0600)
// and returns the resulting sorted list.
func AddSpaceConnections(project string, stacks []string) ([]string, error) {
	seen := map[string]bool{}
	for _, existing := range ListSpaceConnections(project) {
		seen[existing] = true
	}
	for _, raw := range stacks {
		canon, err := NormalizeStack(raw)
		if err != nil {
			return nil, err
		}
		seen[canon] = true
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)

	p := connectionsPath(project)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(spaceConnectionsDoc{Stacks: out}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, append(raw, '\n'), 0o600); err != nil {
		return nil, err
	}
	return out, nil
}

// ClearSpaceConnections removes the durable Space connections file if present.
func ClearSpaceConnections(project string) error {
	p := connectionsPath(project)
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// DetectRepoStacks inspects filenames and .env key names in dir (read-only,
// never reading or returning secret values) to auto-detect stacks in use.
func DetectRepoStacks(dir string) []string {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	seen := map[string]bool{}
	hasPath := func(rel string) bool {
		_, err := os.Stat(filepath.Join(dir, rel))
		return err == nil
	}
	if hasPath("vercel.json") || hasPath(filepath.Join(".vercel", "project.json")) {
		seen["vercel"] = true
	}
	if hasPath("fly.toml") {
		seen["fly"] = true
	}
	if hasPath("wrangler.toml") || hasPath("wrangler.json") || hasPath("wrangler.jsonc") {
		seen["cloudflare"] = true
	}
	if hasPath("Procfile") {
		seen["heroku"] = true
	}
	if hasPath(filepath.Join("supabase", "config.toml")) {
		seen["supabase"] = true
	}
	if hasPath("flux-system") || hasPath("gotk-components.yaml") {
		seen["flux"] = true
	}
	if hasPath("argocd") {
		seen["argocd"] = true
	}
	if hasPath("sveltos") {
		seen["sveltos"] = true
	}

	// Inspect .env / .env.example / .env.local key names ONLY (never read values).
	for _, envName := range []string{".env", ".env.example", ".env.local", ".env.development"} {
		scanEnvKeyNames(filepath.Join(dir, envName), seen)
	}

	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func scanEnvKeyNames(path string, seen map[string]bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, _, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.ToUpper(strings.TrimSpace(k))
		switch {
		case strings.HasPrefix(k, "VERCEL_"):
			seen["vercel"] = true
		case strings.HasPrefix(k, "FLY_"):
			seen["fly"] = true
		case strings.HasPrefix(k, "CLOUDFLARE_") || strings.HasPrefix(k, "CF_"):
			seen["cloudflare"] = true
		case strings.HasPrefix(k, "HEROKU_"):
			seen["heroku"] = true
		case strings.HasPrefix(k, "STRIPE_"):
			seen["stripe"] = true
		case strings.HasPrefix(k, "SUPABASE_") || strings.HasPrefix(k, "NEXT_PUBLIC_SUPABASE_"):
			seen["supabase"] = true
		case strings.HasPrefix(k, "OPENAI_"):
			seen["openai"] = true
		case strings.HasPrefix(k, "RESEND_"):
			seen["resend"] = true
		}
	}
}
