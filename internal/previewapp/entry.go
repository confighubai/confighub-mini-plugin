package previewapp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var nodeStart = regexp.MustCompile(`^node\s+(?:--env-file=\.env\s+)?(\.?/?[a-zA-Z0-9_][a-zA-Z0-9_./-]*\.(?:js|mjs|cjs))$`)

// Entry returns the local Node entry point that the managed preview can run.
func Entry(app string) (string, error) {
	app, err := filepath.EvalSymlinks(app)
	if err != nil {
		return "", err
	}
	unsupported := errors.New("automatic preview needs a Node app with a direct start script such as node server.js, listening on loopback. Use this app's normal local preview for another start command")
	manifest := filepath.Join(app, "package.json")
	info, err := os.Lstat(manifest)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return "", unsupported
	}
	b, err := os.ReadFile(manifest)
	var pkg struct{ Scripts struct{ Start string } }
	if err != nil || json.Unmarshal(b, &pkg) != nil {
		return "", unsupported
	}
	match := nodeStart.FindStringSubmatch(strings.TrimSpace(pkg.Scripts.Start))
	if len(match) != 2 || !filepath.IsLocal(match[1]) {
		return "", unsupported
	}
	script, err := filepath.EvalSymlinks(filepath.Join(app, match[1]))
	if err != nil {
		return "", unsupported
	}
	rel, err := filepath.Rel(app, script)
	if err != nil || !filepath.IsLocal(rel) {
		return "", unsupported
	}
	info, err = os.Stat(script)
	if err != nil || !info.Mode().IsRegular() {
		return "", unsupported
	}
	return script, nil
}
