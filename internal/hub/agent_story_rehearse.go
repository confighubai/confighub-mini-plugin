package hub

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const (
	rehearsalMaxFiles    = 40
	rehearsalMaxFileSize = 128 * 1024
	rehearsalMaxDepth    = 4
)

var (
	rehearsalSecretValueRe = regexp.MustCompile(`(?i)(sk_live_[A-Za-z0-9_]+|rk_live_[A-Za-z0-9_]+|pk_live_[A-Za-z0-9_]+|whsec_[A-Za-z0-9_]+|ghp_[A-Za-z0-9]+|gho_[A-Za-z0-9]+|github_pat_[A-Za-z0-9_]+|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]+|AIza[0-9A-Za-z_-]{20,})`)
	rehearsalPrivateKeyRe  = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	rehearsalKVSecretRe    = regexp.MustCompile(`(?im)^(\s*(?:export\s+)?[A-Za-z0-9_.-]*(?:SECRET|TOKEN|PASSWORD|PASSWD|API_KEY|APIKEY|PRIVATE_KEY|CREDENTIAL|DATABASE_URL)[A-Za-z0-9_.-]*\s*[:=]\s*)(.+)$`)
)

// rehearsalInfo describes a secret-free temporary rehearsal copy created via --from-repo.
type rehearsalInfo struct {
	SourceRepo    string   `json:"source_repo"`
	FilesCopied   []string `json:"files_copied,omitempty"`
	SkippedSecret int      `json:"skipped_secret_files,omitempty"`
	Redactions    int      `json:"redactions,omitempty"`
	TargetFile    string   `json:"target_file,omitempty"`
	TargetKey     string   `json:"target_key,omitempty"`
	TargetOldVal  string   `json:"target_old_val,omitempty"`
	TargetNewVal  string   `json:"target_new_val,omitempty"`
	FallbackNote  string   `json:"fallback_note,omitempty"`
}

func isSkippedRehearsalDir(name string) bool {
	switch name {
	case ".git", "node_modules", "vendor", ".venv", "venv", "dist", "build", "target",
		".next", ".nuxt", ".terraform", ".cub-mini", ".confighub", ".story-changes",
		"__pycache__", ".cache", ".idea", ".vscode":
		return true
	}
	return false
}

func isSecretFilename(name string) bool {
	low := strings.ToLower(name)
	// Allow only explicit example/template env files; NEVER read or copy .env / .env.local / .env.prod.
	if low == ".env" || strings.HasPrefix(low, ".env.") {
		switch low {
		case ".env.example", ".env.sample", ".env.template":
			return false
		default:
			return true
		}
	}
	for _, ext := range []string{".key", ".pem", ".p12", ".pfx", ".jwk", ".kdbx", ".tfstate", ".tfvars", ".npmrc", ".pypirc", ".netrc"} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	for _, frag := range []string{"secret", "credential", "private", "passwd", "id_rsa", "id_ed25519"} {
		if strings.Contains(low, frag) {
			return true
		}
	}
	return false
}

func isSkippedLockfile(name string) bool {
	switch strings.ToLower(name) {
	case "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "go.sum", "cargo.lock", "composer.lock", "poetry.lock", "buf.lock":
		return true
	}
	return false
}

func isSensitiveKeyName(k string) bool {
	up := strings.ToUpper(k)
	for _, frag := range []string{"SECRET", "TOKEN", "PASSWORD", "PASSWD", "PRIVATE", "API_KEY", "APIKEY", "CREDENTIAL", "AUTH", "DATABASE_URL", "CONNECTION_STRING", "DSN", "COOKIE", "SIGNING"} {
		if strings.Contains(up, frag) {
			return true
		}
	}
	return false
}

func isEligibleRehearsalExt(name string) bool {
	low := strings.ToLower(name)
	if low == ".env.example" || low == ".env.sample" || low == ".env.template" {
		return true
	}
	for _, ext := range []string{".yaml", ".yml", ".toml", ".json", ".jsonc", ".ini", ".properties"} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}

func sanitizeRehearsalContent(raw string) (string, int) {
	redactions := 0
	out := rehearsalPrivateKeyRe.ReplaceAllStringFunc(raw, func(string) string {
		redactions++
		return "REDACTED_FOR_REHEARSAL"
	})
	out = rehearsalSecretValueRe.ReplaceAllStringFunc(out, func(string) string {
		redactions++
		return "REDACTED_FOR_REHEARSAL"
	})
	out = rehearsalKVSecretRe.ReplaceAllStringFunc(out, func(m string) string {
		sub := rehearsalKVSecretRe.FindStringSubmatch(m)
		if len(sub) != 3 {
			return m
		}
		val := strings.TrimSpace(sub[2])
		if val == "" || strings.HasPrefix(val, "REDACTED") || strings.Contains(val, "your_") || strings.Contains(val, "changeme") || strings.Contains(val, "example") || val == `""` || val == `''` {
			return m
		}
		redactions++
		if strings.HasPrefix(val, `"`) && strings.HasSuffix(val, `"`) {
			return sub[1] + `"REDACTED_FOR_REHEARSAL"`
		}
		if strings.HasPrefix(val, `'`) && strings.HasSuffix(val, `'`) {
			return sub[1] + `'REDACTED_FOR_REHEARSAL'`
		}
		return sub[1] + "REDACTED_FOR_REHEARSAL"
	})
	return out, redactions
}

type rehearsalCandidateFile struct {
	rel     string
	content string
}

// copyRepoForRehearsal creates a secret-free copy of non-secret config files from
// srcDir into dstDir and selects one real non-secret scalar setting to lock for rehearsal.
// Never reads .env / .env.local / secret files and never writes anything to srcDir.
func copyRepoForRehearsal(srcDir, dstDir string) (rehearsalInfo, error) {
	absSrc, err := filepath.Abs(srcDir)
	if err != nil {
		return rehearsalInfo{}, fmt.Errorf("agent story --from-repo: %w", err)
	}
	fi, err := os.Stat(absSrc)
	if err != nil {
		return rehearsalInfo{}, fmt.Errorf("agent story --from-repo %q: %w", srcDir, err)
	}
	if !fi.IsDir() {
		return rehearsalInfo{}, fmt.Errorf("agent story --from-repo %q: not a directory", srcDir)
	}

	info := rehearsalInfo{SourceRepo: absSrc}
	var copied []rehearsalCandidateFile

	err = filepath.WalkDir(absSrc, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == absSrc {
			return nil
		}
		rel, rerr := filepath.Rel(absSrc, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		depth := strings.Count(rel, "/")
		if d.IsDir() {
			if isSkippedRehearsalDir(d.Name()) || depth >= rehearsalMaxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if isSecretFilename(d.Name()) {
			info.SkippedSecret++
			return nil
		}
		if isSkippedLockfile(d.Name()) || !isEligibleRehearsalExt(d.Name()) {
			return nil
		}
		if len(copied) >= rehearsalMaxFiles {
			return nil
		}
		st, serr := d.Info()
		if serr != nil || st.Size() == 0 || st.Size() > rehearsalMaxFileSize {
			return nil
		}
		rawBytes, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		if journal.Kind(rel, rawBytes) == "" {
			return nil
		}
		clean, nRed := sanitizeRehearsalContent(string(rawBytes))
		info.Redactions += nRed
		copied = append(copied, rehearsalCandidateFile{rel: rel, content: clean})
		return nil
	})
	if err != nil {
		return info, err
	}

	sort.Slice(copied, func(i, j int) bool { return copied[i].rel < copied[j].rel })
	for _, cf := range copied {
		full := filepath.Join(dstDir, filepath.FromSlash(cf.rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return info, err
		}
		if err := os.WriteFile(full, []byte(cf.content), 0o600); err != nil {
			return info, err
		}
		info.FilesCopied = append(info.FilesCopied, cf.rel)
	}

	if len(copied) == 0 {
		info.FallbackNote = fmt.Sprintf("no non-secret config files found in %s; using synthetic sample repo", filepath.Base(absSrc))
		return info, nil
	}

	// Pick one real non-secret setting from the copied files to arm as our rehearsal lock.
	pickFile, pickKey, pickVal, pickNew := selectRehearsalSetting(copied)
	info.TargetFile = pickFile
	info.TargetKey = pickKey
	info.TargetOldVal = pickVal
	info.TargetNewVal = pickNew
	if pickKey == "" {
		info.FallbackNote = fmt.Sprintf("copied %d config file(s) from %s, added sample deploy-config.yaml for lock rehearsal", len(copied), filepath.Base(absSrc))
	}
	return info, nil
}

func selectRehearsalSetting(files []rehearsalCandidateFile) (fileRel, key, oldVal, newVal string) {
	// Prefer recognizable operational knob names first, then any clean scalar key.
	preferred := []string{"conns", "replicas", "timeout", "ttl", "limit", "rate", "port", "workers", "memory", "cpu", "region", "mode", "cache", "env", "max"}
	type cand struct {
		score  int
		file   string
		key    string
		oldVal string
		newVal string
	}
	var cands []cand
	for _, f := range files {
		flat, ok := journal.Flat(f.rel, []byte(f.content))
		if !ok || len(flat) == 0 {
			continue
		}
		keys := make([]string, 0, len(flat))
		for k := range flat {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := strings.TrimSpace(flat[k])
			if k == "" || v == "" || len(v) > 40 || strings.ContainsAny(v, "\n\r") {
				continue
			}
			if isSensitiveKeyName(k) || strings.Contains(v, "REDACTED") {
				continue
			}
			// Ensure the value can be cleanly edited in-place by a real Edit/apply_patch hook probe.
			if !strings.Contains(f.content, v) {
				continue
			}
			score := 10
			lowK := strings.ToLower(k)
			for _, p := range preferred {
				if strings.Contains(lowK, p) {
					score += 50
					break
				}
			}
			if strings.HasSuffix(f.rel, ".yaml") || strings.HasSuffix(f.rel, ".yml") || strings.HasSuffix(f.rel, ".toml") || strings.HasSuffix(f.rel, ".json") || strings.HasSuffix(f.rel, ".jsonc") {
				score += 15
			} else if strings.HasSuffix(f.rel, ".env.example") {
				score += 5
			}
			nv := mutateRehearsalValue(v)
			if nv == v {
				continue
			}
			cands = append(cands, cand{score: score, file: f.rel, key: k, oldVal: v, newVal: nv})
		}
	}
	if len(cands) == 0 {
		return "", "", "", ""
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		if cands[i].file != cands[j].file {
			return cands[i].file < cands[j].file
		}
		return cands[i].key < cands[j].key
	})
	best := cands[0]
	return best.file, best.key, best.oldVal, best.newVal
}

func mutateRehearsalValue(v string) string {
	switch strings.ToLower(v) {
	case "true":
		return "false"
	case "false":
		return "true"
	}
	// If purely numeric, bump it cleanly (e.g. 50 -> 999, 3 -> 1).
	allDigits := len(v) > 0
	for _, r := range v {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		if v == "999" {
			return "888"
		}
		return "999"
	}
	return v + "-changed"
}

// buildRehearsalEditStrings finds an exact single line containing oldVal in fileText
// and returns (oldLine, newLine) for real Edit/apply_patch hook testing.
func buildRehearsalEditStrings(fileText, key, oldVal, newVal string) (string, string, bool) {
	leaf := key
	if idx := strings.LastIndexAny(key, "./:"); idx >= 0 {
		leaf = key[idx+1:]
	}
	lines := strings.Split(fileText, "\n")
	// First pass: line containing both leaf key and oldVal.
	for _, ln := range lines {
		if strings.Contains(ln, leaf) && strings.Contains(ln, oldVal) {
			return ln, strings.Replace(ln, oldVal, newVal, 1), true
		}
	}
	// Second pass: any line containing oldVal.
	for _, ln := range lines {
		if strings.Contains(ln, oldVal) {
			return ln, strings.Replace(ln, oldVal, newVal, 1), true
		}
	}
	return "", "", false
}
