package journal

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// StarterExport implements `confighub mini starter-export [DIR] [--name NAME] [--about TEXT] [--reason KEY=TEXT]... [--out FILE]`:
// exports an app's non-secret settings as a shareable 1-file MIT starter YAML
// (stripping every credential automatically and omitting unreviewed private
// prompts or local journal notes unless explicitly supplied via --reason).
func StarterExport(args []string, w io.Writer) error {
	dir, _ := os.Getwd()
	name := ""
	outPath := ""
	about := ""
	includeLocalEnv := false
	approvedReasons := map[string]string{}

	parseReason := func(spec string) error {
		k, text, ok := strings.Cut(spec, "=")
		k = strings.TrimSpace(k)
		text = strings.TrimSpace(text)
		if !ok || k == "" || text == "" {
			return fmt.Errorf("invalid --reason %q: expected KEY=TEXT", spec)
		}
		if Credential(k, text) || containsLivePrefix(text) {
			return fmt.Errorf("refusing --reason for %s: explanation appears to contain a credential", k)
		}
		approvedReasons[k] = text
		return nil
	}

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--help" || a == "-h":
			fmt.Fprintln(w, "usage: cub agent starter --save [DIR] [--name NAME] [--about TEXT] [--reason KEY=TEXT]... [--include-local-env] [--out FILE]")
			return nil
		case a == "--include-local-env":
			includeLocalEnv = true
		case a == "--name" && i+1 < len(args):
			i++
			name = args[i]
		case strings.HasPrefix(a, "--name="):
			name = strings.TrimPrefix(a, "--name=")
		case a == "--about" && i+1 < len(args):
			i++
			about = args[i]
		case strings.HasPrefix(a, "--about="):
			about = strings.TrimPrefix(a, "--about=")
		case a == "--reason" && i+1 < len(args):
			i++
			if err := parseReason(args[i]); err != nil {
				return err
			}
		case strings.HasPrefix(a, "--reason="):
			if err := parseReason(strings.TrimPrefix(a, "--reason=")); err != nil {
				return err
			}
		case a == "--out" && i+1 < len(args):
			i++
			outPath = args[i]
		case strings.HasPrefix(a, "--out="):
			outPath = strings.TrimPrefix(a, "--out=")
		case !strings.HasPrefix(a, "-"):
			dir = a
		default:
			return fmt.Errorf("unknown flag %q; see cub agent starter --help", a)
		}
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if name == "" {
		name = sanitizeStarterName(filepath.Base(dir))
	} else {
		name = sanitizeStarterName(name)
	}
	if about == "" {
		about = fmt.Sprintf("Shared defaults exported from %s (non-secret settings; private prompts omitted).", filepath.Base(dir))
	}

	// Collect non-secret settings from tracked/shareable config files first.
	// Never let gitignored .env / .env.local silently override .env.example unless
	// --include-local-env is passed; only fall back to .env when no .env.example
	// or other shareable config file exists yet.
	var detectedFiles []string
	values := map[string]string{}
	valueSource := map[string]string{}
	candidates := []string{".env.example", "app-config.json", "wrangler.jsonc", "fly.toml", "vercel.json"}
	if includeLocalEnv {
		candidates = []string{".env.example", ".env", ".env.local", "app-config.json", "wrangler.jsonc", "fly.toml", "vercel.json"}
	}
	readCandidates := func(files []string) {
		for _, rel := range files {
			data, err := os.ReadFile(filepath.Join(dir, rel))
			if err != nil {
				continue
			}
			if vals, ok := Flat(rel, data); ok && len(vals) > 0 {
				addedAny := false
				for k, v := range vals {
					if !starterExportKeyValid(k) || Credential(k, v) || containsLivePrefix(v) || starterContainsTemplate(v) {
						continue
					}
					values[k] = v
					valueSource[k] = rel
					addedAny = true
				}
				if addedAny {
					detectedFiles = append(detectedFiles, rel)
				}
			}
		}
	}
	readCandidates(candidates)
	if len(values) == 0 && !includeLocalEnv {
		readCandidates([]string{".env"})
	}
	// Preserve explicit Space field lock reasons (user-approved constraints, never private chat transcripts).
	proj := Project(dir)
	lockReasons := map[string]string{}
	for _, fl := range ListLocks(proj) {
		if !starterExportKeyValid(fl.Key) {
			continue
		}
		if fl.Reason != "" && !Credential(fl.Key, fl.Reason) && !containsLivePrefix(fl.Reason) && !starterContainsTemplate(fl.Reason) {
			lockReasons[fl.Key] = fl.Reason
		}
		if _, ok := values[fl.Key]; !ok && !Credential(fl.Key, "") {
			values[fl.Key] = ""
			valueSource[fl.Key] = "Space lock"
		}
	}
	// Also pick up structured non-secret `why` reasons recorded alongside
	// ordinary setting edits (never raw user chat prompts).
	recordedReasons := map[string]string{}
	var recIDs []string
	var recSets [][]Entry
	for _, r := range records(proj, false) {
		recIDs, recSets = append(recIDs, r.id), append(recSets, r.entries)
	}
	if len(recIDs) > 0 {
		order, byValue := latestValues(recIDs, recSets)
		for _, k := range order {
			_, path, _ := strings.Cut(k, "\x00")
			if !starterExportKeyValid(path) {
				continue
			}
			hits := byValue[k]
			if len(hits) == 0 {
				continue
			}
			h := hits[len(hits)-1]
			if h.hidden || h.why == "" {
				continue
			}
			why := strings.TrimSpace(h.why)
			if why == "" || Credential(path, why) || containsLivePrefix(why) || starterContainsTemplate(why) {
				continue
			}
			recordedReasons[path] = why
		}
	}
	if len(values) == 0 {
		return fmt.Errorf("no non-secret settings found in .env, .env.example, or config files under %s", dir)
	}
	if len(detectedFiles) == 0 {
		detectedFiles = []string{".env.example"}
	}

	// Export ONLY intentional guardrails (explicit Space locks, explicit --reason,
	// or recorded non-secret `why` rationales) so `starter apply` never locks
	// accidental/broken unreasoned settings for every clone. Only fall back to
	// `.env.example` keys when the repo has zero locks and zero reasons yet.
	reasonedKeys := map[string]string{}
	for k, r := range recordedReasons {
		if _, ok := values[k]; ok && r != "" {
			reasonedKeys[k] = r
		}
	}
	for k, r := range lockReasons {
		if _, ok := values[k]; ok && r != "" {
			reasonedKeys[k] = r
		}
	}
	for k, r := range approvedReasons {
		if _, ok := values[k]; ok && r != "" {
			reasonedKeys[k] = r
		}
	}
	// Also keep explicitly locked keys even if they had no --reason string yet.
	for _, fl := range ListLocks(proj) {
		if !starterExportKeyValid(fl.Key) {
			continue
		}
		if _, ok := values[fl.Key]; ok && reasonedKeys[fl.Key] == "" {
			reasonedKeys[fl.Key] = "Locked guardrail in Space"
		}
	}

	var keys []string
	if len(reasonedKeys) > 0 {
		for k := range reasonedKeys {
			keys = append(keys, k)
		}
	} else {
		// No explicit locks or recorded reasons yet — fall back to .env.example keys
		// (or detected shareable defaults) with a clear source note.
		for k := range values {
			src := valueSource[k]
			if src == "" {
				src = "repository config"
			}
			reasonedKeys[k] = fmt.Sprintf("Default from %s", src)
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	var b strings.Builder
	fmt.Fprintf(&b, "# ConfigHub starter (MIT · offline · secrets stripped · private prompts omitted).\n")
	fmt.Fprintf(&b, "# Cloned this repo? Restore non-secret defaults & locks offline: cub agent starter apply\n")
	fmt.Fprintf(&b, "# Docs & security model: https://confighub.github.io/helm-expt/ai-agents/brief/intro.html\n")
	fmt.Fprintf(&b, "starter: %s\n", name)
	fmt.Fprintf(&b, "version: 1\n")
	fmt.Fprintf(&b, "about: %s\n", yamlQuote(about))
	fmt.Fprintf(&b, "looks_for:\n")
	fmt.Fprintf(&b, "  any_file: [%s]\n", strings.Join(detectedFiles, ", "))
	fmt.Fprintf(&b, "owns: [%s]\n", strings.Join(keys, ", "))
	fmt.Fprintf(&b, "defaults:\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "  - key: %s\n", k)
		fmt.Fprintf(&b, "    value: %s\n", yamlQuote(values[k]))
		fmt.Fprintf(&b, "    reason: %s\n", yamlQuote(reasonedKeys[k]))
	}
	fmt.Fprintf(&b, "# Optional Hub wiring (no-op in offline Zero Hub; enforces human approval once promoted to Cloud Hub):\n")
	fmt.Fprintf(&b, "wires:\n")
	fmt.Fprintf(&b, "  approval: live\n")

	if outPath == "" || outPath == "-" {
		_, err := io.WriteString(w, b.String())
		return err
	}
	if err := os.WriteFile(outPath, []byte(b.String()), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(w, "Exported starter %q (%d non-secret default(s)) to %s\n", name, len(keys), outPath)
	return nil
}

func starterExportKeyValid(k string) bool {
	if len(k) == 0 {
		return false
	}
	if (k[0] < 'A' || k[0] > 'Z') && (k[0] < 'a' || k[0] > 'z') {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' || c == '/'
		if !ok {
			return false
		}
	}
	return true
}

func starterContainsTemplate(s string) bool {
	for _, pat := range []string{"{{", "}}", "${", "$(", "<%", "%>", "#{", "`", "{%", "%}", "$."} {
		if strings.Contains(s, pat) {
			return true
		}
	}
	return strings.HasPrefix(strings.TrimSpace(s), "=")
}

func containsLivePrefix(s string) bool {
	for _, tok := range strings.Fields(s) {
		if isLiveSecretPrefix(tok) {
			return true
		}
	}
	return false
}

func sanitizeStarterName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var out strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			out.WriteRune(r)
		} else {
			out.WriteByte('-')
		}
	}
	res := strings.Trim(out.String(), "-")
	if res == "" {
		return "exported-app"
	}
	if res[0] < 'a' || res[0] > 'z' {
		res = "app-" + res
	}
	if len(res) < 2 {
		res = res + "-app"
	}
	if len(res) > 41 {
		res = strings.TrimRight(res[:41], "-")
	}
	return res
}

func yamlQuote(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}
