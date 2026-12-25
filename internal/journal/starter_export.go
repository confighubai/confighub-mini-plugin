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
			fmt.Fprintln(w, "usage: confighub mini starter-export [DIR] [--name NAME] [--about TEXT] [--reason KEY=TEXT]... [--out FILE]")
			return nil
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
			return fmt.Errorf("unknown flag %q; see confighub mini starter-export --help", a)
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

	// Collect non-secret settings from supported config files (including .env.example,
	// TOML, and JSONC so starter-export captures Stage-Zero starter defaults too).
	var detectedFiles []string
	values := map[string]string{}
	for _, rel := range []string{".env.example", ".env", ".env.local", "app-config.json", "wrangler.jsonc", "fly.toml", "vercel.json"} {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			continue
		}
		if vals, ok := Flat(rel, data); ok && len(vals) > 0 {
			detectedFiles = append(detectedFiles, rel)
			for k, v := range vals {
				if Credential(k, v) {
					continue
				}
				values[k] = v
			}
		}
	}
	// Preserve explicit Space field lock reasons (user-approved constraints, never private chat transcripts).
	lockReasons := map[string]string{}
	for _, fl := range ListLocks(Project(dir)) {
		if fl.Reason != "" && !Credential(fl.Key, fl.Reason) && !containsLivePrefix(fl.Reason) {
			lockReasons[fl.Key] = fl.Reason
		}
		if _, ok := values[fl.Key]; !ok && !Credential(fl.Key, "") {
			values[fl.Key] = ""
		}
	}
	if len(values) == 0 {
		return fmt.Errorf("no non-secret settings found in .env, .env.example, or config files under %s", dir)
	}

	// Never fall back to private user prompts or unreviewed local journal text
	// when exporting a shareable starter; include only explicitly approved
	// explanations passed via --reason KEY=TEXT.
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	fmt.Fprintf(&b, "# Exported by ConfigHub (secrets stripped; unreviewed prompts omitted).\n")
	fmt.Fprintf(&b, "# Share this file as a Gist or URL so another app stays linked to these defaults.\n")
	fmt.Fprintf(&b, "starter: %s\n", name)
	fmt.Fprintf(&b, "version: 1\n")
	fmt.Fprintf(&b, "about: %s\n", yamlQuote(about))
	fmt.Fprintf(&b, "looks_for:\n")
	fmt.Fprintf(&b, "  any_file: [%s]\n", strings.Join(detectedFiles, ", "))
	fmt.Fprintf(&b, "owns: [%s]\n", strings.Join(keys, ", "))
	fmt.Fprintf(&b, "defaults:\n")
	for _, k := range keys {
		r := approvedReasons[k]
		if r == "" {
			r = lockReasons[k]
		}
		if r == "" {
			r = fmt.Sprintf("Default %s exported from %s.", k, filepath.Base(dir))
		}
		fmt.Fprintf(&b, "  - key: %s\n", k)
		fmt.Fprintf(&b, "    value: %s\n", yamlQuote(values[k]))
		fmt.Fprintf(&b, "    reason: %s\n", yamlQuote(r))
	}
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
	return res
}

func yamlQuote(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}
