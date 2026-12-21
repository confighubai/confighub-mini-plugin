package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	pluginassets "github.com/confighubai/confighub-mini-plugin/plugins/confighub"
)

const workflowName = "app-with-confighub"
const workflowOwner = "confighub-app-workflow-v1"

type workflowManifest struct {
	Owner string            `json:"owner"`
	Files map[string]string `json:"files"`
}

func workflowPath(home string) string { return filepath.Join(home, "skills", workflowName) }

func workflowDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Check before changing hooks or programs. A same-named personal skill is not
// ours, and an edited installed skill must not be silently replaced.
func checkCodexWorkflow(home string) error {
	dir := workflowPath(home)
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, ".confighub-owned.json"))
	var own workflowManifest
	if err != nil || json.Unmarshal(b, &own) != nil || own.Owner != workflowOwner || len(own.Files) == 0 {
		return fmt.Errorf("left %s unchanged: it is not a ConfigHub-installed skill", dir)
	}
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("left %s unchanged: skill contains a symlink", dir)
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == ".confighub-owned.json" {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if own.Files[filepath.ToSlash(rel)] != workflowDigest(b) {
			return fmt.Errorf("left %s unchanged: locally edited skill file %s", dir, rel)
		}
		return nil
	})
}

// InstallCodexWorkflow gives hook-only and separately scoped Codex sessions
// the same discoverable workflow. It copies no identity or personal settings.
func InstallCodexWorkflow(home, program string) error {
	if err := checkCodexWorkflow(home); err != nil {
		return err
	}
	dir := workflowPath(home)
	own := workflowManifest{Owner: workflowOwner, Files: map[string]string{}}
	err := fs.WalkDir(pluginassets.App, "skills/"+workflowName, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(path, "skills/"+workflowName+"/")
		b, err := pluginassets.App.ReadFile(path)
		if err != nil {
			return err
		}
		// Codex has no Claude plugin root in a hook-only install.
		quoted := shellQuote(program)
		b = []byte(strings.NewReplacer(
			`"${PLUGIN_ROOT:-$CLAUDE_PLUGIN_ROOT}/bin/confighub"`, quoted,
			`${CODEX_HOME:-$HOME/.codex}/confighub/bin/confighub`, program,
			`"$CONFIGHUB_PLUGIN_PROGRAM"`, quoted,
		).Replace(string(b)))
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
		own.Files[rel] = workflowDigest(b)
		return nil
	})
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(own, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".confighub-owned.json"), append(b, '\n'), 0o644)
}

func removeCodexWorkflow(home string) error {
	dir := workflowPath(home)
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return nil
	}
	if err := checkCodexWorkflow(home); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	_ = os.Remove(filepath.Dir(dir)) // only an empty skills directory
	return nil
}
