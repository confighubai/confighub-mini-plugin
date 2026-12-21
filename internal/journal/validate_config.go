package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

const maxValidateNoteLen = 600

// validateTimeout bounds how long a repo's validate_cmd may run inside a
// PostToolUse hook before it is terminated and reported back to the agent.
var validateTimeout = 2 * time.Second

type validateConfig struct {
	ValidateCmd string   `yaml:"validate_cmd"`
	Paths       []string `yaml:"paths"`
}

// validateEditedConfig checks an edited config file when the repository opts in
// via .confighub-bundle.yaml or .confighub/validate.yaml. It returns "" when no
// validator config exists, when the file does not match the configured paths,
// or when validation passes (zero context pollution on green). On syntax error,
// command failure, or timeout it returns a bounded plain-English note suitable
// for hookSpecificOutput.additionalContext.
func validateEditedConfig(project, editedFile string) string {
	if project == "" || editedFile == "" {
		return ""
	}
	cfg, ok := loadValidateConfig(project)
	if !ok {
		return ""
	}
	absFile := editedFile
	if !filepath.IsAbs(absFile) {
		absFile = filepath.Join(project, absFile)
	}
	absFile = filepath.Clean(absFile)

	rel := relPath(project, absFile)
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") {
		return ""
	}
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "./")
	if !matchValidatePath(rel, cfg.Paths) {
		return ""
	}

	data, err := os.ReadFile(absFile)
	if err != nil {
		return ""
	}
	if note := validateConfigSyntax(rel, data); note != "" {
		return note
	}

	cmdStr := strings.TrimSpace(cfg.ValidateCmd)
	if cmdStr == "" {
		return ""
	}
	return runValidateCommand(project, absFile, rel, cmdStr)
}

// loadValidateConfig looks for .confighub-bundle.yaml or .confighub/validate.yaml
// using os.Stat first so repositories without a validator pay near-zero cost.
func loadValidateConfig(project string) (validateConfig, bool) {
	bundlePath := filepath.Join(project, ".confighub-bundle.yaml")
	validatePath := filepath.Join(project, ".confighub", "validate.yaml")

	if info, err := os.Stat(bundlePath); err == nil && !info.IsDir() {
		cfg, ok := readValidateConfig(bundlePath)
		if !ok {
			return validateConfig{}, false
		}
		if strings.TrimSpace(cfg.ValidateCmd) == "" && len(cfg.Paths) == 0 {
			if vinfo, verr := os.Stat(validatePath); verr == nil && !vinfo.IsDir() {
				if vcfg, vok := readValidateConfig(validatePath); vok {
					return vcfg, true
				}
			}
		}
		return cfg, true
	}
	if info, err := os.Stat(validatePath); err == nil && !info.IsDir() {
		return readValidateConfig(validatePath)
	}
	return validateConfig{}, false
}

func readValidateConfig(file string) (validateConfig, bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return validateConfig{}, false
	}
	var cfg validateConfig
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return validateConfig{}, false
	}
	return cfg, true
}

func matchValidatePath(rel string, patterns []string) bool {
	if len(patterns) == 0 {
		if rel == ".confighub-bundle.yaml" || rel == ".confighub/validate.yaml" {
			return false
		}
		ext := strings.ToLower(path.Ext(rel))
		return ext == ".yaml" || ext == ".yml" || ext == ".json"
	}
	for _, raw := range patterns {
		p := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "./")
		if p == "" {
			continue
		}
		if p == rel {
			return true
		}
		if strings.HasSuffix(p, "/") {
			if strings.HasPrefix(rel, p) {
				return true
			}
			continue
		}
		if !strings.ContainsAny(p, "*?[") {
			if strings.HasPrefix(rel, p+"/") {
				return true
			}
			continue
		}
		if strings.Contains(p, "**") && matchDoublestar(p, rel) {
			return true
		}
		if ok, _ := path.Match(p, rel); ok {
			return true
		}
		if !strings.Contains(p, "/") {
			if ok, _ := path.Match(p, path.Base(rel)); ok {
				return true
			}
		}
	}
	return false
}

func matchDoublestar(pattern, rel string) bool {
	prefix, suffix, ok := strings.Cut(pattern, "**")
	if !ok {
		return false
	}
	if prefix != "" && !strings.HasPrefix(rel, prefix) {
		return false
	}
	rest := strings.TrimPrefix(rel, prefix)
	suffix = strings.TrimPrefix(suffix, "/")
	if suffix == "" {
		return true
	}
	if matched, _ := path.Match(suffix, rest); matched {
		return true
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] == '/' {
			if matched, _ := path.Match(suffix, rest[i+1:]); matched {
				return true
			}
		}
	}
	return false
}

func validateConfigSyntax(rel string, data []byte) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".json":
		if json.Valid(data) {
			return ""
		}
		var v any
		err := json.Unmarshal(data, &v)
		msg := "invalid JSON"
		if err != nil {
			msg = err.Error()
		}
		return formatValidateFailure(rel, "JSON syntax", msg)
	case ".yaml", ".yml":
		dec := yaml.NewDecoder(bytes.NewReader(data))
		for {
			var node yaml.Node
			err := dec.Decode(&node)
			if errors.Is(err, io.EOF) {
				return ""
			}
			if err != nil {
				return formatValidateFailure(rel, "YAML syntax", err.Error())
			}
		}
	default:
		return ""
	}
}

func runValidateCommand(project, absFile, rel, cmdStr string) string {
	ctx, cancel := context.WithTimeout(context.Background(), validateTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "sh", "-c", cmdStr)
	cmd.Dir = project
	cmd.Env = append(os.Environ(),
		"CONFIG_FILE="+absFile,
		"CONFIG_REL="+rel,
		"CONFIG_DIR="+filepath.Dir(absFile),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 100 * time.Millisecond

	out, err := cmd.CombinedOutput()
	if err == nil {
		return ""
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return formatValidateFailure(rel, "--validate-config", fmt.Sprintf("timed out after %s", validateTimeout))
	}
	detail := strings.TrimSpace(string(out))
	if detail == "" {
		detail = err.Error()
	}
	return formatValidateFailure(rel, "--validate-config", detail)
}

func formatValidateFailure(rel, label, detail string) string {
	detail = collapseWhitespace(detail)
	detail = strings.TrimRight(detail, ". ")
	if detail == "" {
		detail = "validation failed"
	}
	prefix := fmt.Sprintf("ConfigHub config validation FAILED for %s (%s): ", rel, label)
	suffix := ". Fix this config error before proposing or deploying."
	budget := maxValidateNoteLen - len(prefix) - len(suffix)
	if budget < 16 {
		note := prefix + detail + suffix
		return trimBytes(note, maxValidateNoteLen)
	}
	if len(detail) > budget {
		detail = trimBytes(detail, budget-3) + "..."
	}
	return prefix + detail + suffix
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func trimBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 0 {
		return ""
	}
	// Cut on a valid UTF-8 rune boundary.
	var b strings.Builder
	for _, r := range s {
		if b.Len()+len(string(r)) > max {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimRight(b.String(), " .")
}

func editedFiles(e event) []string {
	if e.Tool == "apply_patch" {
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(e.Input, &in)
		seen := map[string]bool{}
		var out []string
		for _, f := range patchFiles(in.Command) {
			if f.deleted || f.path == "" {
				continue
			}
			p := f.path
			if !filepath.IsAbs(p) && e.Cwd != "" {
				p = filepath.Join(e.Cwd, p)
			}
			p = filepath.Clean(p)
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
		return out
	}
	var in struct {
		File string `json:"file_path"`
	}
	if err := json.Unmarshal(e.Input, &in); err != nil || in.File == "" {
		return nil
	}
	p := in.File
	if !filepath.IsAbs(p) && e.Cwd != "" {
		p = filepath.Join(e.Cwd, p)
	}
	return []string{filepath.Clean(p)}
}
