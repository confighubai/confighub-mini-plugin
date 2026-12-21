package hub

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const cubInstallScriptURL = "https://hub.confighub.com/cub/install.sh"

// Test seams for interactive progressive installation of ConfigHub open source tools.
var (
	toolsStdinIsTerminal = func() bool {
		if testing.Testing() {
			return false
		}
		fi, err := os.Stdin.Stat()
		return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
	}
	toolsPromptIn      io.Reader = os.Stdin
	installRealCubFunc           = installRealCub
	installCubPlugin             = runCubPluginInstall
	registerMiniPlugin           = registerSelfAsCubPlugin
)

// cubSecretInstalled reports whether official confighub/cub-secret is installed
// under cfg/plugins/secret.
func cubSecretInstalled(cfg string) bool {
	if cfg == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(cfg, "plugins", "secret"))
	return err == nil
}

// ensureOpenSourceTools checks for the real, up-to-date `cub` CLI (never a fake
// shim) plus any requested official plugins (`confighub/cub-server`,
// `confighub/cub-secret`).
//
// When running interactively in a human terminal (and not inside an unattended
// agent session), it prints the exact components to install and asks:
//
//	Install ConfigHub open source tools? [y/N]
//
// On "y", it installs real `cub`, registers this plugin in `CUB_CONFIG/plugins/mini`
// so `cub` dispatches all AI-agent nouns natively, and installs the requested
// plugins. In non-interactive / agent sessions it never downloads `cub`
// silently; if `cub` is already present and only `cub-server` is needed for an
// explicit `local start` / `staging` call, it preserves existing plugin
// installation behavior.
func ensureOpenSourceTools(cfg string, needServer, needSecret bool, out io.Writer) (string, error) {
	if cfg == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cfg = filepath.Join(home, ".confighub")
		}
	}
	cubBin := findCubBinary(cfg)
	missingCub := cubBin == ""
	missingServer := needServer && !cubServerInstalled(cfg)
	missingSecret := needSecret && !cubSecretInstalled(cfg)

	if !missingCub && !missingServer && !missingSecret {
		return cubBin, nil
	}

	var items []string
	if missingCub {
		items = append(items, "cub CLI (https://hub.confighub.com/cub/install.sh)")
	}
	if missingServer {
		items = append(items, "confighub/cub-server (Local Hub)")
	}
	if missingSecret {
		items = append(items, "confighub/cub-secret (ESO/CSI secret inventory)")
	}

	// Non-interactive (scripts, tests, or unattended agent session):
	// never silently download `cub`. When `cub` is already installed and only
	// `cub-server` is missing on an explicit `local start` / `staging`, keep
	// delegating cleanly via `cub plugin install server`.
	if !toolsStdinIsTerminal() || agentSession() != "" {
		if !missingCub && missingServer && !missingSecret {
			if err := installCubPlugin(cubBin, cfg, "server"); err != nil {
				return "", fmt.Errorf("install server plugin: %w", err)
			}
			_ = registerMiniPlugin(cfg)
			return cubBin, nil
		}
		if missingCub {
			return "", fmt.Errorf("ConfigHub open source tools are not installed (%s): %s, then %s", strings.Join(items, ", "), cubInstallGuidance, noHubGuidance)
		}
		return "", fmt.Errorf("ConfigHub plugin not installed (%s): run %q", strings.Join(items, ", "), manualToolsInstallCmd(needServer, needSecret))
	}

	fmt.Fprintf(out, "ConfigHub needs the following open source tools:\n")
	for _, item := range items {
		fmt.Fprintf(out, "  - %s\n", item)
	}
	fmt.Fprintf(out, "Install ConfigHub open source tools? [y/N] ")
	reader := bufio.NewReader(toolsPromptIn)
	line, _ := reader.ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	if ans != "y" && ans != "yes" {
		return "", fmt.Errorf("nothing was installed; install manually with %q (or %s)", manualToolsInstallCmd(needServer, needSecret), noHubGuidance)
	}

	if missingCub {
		installed, err := installRealCubFunc(cfg, out)
		if err != nil {
			return "", fmt.Errorf("install cub CLI: %w", err)
		}
		cubBin = installed
	}
	_ = registerMiniPlugin(cfg)

	if missingServer {
		if err := installCubPlugin(cubBin, cfg, "server"); err != nil {
			return "", fmt.Errorf("install server plugin: %w", err)
		}
	}
	if missingSecret {
		if err := installCubPlugin(cubBin, cfg, "secret"); err != nil {
			return "", fmt.Errorf("install secret plugin: %w", err)
		}
	}
	return cubBin, nil
}

func manualToolsInstallCmd(needServer, needSecret bool) string {
	var parts []string
	parts = append(parts, "curl -fsSL "+cubInstallScriptURL+" | sh")
	if needServer {
		parts = append(parts, "cub plugin install server")
	}
	if needSecret {
		parts = append(parts, "cub plugin install secret")
	}
	return strings.Join(parts, " && ")
}

func installRealCub(cfg string, out io.Writer) (string, error) {
	cmd := exec.Command("sh", "-c", "curl -fsSL "+cubInstallScriptURL+" | sh")
	cmd.Stdout, cmd.Stderr, cmd.Stdin = out, os.Stderr, os.Stdin
	if err := cmd.Run(); err != nil {
		return "", err
	}
	if cubBin := findCubBinary(cfg); cubBin != "" {
		return cubBin, nil
	}
	return "", fmt.Errorf("cub installer finished, but `cub` was not found on PATH; open a new terminal or add ~/.confighub/bin to PATH")
}

func runCubPluginInstall(cubBin, cfg, source string) error {
	cmd := exec.Command(cubBin, "plugin", "install", source)
	cmd.Env = append(withoutEnv(os.Environ(), "CUB_CONFIG"), "CUB_CONFIG="+cfg)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	return cmd.Run()
}

// registerSelfAsCubPlugin writes a minimal cub-plugin.yaml under
// cfg/plugins/mini pointing at this binary (when no mini plugin is registered
// yet) so real `cub` natively dispatches `cub agent`, `cub bundle`, `cub env`,
// `cub repo`, `cub local`, and `cub mini` without ever faking `cub`.
func registerSelfAsCubPlugin(cfg string) error {
	if cfg == "" {
		return nil
	}
	dir := filepath.Join(cfg, "plugins", "mini")
	manifestPath := filepath.Join(dir, "cub-plugin.yaml")
	if _, err := os.Stat(manifestPath); err == nil {
		return nil
	}
	self, err := resolvedSelfExecutable()
	if err != nil || self == "" || strings.HasSuffix(filepath.Base(self), ".test") {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("name: mini\ncommands:\n")
	for _, noun := range []string{"mini", "env", "bundle", "agent", "repo", "local"} {
		fmt.Fprintf(&b, "  - name: %s\n    entrypoint: %s\n    args: [%s]\n", noun, self, noun)
	}
	return os.WriteFile(manifestPath, []byte(b.String()), 0o644)
}
