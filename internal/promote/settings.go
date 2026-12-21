package promote

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// setting is one value an app reads at start, and where it was found. A setting
// the code reads with no value given anywhere has Value "" and NoValue set.
type setting struct {
	Key, Value, From string
	NoValue          bool
}

// sharedEnvFiles are the dotenv files every copy of an app starts from, the
// most telling first: a value in one wins over the same key in those after
// it. The local files come before .env because Next.js and Vite read them
// that way when the app runs on a laptop.
var sharedEnvFiles = []string{"app.env", ".env.development.local", ".env.local", ".env.development", ".env"}

// copyEnvFiles are the dotenv files that hold one copy's own values.
var copyEnvFiles = []string{".env.staging", ".env.stage", ".env.production", ".env.prod", ".env.live"}

// AppEnvFiles are the dotenv files whose presence makes a folder an app's:
// /confighub:staging connects such a folder, and arrival starts a hub for
// it. adopt reads each of them, so the two lists cannot drift apart. .env
// comes first, as the one most people know.
func AppEnvFiles() []string {
	out := []string{".env"}
	for _, f := range append(append([]string{}, sharedEnvFiles...), copyEnvFiles...) {
		// Planted, a folder whose settings are only in a framework's local
		// file is taken for no app's.
		local := f == ".env.local" || strings.HasPrefix(f, ".env.development")
		if f == ".env" || local && delivery.Planted("local-env-unread") {
			continue
		}
		out = append(out, f)
	}
	return out
}

// The files an app's settings are written in, the most telling first: a value
// in one wins over the same key in those after it.
var settingFiles = append(append([]string{}, sharedEnvFiles...), "docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml", ".env.example", ".env.sample", ".env.template")

var (
	envKey = `([A-Z][A-Z0-9_]*)`
	// A default given in the code, quoted or a bare number or word.
	literal   = `(?:"([^"\n]*)"|'([^'\n]*)'|` + "`([^`\\n]*)`" + `|([0-9][0-9.]*|true|false|True|False))`
	codeReads = []*regexp.Regexp{
		// Node: process.env.PORT || 3000, process.env.PORT ?? "3000", process.env["PORT"]
		regexp.MustCompile(`process\.env\.` + envKey + `(?:\s*(?:\|\||\?\?)\s*` + literal + `)?`),
		regexp.MustCompile(`process\.env\[\s*["']` + envKey + `["']\s*\](?:\s*(?:\|\||\?\?)\s*` + literal + `)?`),
		// Python: os.environ.get("PORT", "8000"), os.getenv("PORT", 8000), os.environ["PORT"]
		regexp.MustCompile(`os\.(?:environ\.get|getenv)\(\s*["']` + envKey + `["']\s*(?:,\s*` + literal + `)?`),
		regexp.MustCompile(`os\.environ\[\s*["']` + envKey + `["']\s*\]`),
		// Go: os.Getenv("PORT"), os.LookupEnv("PORT")
		regexp.MustCompile(`os\.(?:Getenv|LookupEnv)\(\s*"` + envKey + `"\s*\)`),
	}
	// A helper of the app's own: envOr("PORT", "8080"), getenv("ADDR", ":8080"), env("KEY_PREFIX", "lb:")
	envHelper = regexp.MustCompile(`\b([A-Za-z_]*[Ee]nv[A-Za-z_]*)\(\s*["']` + envKey + `["']\s*(?:,\s*` + literal + `)?`)
	// Node: const env = process.env, then env.PORT || 3000; or const { PORT = 3000 } = process.env
	// and a parameter that defaults to it: function load(env = process.env)
	envAlias       = regexp.MustCompile(`([A-Za-z_]\w*)\s*=\s*process\.env\s*[;,)\n]`)
	envDestructure = regexp.MustCompile(`(?:const|let|var)\s*\{([^}]*)\}\s*=\s*process\.env\b`)
	// A library that reads its own setting when it is made.
	implicitReads = map[string]*regexp.Regexp{
		"OPENAI_API_KEY":    regexp.MustCompile(`\b(?:Async)?OpenAI\(`),
		"ANTHROPIC_API_KEY": regexp.MustCompile(`\b(?:Async)?Anthropic\(`),
	}
	// Go struct tags: env:"PORT" envDefault:"8080", envconfig:"PORT" default:"8080"
	goTag     = regexp.MustCompile("`[^`]*\\b(?:env|envconfig):\"" + envKey + `(?:,[^"]*)?"[^` + "`" + `]*` + "`")
	goDefault = regexp.MustCompile(`\b(?:envDefault|default):"([^"]*)"`)
	// pydantic: class Settings(BaseSettings): with fields "port: int = 8000"
	pydanticClass = regexp.MustCompile(`(?m)^class\s+\w+\(\s*BaseSettings\s*\)\s*:\s*$`)
	pydanticField = regexp.MustCompile(`^\s+([a-z_][a-z0-9_]*)\s*:\s*[^=\n]+?(?:=\s*` + literal + `)?\s*(?:#.*)?$`)
	codeFile      = map[string]bool{".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".py": true, ".go": true}
	skipDir       = map[string]bool{".git": true, "node_modules": true, "vendor": true, "venv": true, ".venv": true, "__pycache__": true, "dist": true, "build": true}
)

// findSettings is every setting an app in dir reads at start: from its settings
// files, then from its code, where a default given there is the value.
func findSettings(dir string) []setting {
	found := map[string]setting{}
	add := func(s setting) {
		if old, ok := found[s.Key]; !ok || old.NoValue && !s.NoValue {
			found[s.Key] = s
		}
	}
	for _, f := range settingFiles {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			continue
		}
		var values map[string]string
		if strings.Contains(f, "compose") {
			values = composeEnvironment(b)
		} else {
			values = envValues(string(b))
		}
		for _, k := range sortedKeys(values) {
			add(setting{Key: k, Value: values[k], From: f})
		}
	}
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if skipDir[info.Name()] && p != dir {
				return filepath.SkipDir
			}
			return nil
		}
		if !codeFile[filepath.Ext(p)] || info.Size() > 1<<20 || testFile(info.Name()) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		for _, s := range readsIn(string(b)) {
			s.From = rel
			add(s)
		}
		return nil
	})
	out := make([]setting, 0, len(found))
	for _, s := range found {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// readsIn are the settings one file of code reads.
func readsIn(code string) []setting {
	var out []setting
	value := func(m []string, from int) (string, bool) {
		for _, v := range m[from:] {
			if v != "" {
				return v, true
			}
		}
		return "", false
	}
	for _, re := range codeReads {
		for _, m := range re.FindAllStringSubmatch(code, -1) {
			v, ok := value(m, 2)
			out = append(out, setting{Key: m[1], Value: v, NoValue: !ok})
		}
	}
	for _, m := range envHelper.FindAllStringSubmatch(code, -1) {
		name := strings.ToLower(m[1])
		if strings.HasPrefix(name, "set") || strings.HasPrefix(name, "unset") {
			continue
		}
		v, ok := value(m, 3)
		out = append(out, setting{Key: m[2], Value: v, NoValue: !ok})
	}
	for _, a := range envAlias.FindAllStringSubmatch(code, -1) {
		re := regexp.MustCompile(`\b` + regexp.QuoteMeta(a[1]) + `\.` + envKey + `(?:\s*(?:\|\||\?\?)\s*` + literal + `)?`)
		for _, m := range re.FindAllStringSubmatch(code, -1) {
			v, ok := value(m, 2)
			out = append(out, setting{Key: m[1], Value: v, NoValue: !ok})
		}
	}
	for _, d := range envDestructure.FindAllStringSubmatch(code, -1) {
		for _, part := range strings.Split(d[1], ",") {
			k, def, _ := strings.Cut(part, "=")
			k = strings.TrimSpace(k)
			if !regexp.MustCompile(`^` + envKey + `$`).MatchString(k) {
				continue
			}
			v := strings.Trim(strings.TrimSpace(def), `"'`+"`")
			out = append(out, setting{Key: k, Value: v, NoValue: v == ""})
		}
	}
	for key, re := range implicitReads {
		if re.MatchString(code) {
			out = append(out, setting{Key: key, NoValue: true})
		}
	}
	for _, m := range goTag.FindAllStringSubmatch(code, -1) {
		s := setting{Key: m[1], NoValue: true}
		if d := goDefault.FindStringSubmatch(m[0]); d != nil {
			s.Value, s.NoValue = d[1], false
		}
		out = append(out, s)
	}
	for _, loc := range pydanticClass.FindAllStringIndex(code, -1) {
		for _, line := range strings.Split(code[loc[1]:], "\n")[1:] {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
				break
			}
			if m := pydanticField.FindStringSubmatch(line); m != nil && m[1] != "model_config" {
				v, ok := value(m, 2)
				out = append(out, setting{Key: strings.ToUpper(m[1]), Value: v, NoValue: !ok})
			}
		}
	}
	return out
}

// testFile says a file is a test, which sets settings to try the app rather
// than reading them for it.
func testFile(name string) bool {
	for _, end := range []string{"_test.go", "_test.py", ".test.js", ".test.ts", ".spec.js", ".spec.ts"} {
		if strings.HasSuffix(name, end) {
			return true
		}
	}
	return strings.HasPrefix(name, "test_") && strings.HasSuffix(name, ".py")
}

// composeEnvironment is the environment a compose file gives its services, as
// a list of KEY=VALUE or a map. A value written as ${VAR:-default} is its default.
func composeEnvironment(b []byte) map[string]string {
	var doc struct {
		Services map[string]struct {
			Environment any `yaml:"environment"`
		} `yaml:"services"`
	}
	out := map[string]string{}
	if yaml.Unmarshal(b, &doc) != nil {
		return out
	}
	interp := regexp.MustCompile(`^\$\{[A-Z0-9_]+(?::?-([^}]*))?\}$`)
	set := func(k, v string) {
		if m := interp.FindStringSubmatch(v); m != nil {
			v = m[1]
		}
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	for _, svc := range doc.Services {
		switch env := svc.Environment.(type) {
		case []any:
			for _, e := range env {
				if s, ok := e.(string); ok {
					k, v, _ := strings.Cut(s, "=")
					set(k, v)
				}
			}
		case map[string]any:
			for k, v := range env {
				if v == nil {
					v = ""
				}
				set(k, strings.TrimSpace(strings.Trim(strings.TrimSpace(fmtValue(v)), `"`)))
			}
		}
	}
	return out
}

func fmtValue(v any) string {
	b, _ := yaml.Marshal(v)
	return strings.TrimSpace(string(b))
}

// secretSetting says a setting is a secret, whose value does not go into
// settings: its name says so, or its value is a URL with a password in it.
func secretSetting(k, v string) bool {
	if strings.HasPrefix(v, "secret://") {
		return !secretReference.MatchString(v)
	}
	for _, end := range []string{"PASSWORD", "PASS", "PASSWD", "_PWD", "SECRET", "TOKEN", "_KEY", "APIKEY", "PRIVATE_KEY"} {
		if strings.HasSuffix(k, end) {
			return true
		}
	}
	return credentialURL.MatchString(v) || journal.Credential("", v)
}

var credentialURL = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`)
var secretReference = regexp.MustCompile(`^secret://[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+$`)
