package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/agentauth"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

const defaultCloudHubURL = "https://hub.confighub.com"

// PullLocksFromHub implements `cub agent pull-locks [--space SPACE] [--dir DIR] [--server URL] [--quiet]`.
// It fetches the `field-locks` Unit promoted via `cub agent push --cloud` from a
// shared ConfigHub Hub Space and caches it locally in `hub-locks.json` so
// `PreToolUse` stays 100% offline (<7 ms) while fresh Coder/Daytona containers
// immediately inherit team/sibling-container locks without needing a Git commit.
func PullLocksFromHub(args []string, w io.Writer) error {
	flags := words.NewAgentFlags("pull-locks")
	dir := flags.String("dir", "", "the folder (default: current directory)")
	spaceFlag := flags.String("space", "", "ConfigHub Space to pull field-locks from (defaults to CONFIGHUB_SPACE or <repo>-locks)")
	serverURL := flags.String("server", "", "ConfigHub Hub URL when using CUB_TOKEN (defaults to CUB_SERVER or https://hub.confighub.com)")
	quiet := flags.Bool("quiet", false, "suppress status output on success or when no remote locks exist")
	if err := words.Parse(flags, args); err != nil {
		return err
	}

	restoreSpace, err := journal.WithSpace(*spaceFlag)
	if err != nil {
		return err
	}
	defer restoreSpace()

	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, aerr := filepath.Abs(cwd); aerr == nil {
		cwd = abs
	}
	project := journal.Project(cwd)

	space := strings.TrimSpace(journal.ActiveSpace())
	if space == "" {
		baseSlug := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(filepath.Base(project)), "-"), "-")
		if baseSlug == "" {
			baseSlug = "project"
		}
		space = baseSlug + "-locks"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	raw, source, err := fetchHubFieldLocksRaw(ctx, space, strings.TrimSpace(*serverURL))
	if err != nil {
		if errors.Is(err, agentauth.ErrUnitNotFound) {
			if serr := journal.SaveHubLocks(project, nil); serr != nil {
				return serr
			}
			if !*quiet {
				fmt.Fprintf(w, "No field-locks Unit found in Space %q (%s); local hub lock cache cleared.\n", space, source)
			}
			return nil
		}
		return err
	}

	locks := parseHubLocksYAML(raw)
	if err := journal.SaveHubLocks(project, locks); err != nil {
		return err
	}
	if !*quiet {
		if len(locks) == 0 {
			fmt.Fprintf(w, "Synced Space %q (%s): 0 active field lock(s).\n", space, source)
		} else {
			keys := make([]string, len(locks))
			for i, fl := range locks {
				keys[i] = fl.Key
			}
			fmt.Fprintf(w, "Synced %d field lock(s) from Space %q (%s): %s\n", len(locks), space, source, strings.Join(keys, ", "))
		}
	}
	return nil
}

// syncHubLocksBestEffort silently refreshes `hub-locks.json` at SessionStart
// when CONFIGHUB_SPACE is set AND a Hub token or configured cub context exists.
// Bounded to 1.2s and strictly fail-open so offline laptops never block.
func syncHubLocksBestEffort(cwd string) {
	if !journal.Recording() {
		return
	}
	space := strings.TrimSpace(journal.ActiveSpace())
	if space == "" {
		return
	}
	token := strings.TrimSpace(os.Getenv("CUB_TOKEN"))
	hasCubContext := false
	if token == "" {
		cfg, _ := personConfig()
		if cub := findCubBinary(cfg); cub != "" {
			ctxName := os.Getenv("CUB_CONTEXT")
			if ctxName == "" {
				ctxName = currentContextIn(cub, cfg)
			}
			hasCubContext = ctxName != "" && !isUnconfiguredDefaultContext(cub, cfg, ctxName)
		}
	}
	if token == "" && !hasCubContext {
		return
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	project := journal.Project(cwd)
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	raw, _, err := fetchHubFieldLocksRaw(ctx, space, "")
	if err != nil {
		if errors.Is(err, agentauth.ErrUnitNotFound) {
			_ = journal.SaveHubLocks(project, nil)
		}
		return
	}
	_ = journal.SaveHubLocks(project, parseHubLocksYAML(raw))
}

func fetchHubFieldLocksRaw(ctx context.Context, space, serverOverride string) ([]byte, string, error) {
	// Path 1: Direct HTTPS with CUB_TOKEN (works inside slim <7 MB Coder/Daytona
	// containers with ZERO full `cub` CLI installed).
	if token := strings.TrimSpace(os.Getenv("CUB_TOKEN")); token != "" {
		hubURL := serverOverride
		if hubURL == "" {
			hubURL = strings.TrimSpace(os.Getenv("CUB_SERVER"))
		}
		if hubURL == "" {
			hubURL = defaultCloudHubURL
		}
		raw, err := agentauth.ReadNativeUnitData(ctx, hubURL, token, space, "field-locks")
		return raw, hubURL, err
	}

	// Path 2: Signed-in local `cub` CLI context.
	cfg, _ := personConfig()
	cub := findCubBinary(cfg)
	if cub == "" {
		return nil, "", fmt.Errorf("pull-locks requires either CUB_TOKEN (for slim containers) or a signed-in cub CLI ('cub auth login')")
	}
	ctxName := os.Getenv("CUB_CONTEXT")
	if ctxName == "" {
		ctxName = currentContextIn(cub, cfg)
	}
	if ctxName == "" || isUnconfiguredDefaultContext(cub, cfg, ctxName) {
		return nil, "", fmt.Errorf("no active ConfigHub Hub context found (set CUB_TOKEN or run 'cub auth login')")
	}
	cmd := exec.CommandContext(ctx, cub, "unit", "get-data", "field-locks", "--space", space)
	env := os.Environ()
	if cfg != "" {
		env = append(withoutEnv(env, "CUB_CONFIG"), "CUB_CONFIG="+cfg)
	}
	env = append(withoutEnv(env, "CUB_CONTEXT"), "CUB_CONTEXT="+ctxName)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.ToLower(string(out))
		if strings.Contains(msg, "not found") || strings.Contains(msg, "404") || strings.Contains(msg, "does not exist") {
			return nil, "context " + ctxName, agentauth.ErrUnitNotFound
		}
		return nil, "context " + ctxName, fmt.Errorf("cub unit get-data field-locks --space %s: %w (%s)", space, err, strings.TrimSpace(string(out)))
	}
	return out, "context " + ctxName, nil
}

// parseHubLocksYAML parses the schema_version: 1 YAML payload produced by locksToHub().
func parseHubLocksYAML(raw []byte) []journal.FieldLock {
	var out []journal.FieldLock
	var cur *journal.FieldLock
	flush := func() {
		if cur != nil && strings.TrimSpace(cur.Key) != "" {
			cur.Key = strings.TrimSpace(cur.Key)
			out = append(out, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "- key:") {
			flush()
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "- key:"))
			cur = &journal.FieldLock{Key: unquoteLockYAML(val)}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "reason:"):
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "reason:"))
			cur.Reason = unquoteLockYAML(val)
		case strings.HasPrefix(trimmed, "locked_by:"):
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "locked_by:"))
			cur.LockedBy = unquoteLockYAML(val)
		case strings.HasPrefix(trimmed, "locked_at:"):
			val := unquoteLockYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "locked_at:")))
			if t, err := time.Parse(time.RFC3339, val); err == nil {
				cur.LockedAt = t
			}
		}
	}
	flush()
	return out
}

func unquoteLockYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var u string
		if json.Unmarshal([]byte(s), &u) == nil {
			return u
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}
