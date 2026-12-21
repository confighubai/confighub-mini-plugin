package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Updating the plugin moves nothing of confighub mini: the hub keeps running
// the package installed before until the person runs confighub mini get again.
// So the plugin carries the confighub mini version it was released with, and
// at the start of a session says, in one line, when the one installed is
// older. Once a day at most, and not at all with CUB_MINI_TIPS=0 or with no
// confighub mini installed.

// MiniVersionFile, in the plugin's bin folder beside bin/confighub, holds the
// confighub mini version the plugin was released with.
const MiniVersionFile = "confighub-mini-version"

const miniBehindEvery = 24 * time.Hour

var versionPart = regexp.MustCompile(`\d+|\D+`)

// LaterVersion compares two versions part by part, numbers as numbers, so
// that 0.10.7-mini.10 is later than 0.10.7-mini.9.
func LaterVersion(a, b string) bool {
	x, y := versionPart.FindAllString(a, -1), versionPart.FindAllString(b, -1)
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] == y[i] {
			continue
		}
		n, errN := strconv.Atoi(x[i])
		m, errM := strconv.Atoi(y[i])
		if errN == nil && errM == nil {
			return n > m
		}
		return x[i] > y[i]
	}
	return len(x) > len(y)
}

// pluginRoot is the plugin's folder: the one Claude Code names to its hooks,
// or the one the program runs from.
func pluginRoot() string {
	if r := os.Getenv("CLAUDE_PLUGIN_ROOT"); r != "" {
		return r
	}
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return ""
	}
	return filepath.Dir(filepath.Dir(self))
}

// pluginMini is the confighub mini version the plugin was released with, or
// "" for a plugin that carries none, such as the one inside a package.
func pluginMini(root string) string {
	b, err := os.ReadFile(filepath.Join(root, "bin", MiniVersionFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// installedMini is the version of confighub mini that cub mini runs from in
// the person's cub configuration, as its plugin's manifest says, or "".
func installedMini() string {
	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		home, _ := os.UserHomeDir()
		cfg = filepath.Join(home, ".confighub")
	}
	b, err := os.ReadFile(filepath.Join(cfg, "plugins", "mini", "cub-plugin.yaml"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "version:"); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// miniBehind is the line for the person when the confighub mini installed is
// older than the one the plugin comes with, and it was not said in the last
// day; "" otherwise.
func miniBehind(now time.Time) string {
	if !tipsOn() {
		return ""
	}
	root := pluginRoot()
	want, have := pluginMini(root), installedMini()
	if want == "" || have == "" || !LaterVersion(want, have) {
		return ""
	}
	told := filepath.Join(Dir(), "mini-behind-told")
	if b, err := os.ReadFile(told); err == nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b))); err == nil && now.Sub(t) < miniBehindEvery {
			countTip("mini-behind", false, now)
			return ""
		}
	}
	_ = os.MkdirAll(Dir(), 0o700)
	if err := os.WriteFile(told, []byte(now.Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return ""
	}
	countTip("mini-behind", true, now)
	bin := filepath.Join(root, "bin", "confighub")
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(bin, home+string(filepath.Separator)) {
		bin = "~" + strings.TrimPrefix(bin, home)
	}
	if strings.ContainsAny(bin, " \t'\"") {
		bin = strconv.Quote(bin)
	}
	return fmt.Sprintf("ConfigHub plugin: confighub mini %s is installed; this plugin comes with %s. To move to it, keeping everything: %s mini get. CUB_MINI_TIPS=0 turns this line off.", have, want, bin)
}

// addSystemMessage puts a line for the person after what a hook already says
// to them, so that the hook still writes one answer.
func addSystemMessage(said *bytes.Buffer, line string) {
	reply := map[string]any{}
	if t := bytes.TrimSpace(said.Bytes()); len(t) > 0 {
		if json.Unmarshal(t, &reply) != nil {
			return
		}
	}
	if m, ok := reply["systemMessage"].(string); ok && m != "" {
		line = m + "\n\n" + line
	}
	reply["systemMessage"] = line
	said.Reset()
	_ = json.NewEncoder(said).Encode(reply)
}
