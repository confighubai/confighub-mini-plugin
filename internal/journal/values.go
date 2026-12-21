package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// A Value is one value that differs between two versions of a file. Old or New
// is empty when the value was added or taken out.
type Value struct {
	Path   string `json:"path"`
	Old    string `json:"old,omitempty"`
	New    string `json:"new,omitempty"`
	Hidden bool   `json:"hidden,omitempty"` // a credential: changed, and neither value kept
	Reason string `json:"reason,omitempty"` // why, when the agent was asked
	// Unknown: set by a command whose value was not on the command line,
	// as vercel env add reads it from a file.
	Unknown bool `json:"unknown,omitempty"`
	// Chose and Weighed are the agent's own words about the value, from the
	// turn that changed it: what it chose, and what it weighed or set aside.
	Chose   string `json:"chose,omitempty"`
	Weighed string `json:"weighed,omitempty"`
}

// isBackup says a file name is what an editor or sed -i.bak leaves beside the
// file it saved over: a copy of it as it was, not configuration of its own.
func isBackup(base string) bool {
	if strings.HasSuffix(base, "~") {
		return true
	}
	for _, ext := range []string{".bak", ".orig", ".old", ".rej", ".swp", ".swo", ".tmp"} {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	return false
}

// Kind says what a file is, in the words its users have for it, or "" when it
// is not configuration.
func Kind(path string, data []byte) string {
	base := strings.ToLower(filepath.Base(path))
	slash := filepath.ToSlash(path)
	switch {
	case lockFile[base], isBackup(base):
		return ""
	case base == "claude.md" || base == "agents.md" || base == ".mcp.json" || strings.Contains(slash, ".claude/agents/") ||
		strings.Contains(slash, ".claude/") && strings.HasPrefix(base, "settings") && isJSON(base):
		return "Agent configuration"
	case base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env"):
		return "Settings file"
	case base == "chart.yaml":
		return "Helm chart"
	case strings.HasPrefix(base, "values") && isYAML(base):
		return "Helm values"
	case base == "kustomization.yaml" || base == "kustomization.yml":
		return "Kustomize"
	case strings.HasPrefix(base, "docker-compose") || strings.HasPrefix(base, "compose."):
		return "Compose"
	case strings.Contains(slash, ".github/workflows/") && isYAML(base):
		return "GitHub Actions workflow"
	case (isYAML(base) || isJSON(base)) && nvkeFields(data):
		return "NVKE request"
	case isYAML(base):
		if bytes.Contains(data, []byte("apiVersion:")) && bytes.Contains(data, []byte("kind:")) {
			return "Kubernetes"
		}
		return "YAML"
	case isJSON(base):
		if isConfigJSON(slash, base, data) {
			return "JSON"
		}
	case strings.HasSuffix(base, ".tfvars"):
		return "Terraform variables"
	case strings.HasSuffix(base, ".tf"):
		return "Terraform"
	case base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") || strings.HasSuffix(base, ".dockerfile"):
		return "Dockerfile"
	case strings.HasSuffix(base, ".toml"), strings.HasSuffix(base, ".ini"), strings.HasSuffix(base, ".properties"),
		strings.HasSuffix(base, ".conf"), strings.HasSuffix(base, ".cfg"):
		return "Settings file"
	}
	return ""
}

var lockFile = map[string]bool{"package-lock.json": true, "yarn.lock": true, "pnpm-lock.yaml": true, "go.sum": true,
	"cargo.lock": true, "poetry.lock": true, "composer.lock": true, "gemfile.lock": true, "chart.lock": true}

// packageJSONBoilerplate are pure package metadata / dependency fields in
// package.json that are not application configuration settings.
var packageJSONBoilerplate = map[string]bool{
	"name": true, "version": true, "description": true, "main": true, "module": true,
	"type": true, "license": true, "author": true, "contributors": true, "private": true,
	"scripts": true, "dependencies": true, "devDependencies": true, "peerDependencies": true,
	"optionalDependencies": true, "bundledDependencies": true, "bundleDependencies": true,
	"overrides": true, "resolutions": true, "engines": true, "os": true, "cpu": true,
	"keywords": true, "repository": true, "homepage": true, "bugs": true, "funding": true,
	"files": true, "exports": true, "imports": true, "bin": true, "man": true,
	"directories": true, "workspaces": true, "packageManager": true, "sideEffects": true,
	"types": true, "typings": true, "publishConfig": true,
}

var configJSONFiles = map[string]bool{
	"config.json": true, "app-config.json": true, "app.config.json": true,
	"settings.json": true, "appsettings.json": true,
	"vercel.json": true, "now.json": true, "wrangler.json": true, "netlify.json": true,
	"railway.json": true, "render.json": true, "fly.json": true, "firebase.json": true,
	"supabase.json": true, "deno.json": true, "jsr.json": true, "bunfig.json": true,
	"turbo.json": true, "nx.json": true, "lerna.json": true, "rush.json": true,
	"tsconfig.json": true, "jsconfig.json": true, "babel.json": true, "babelrc.json": true,
	".babelrc.json": true, "eslintrc.json": true, ".eslintrc.json": true,
	"prettierrc.json": true, ".prettierrc.json": true, "biome.json": true,
	"jest.json": true, "vitest.json": true, "playwright.json": true, "cypress.json": true,
	"devcontainer.json": true, "launch.json": true, "tasks.json": true, "extensions.json": true,
	"renovate.json": true, "dependabot.json": true, "components.json": true,
	"manifest.json": true, "composer.json": true, "app.json": true, "project.json": true,
	"hooks.json": true, "features.json": true, "flags.json": true,
	"feature-flags.json": true, "feature_flags.json": true,
	"limits.json": true, "quotas.json": true, "routes.json": true, "routing.json": true,
	"redirects.json": true, "headers.json": true, "cors.json": true,
	"policies.json": true, "policy.json": true, "permissions.json": true, "rules.json": true,
	"alerts.json": true, "monitoring.json": true, "otel.json": true, "telemetry.json": true,
	"logging.json": true, "runtime.json": true, "env.json": true, "environment.json": true,
	"environments.json": true, "secrets.json": true, "defaults.json": true, "overrides.json": true,
	"production.json": true, "staging.json": true, "development.json": true,
	"local.json": true, "default.json": true, "prod.json": true, "dev.json": true,
}

var configJSONDirs = map[string]bool{
	"config": true, "configs": true, "conf": true, "settings": true, ".config": true,
	".devcontainer": true, ".vscode": true, ".github": true, ".vercel": true,
	"deploy": true, "infra": true, "k8s": true, "manifests": true,
	"helm": true, "charts": true, "overlays": true, "dashboards": true,
}

// isConfigJSON distinguishes actual configuration JSON files from arbitrary
// application data files (such as stalls.json, users.json, products.json) and
// top-level JSON arrays.
func isConfigJSON(slash, base string, data []byte) bool {
	if strings.HasSuffix(base, ".jsonc") {
		data = stripJSONC(data)
		base = strings.TrimSuffix(base, "c")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return false
	}
	if base == "package.json" {
		if len(trimmed) == 0 {
			return true
		}
		return hasPackageJSONConfig(trimmed)
	}
	if len(trimmed) > 0 && bytes.Contains(trimmed, []byte(`"apiVersion"`)) && bytes.Contains(trimmed, []byte(`"kind"`)) {
		return true
	}
	if configJSONFiles[base] {
		return true
	}
	stem := strings.TrimSuffix(base, ".json")
	switch {
	case strings.HasPrefix(stem, "config"),
		strings.HasSuffix(stem, ".config"), strings.HasSuffix(stem, "-config"), strings.HasSuffix(stem, "_config"),
		strings.HasSuffix(stem, ".cfg"), strings.HasSuffix(stem, ".conf"),
		strings.HasPrefix(stem, "settings"), strings.HasSuffix(stem, ".settings"),
		strings.HasSuffix(stem, "-settings"), strings.HasSuffix(stem, "_settings"),
		strings.HasPrefix(stem, "appsettings."),
		strings.HasPrefix(stem, "tsconfig."), strings.HasPrefix(stem, "jsconfig."),
		strings.HasPrefix(stem, "wrangler."), strings.HasPrefix(stem, "vercel."),
		strings.HasPrefix(stem, "features"), strings.HasSuffix(stem, "-features"),
		strings.HasPrefix(stem, "flags"), strings.HasSuffix(stem, "-flags"), strings.HasSuffix(stem, "_flags"),
		strings.HasPrefix(stem, ".env"), strings.HasPrefix(stem, "env."),
		strings.HasSuffix(stem, "-env"), strings.HasSuffix(stem, ".env"),
		strings.HasPrefix(stem, ".") && strings.HasSuffix(stem, "rc"):
		return true
	}
	dir := strings.ToLower(filepath.ToSlash(filepath.Dir(slash)))
	for _, seg := range strings.Split(dir, "/") {
		if configJSONDirs[seg] {
			return true
		}
	}
	return false
}

// hasPackageJSONConfig says whether a package.json object holds any top-level
// field outside pure package metadata (name, version, scripts, dependencies, etc.).
func hasPackageJSONConfig(data []byte) bool {
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return false
	}
	for k := range m {
		if !packageJSONBoilerplate[k] {
			return true
		}
	}
	return false
}

func isYAML(base string) bool {
	return strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml")
}

func isJSON(base string) bool {
	return strings.HasSuffix(base, ".json") || strings.HasSuffix(base, ".jsonc")
}

// stripJSONC removes // and /* */ comments and trailing commas before } or ]
// while preserving string literals verbatim, so JSONC files like wrangler.jsonc,
// deno.jsonc, and tsconfig.jsonc parse cleanly through encoding/json.
func stripJSONC(data []byte) []byte {
	// Pass 1: strip // and /* */ comments outside double-quoted strings.
	noComments := make([]byte, 0, len(data))
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			noComments = append(noComments, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			noComments = append(noComments, c)
			continue
		}
		if c == '/' && i+1 < len(data) && data[i+1] == '/' {
			i += 2
			for i < len(data) && data[i] != '\n' {
				i++
			}
			if i < len(data) && data[i] == '\n' {
				noComments = append(noComments, '\n')
			}
			continue
		}
		if c == '/' && i+1 < len(data) && data[i+1] == '*' {
			i += 2
			for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
				i++
			}
			if i+1 < len(data) {
				i++ // skip '/'
			}
			continue
		}
		noComments = append(noComments, c)
	}
	// Pass 2: strip trailing commas before } or ] outside double-quoted strings.
	out := make([]byte, 0, len(noComments))
	inString = false
	escaped = false
	for i := 0; i < len(noComments); i++ {
		c := noComments[i]
		if inString {
			out = append(out, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\r' || noComments[j] == '\n') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// Diff lists the values that differ between two versions of a file, with
// values that look like credentials hidden. It returns nil, false when the file
// cannot be read as values, and the caller then says only that it changed.
func Diff(path string, before, after []byte) ([]Value, bool) {
	a, ok1 := Flat(path, before)
	b, ok2 := Flat(path, after)
	if !ok1 || !ok2 {
		return nil, false
	}
	return Compare(a, b), true
}

// Flat reads a file as values, each named by its path, or returns false when
// the file cannot be read that way.
func Flat(path string, data []byte) (map[string]string, bool) {
	kind := Kind(path, data)
	lower := strings.ToLower(path)
	switch {
	case kind == "Agent configuration" && strings.HasSuffix(lower, ".md"):
		return nil, false
	case isJSON(lower):
		if strings.EqualFold(filepath.Base(path), "package.json") {
			return flatPackageJSON(data)
		}
		if strings.HasSuffix(lower, ".jsonc") {
			return flatJSON(stripJSONC(data))
		}
		return flatJSON(data)
	case isYAML(lower):
		return flatYAML(data)
	case strings.HasSuffix(lower, ".toml"), strings.HasSuffix(lower, ".ini"):
		return flatSectionLines(data, strings.HasSuffix(lower, ".ini"))
	case kind == "Settings file" || kind == "Terraform variables":
		return flatLines(data)
	}
	return nil, false
}

// credential stands in for a credential's value wherever values are kept.
const credential = "(credential)"

// Compare lists the values that differ, sorted by path, with credentials
// marked hidden rather than shown.
func Compare(a, b map[string]string) []Value {
	var out []Value
	for k, v := range b {
		if a[k] != v {
			out = append(out, Value{Path: k, Old: a[k], New: v})
		}
	}
	for k, v := range a {
		if _, there := b[k]; !there {
			out = append(out, Value{Path: k, Old: v})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	for i := range out {
		if Credential(out[i].Path, out[i].Old, out[i].New) || strings.HasPrefix(out[i].Old, credential) || strings.HasPrefix(out[i].New, credential) {
			out[i] = Value{Path: out[i].Path, Hidden: true}
		}
	}
	return out
}

var secretWord = regexp.MustCompile(`(?i)(pass(word|wd)?|secret|token|api[-_]?key|private[-_]?key|credential|auth|bearer|(^|[._])key$)`)

// Secret says whether a value's name marks it as a credential: a value under
// data or stringData in a Kubernetes Secret, and any value whose name suggests
// one. Its value is never written down, only that it changed.
func Secret(path string) bool {
	if strings.HasPrefix(path, "Secret/") && (strings.Contains(path, "/data.") || strings.Contains(path, "/stringData.")) {
		return true
	}
	return secretWord.MatchString(path)
}

// inURL finds a password written into an address, as in
// postgres://user:password@host/db or redis://:password@host, whatever the
// value is called.
var inURL = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s:/@]*:)([^\s@/]+)@`)

// inValue finds a credential given as one of the settings in a value, as in a
// connection string: host=db password=x, jdbc:...?user=a&password=x, or
// AccountName=a;AccountKey=x.
var inValue = regexp.MustCompile(`(?i)(?:^|[\s;&?,])(?:password|passwd|pwd|pass|secret|client[-_]?secret|token|access[-_]?token|api[-_]?key|access[-_]?key|account[-_]?key|shared[-_]?access[-_]?key|sig)\s*=\s*([^\s;&,'"]+)`)

// Credential says whether a value is, or holds, a credential: by its name, by
// a password written into an address or a connection string, or by the form
// of a known kind of token.
func Credential(path string, values ...string) bool {
	if Secret(path) {
		return true
	}
	for _, v := range values {
		if inURL.MatchString(v) || inValue.MatchString(v) || knownToken.MatchString(v) || loginPair(path, v) {
			return true
		}
	}
	return false
}

var (
	loginName = regexp.MustCompile(`(?i)login|userinfo|basic`)
	userPass  = regexp.MustCompile(`^[^\s:/@]+:[^\s/@]{4,}$`)
)

// loginPair says whether a value is a user and password, as user:password,
// under a name that says it is a login, such as SMTP_LOGIN.
func loginPair(path, v string) bool {
	return loginName.MatchString(path) && userPass.MatchString(v)
}

// notCopied stands in a file's copy for a value that looks like a credential.
const notCopied = "not-copied-it-looks-like-a-credential"

// MaskCredentials is a file's text with every value that is, or holds, a
// credential put in place of notCopied, and the names of those values, so
// that a copy of the file, as a hub keeps it, holds no credential the record
// would not hold either.
func MaskCredentials(name string, data []byte) ([]byte, []string) {
	values, ok := Flat(name, data)
	if !ok {
		return data, nil
	}
	text := string(data)
	var masked []string
	for k, v := range values {
		var secrets []string
		switch {
		case (Secret(k) || loginPair(k, v)) && len(v) >= 4:
			secrets = append(secrets, v)
		default:
			for _, m := range inURL.FindAllStringSubmatch(v, -1) {
				secrets = append(secrets, m[2])
			}
			for _, m := range inValue.FindAllStringSubmatch(v, -1) {
				secrets = append(secrets, m[1])
			}
			secrets = append(secrets, knownToken.FindAllString(v, -1)...)
		}
		hit := false
		for _, s := range secrets {
			if len(s) >= 4 && strings.Contains(text, s) {
				text, hit = strings.ReplaceAll(text, s, notCopied), true
			}
		}
		if hit {
			masked = append(masked, k)
		}
	}
	sort.Strings(masked)
	return []byte(text), masked
}

func flatPackageJSON(data []byte) (map[string]string, bool) {
	out := map[string]string{}
	if len(bytes.TrimSpace(data)) == 0 {
		return out, true
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return nil, false
	}
	filtered := make(map[string]any, len(m))
	for k, v := range m {
		if !packageJSONBoilerplate[k] {
			filtered[k] = v
		}
	}
	flatten("", filtered, out)
	return out, true
}

func flatJSON(data []byte) (map[string]string, bool) {
	out := map[string]string{}
	if len(bytes.TrimSpace(data)) == 0 {
		return out, true
	}
	var v any
	if json.Unmarshal(data, &v) != nil {
		return nil, false
	}
	if m, ok := v.(map[string]any); ok && flattenNVKE(m, out) {
		return out, true
	}
	flatten("", v, out)
	return out, true
}

// flatYAML reads every document in a YAML file. A Kubernetes resource's values
// are named after the resource, so two Deployments in one file stay apart.
func flatYAML(data []byte) (map[string]string, bool) {
	out := map[string]string{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var v any
		err := dec.Decode(&v)
		if err == io.EOF {
			return out, true
		}
		if err != nil {
			return nil, false
		}
		prefix := ""
		if m, ok := v.(map[string]any); ok {
			if flattenNVKE(m, out) {
				continue
			}
			if kind, _ := m["kind"].(string); kind != "" {
				name := ""
				if md, ok := m["metadata"].(map[string]any); ok {
					name, _ = md["name"].(string)
				}
				prefix = kind + "/" + name + "/"
			}
		}
		flatten(prefix, v, out)
	}
}

func flatten(prefix string, v any, out map[string]string) {
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 && prefix != "" {
			out[strings.TrimSuffix(prefix, ".")] = "{}"
		}
		for k, x := range t {
			flatten(join(prefix, quoteKey(k)), x, out)
		}
	case []any:
		if len(t) == 0 && prefix != "" {
			out[prefix] = "[]"
		}
		for i, x := range t {
			// Items with a name, such as containers or env, are named by it, so
			// adding one does not make every later item look changed.
			key := fmt.Sprint(i)
			if m, ok := x.(map[string]any); ok {
				if n, ok := m["name"].(string); ok && n != "" {
					key = n
				}
			}
			flatten(prefix+"["+key+"]", x, out)
		}
	case nil:
		out[prefix] = "null"
	default:
		out[prefix] = fmt.Sprint(t)
	}
}

// quoteKey puts a key in quotes when it holds what separates the parts of a
// value's name, as a label key such as app.kubernetes.io/version does.
func quoteKey(k string) string {
	if strings.ContainsAny(k, `./[]"`) {
		return `"` + strings.ReplaceAll(strings.ReplaceAll(k, `\`, `\\`), `"`, `\"`) + `"`
	}
	return k
}

func join(prefix, key string) string {
	if prefix == "" || strings.HasSuffix(prefix, "/") {
		return prefix + key
	}
	return prefix + "." + key
}

// flatLines reads KEY=VALUE and KEY: VALUE lines, as in env, properties, ini
// and tfvars files; an ini section names the keys under it.
func flatLines(data []byte) (map[string]string, bool) {
	out := map[string]string{}
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.Trim(line, "[]") + "."
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		i := strings.IndexAny(line, "=:")
		if i <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:i])
		v := strings.Trim(strings.TrimSpace(line[i+1:]), `"'`)
		out[section+k] = v
	}
	return out, sc.Err() == nil
}

// stripInlineComment removes a trailing # (and for INI, ;) comment outside
// single- or double-quoted strings so TOML/INI values like `max_conns = 50 # cap`
// parse as "50" rather than "50 # cap".
func stripInlineComment(s string, allowSemicolon bool) string {
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' || (allowSemicolon && c == ';') {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

// flatSectionLines reads TOML and INI files with [section] tables and inline
// comments stripped outside quotes.
func flatSectionLines(data []byte, isINI bool) (map[string]string, bool) {
	out := map[string]string{}
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || (isINI && line[0] == ';') || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			header := stripInlineComment(line, isINI)
			if strings.HasPrefix(header, "[") && strings.HasSuffix(header, "]") {
				sec := strings.TrimSpace(strings.Trim(header, "[]"))
				if sec != "" {
					section = sec + "."
				} else {
					section = ""
				}
				continue
			}
		}
		sep := "="
		if isINI {
			sep = "=:"
		}
		i := strings.IndexAny(line, sep)
		if i <= 0 {
			continue
		}
		k := strings.Trim(strings.TrimSpace(line[:i]), `"'`)
		rawVal := stripInlineComment(line[i+1:], isINI)
		v := strings.Trim(rawVal, `"'`)
		if k != "" {
			out[section+k] = v
		}
	}
	return out, sc.Err() == nil
}
