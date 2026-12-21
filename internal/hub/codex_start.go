package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

var declinedCodexHub = regexp.MustCompile(`(?i)\b(?:without|not|never|avoid)\s+using confighub\b`)

// Recognize the explicit attachment used by the existing-app guide. A question,
// a request for documentation or an instruction to leave the hub off is a no-op.
var codexAttachApp = regexp.MustCompile(`(?i)^(?:please\s+)?(?:attach|connect)\s+(?:confighub to (?:this|my|the) (?:existing )?app|(?:this|my|the) (?:existing )?app to confighub)(?:$|[.!]|\s+(?:so|and|for|without)\b)`)
var declinedAttach = regexp.MustCompile(`(?i)(?:\?|\b(?:without|avoid|never|don.t|do not|no need to)\s+(?:(?:install|start|run)(?:ing|ning)?|a (?:local )?hub)\b)`)
var codexAppWithHub = regexp.MustCompile(`(?i)^(?:please\s+)?(?:build|create|make|start|scaffold)\b[^\n]{0,300}\busing confighub\b`)

// A trusted UserPromptSubmit hook can start the local processes on macOS,
// where the coding shell's sandbox may not allow PostgreSQL shared memory.
// Start only on a direct request, with no existing or selected identity.
func codexWantsFirstHub(event syncEvent, osName, home string) bool {
	prompt := strings.TrimSpace(event.Prompt)
	if osName != "darwin" || home == "" || event.Event != "UserPromptSubmit" || event.Cwd == "" ||
		declinedCodexHub.MatchString(prompt) {
		return false
	}
	if !codexAppWithHub.MatchString(prompt) && !(codexAttachApp.MatchString(prompt) && !declinedAttach.MatchString(prompt)) {
		return false
	}
	for _, name := range []string{"CUB_CONFIG", "CUB_CONTEXT", "CUB_SERVER", "CUB_TOKEN"} {
		if os.Getenv(name) != "" {
			return false
		}
	}
	project := journal.Project(event.Cwd)
	return journal.AdoptedName(project) == "" && !journal.HubSuggestionsDeclined(project) &&
		!exists(filepath.Join(home, ".confighub", "config.yaml"))
}

func startRequestedCodexHub(event syncEvent) string {
	home, _ := os.UserHomeDir()
	if !codexWantsFirstHub(event, runtime.GOOS, home) {
		return ""
	}
	program, err := os.Executable()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "mini", "get")
	cmd.Dir = home
	if err := cmd.Run(); err != nil {
		return "ConfigHub: the local hub did not start. To continue, run this in your terminal: " + homePath(program) + " mini get"
	}
	return "ConfigHub: the local hub is running on this Mac. Use " + homePath(filepath.Join(home, ".confighub", "mini", "cub")) + " to connect the app."
}

var codexBuildRequest = regexp.MustCompile(`(?i)^(?:please\s+)?(?:build|create|make|start|scaffold)\b`)
var codexReuseApp = regexp.MustCompile(`(?i)\b(?:second|another|reuse|pattern|starting point|from the .* app)\b`)

// Only the context that installed this local hub can prepare new scoped keys.
func managedLocalOwner(config, selected, server string) bool {
	if config == "" || selected == "" {
		return false
	}
	// cub supplies the active server and token to its plugin. Explicit
	// client calls still use the selected context, never the inherited token.
	if active := os.Getenv("CUB_SERVER"); active != "" && strings.TrimRight(active, "/") != strings.TrimRight(server, "/") {
		return false
	}
	dir := filepath.Join(config, "servers", "mini")
	var runtime Runtime
	return strings.TrimSpace(string(readIfExists(filepath.Join(dir, "owner-context")))) == selected &&
		json.Unmarshal(readIfExists(filepath.Join(dir, "runtime.json")), &runtime) == nil &&
		runtime.API > 0 && strings.TrimRight(server, "/") == fmt.Sprintf("http://127.0.0.1:%d", runtime.API)
}

// Reuse needs no fresh install or change of identity. Give the agent the path
// of the already selected local hub's cub even when it is absent from PATH.
func codexReuseContext(event syncEvent) string {
	prompt := strings.TrimSpace(event.Prompt)
	if event.Event != "UserPromptSubmit" || event.Cwd == "" || !codexBuildRequest.MatchString(prompt) ||
		!codexReuseApp.MatchString(prompt) || declinedCodexHub.MatchString(prompt) {
		return ""
	}
	for _, name := range []string{"CUB_CONFIG", "CUB_CONTEXT", "CUB_SERVER", "CUB_TOKEN"} {
		if os.Getenv(name) != "" {
			return ""
		}
	}
	project := journal.Project(event.Cwd)
	if journal.AdoptedName(project) != "" || journal.HubSuggestionsDeclined(project) {
		return ""
	}
	config := ownerConfig()
	cub := filepath.Join(config, "mini", "cub")
	if !runnable(cub) {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, cub, "context", "get", "-o", "json").Output()
	var selected struct {
		Name       string
		Coordinate struct{ ServerURL string }
	}
	if err != nil || json.Unmarshal(out, &selected) != nil ||
		!managedLocalOwner(config, selected.Name, selected.Coordinate.ServerURL) {
		return ""
	}
	return "ConfigHub: this session already has a local hub selected. Use " + homePath(cub) +
		" space list to find the source app even if cub is absent from PATH. Adopt the new app with --pattern SOURCE. " +
		"Read shared defaults from the source app's base, and leave inherited values out of the new app's own settings."
}

func selectedLocalOwner(cub string) bool {
	client := cubclient.Client{Cub: cub, Config: os.Getenv("CUB_CONFIG"), Context: os.Getenv("CUB_CONTEXT")}
	hub, err := client.Coordinate()
	return err == nil && managedLocalOwner(client.Config, client.Context, hub.ServerURL)
}
