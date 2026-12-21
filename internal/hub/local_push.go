package hub

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/promote"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

const localPushHelp = `cub local push [COMPONENT...] [--from-context LOCAL] [--to-context CLOUD] [--dry-run] [--no-connect]

Promote apps from your Local Hub to a Cloud Hub (e.g. hub.confighub.com) in one command:
  1. Auto-discovers your Local Hub context and signed-in Cloud Hub context.
  2. Copies Components, Units, Variants, Links, and change history up to the Cloud Hub.
  3. Links the Local Hub to the Cloud Hub as parent so future changes flow via "cub local offer".

Examples:
  cub local push --dry-run
  cub local push
  cub local push checkout-api --to-context acme-prod
`

type hubContextInfo struct {
	Name        string
	ServerURL   string
	User        string
	OrgName     string
	Description string
}

// Test seams for local push.
var (
	localPushListContexts = listHubContexts
	localPushCopy         = promote.Copy
	localPushConnect      = promote.Connect
	localPushFindCub      = findCubBinary
)

func isLocalServerURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasSuffix(h, ".localhost")
}

func isUnconfiguredContextInfo(c hubContextInfo) bool {
	return strings.HasPrefix(c.Description, "Default context created by cub") && strings.TrimSpace(c.User) == ""
}

func listHubContexts(cubBin, cfg string) ([]hubContextInfo, error) {
	cmd := exec.Command(cubBin, "context", "list", "-o", "json")
	cmd.Env = append(withoutEnv(os.Environ(), "CUB_CONFIG", "CUB_CONTEXT"), "CUB_CONFIG="+cfg)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list cub contexts: %w", err)
	}
	var raw []map[string]any
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parse cub context list: %w", err)
	}
	var res []hubContextInfo
	for _, m := range raw {
		coord := object(m["coordinate"])
		meta := object(m["metadata"])
		info := hubContextInfo{
			Name:        str(m["name"]),
			ServerURL:   str(coord["serverURL"]),
			User:        str(coord["user"]),
			OrgName:     str(meta["organizationName"]),
			Description: str(meta["description"]),
		}
		if info.Name != "" && info.ServerURL != "" {
			res = append(res, info)
		}
	}
	return res, nil
}

func resolveLocalPushContexts(contexts []hubContextInfo, fromFlag, toFlag string) (hubContextInfo, hubContextInfo, error) {
	byName := map[string]hubContextInfo{}
	var locals, clouds []hubContextInfo
	for _, c := range contexts {
		byName[c.Name] = c
		if isUnconfiguredContextInfo(c) {
			continue
		}
		if isLocalServerURL(c.ServerURL) {
			locals = append(locals, c)
		} else {
			clouds = append(clouds, c)
		}
	}

	var fromCtx hubContextInfo
	if fromFlag != "" {
		c, ok := byName[fromFlag]
		if !ok {
			return hubContextInfo{}, hubContextInfo{}, fmt.Errorf("local context %q not found; run `cub context list`", fromFlag)
		}
		fromCtx = c
	} else {
		switch len(locals) {
		case 0:
			return hubContextInfo{}, hubContextInfo{}, fmt.Errorf("no Local Hub context found; start one with `cub plugin install server && cub server local up` (or pass --from-context NAME)")
		case 1:
			fromCtx = locals[0]
		default:
			var names []string
			for _, c := range locals {
				names = append(names, c.Name)
			}
			return hubContextInfo{}, hubContextInfo{}, fmt.Errorf("multiple Local Hub contexts found (%s); specify one with --from-context NAME", strings.Join(names, ", "))
		}
	}

	var toCtx hubContextInfo
	if toFlag != "" {
		c, ok := byName[toFlag]
		if !ok {
			return hubContextInfo{}, hubContextInfo{}, fmt.Errorf("cloud context %q not found; sign in with `cub auth login` or run `cub context list`", toFlag)
		}
		toCtx = c
	} else {
		switch len(clouds) {
		case 0:
			return hubContextInfo{}, hubContextInfo{}, fmt.Errorf("no signed-in Cloud Hub context found; sign in first with `cub auth login` (e.g. hub.confighub.com), then re-run `cub local push`")
		case 1:
			toCtx = clouds[0]
		default:
			var names []string
			for _, c := range clouds {
				names = append(names, c.Name)
			}
			return hubContextInfo{}, hubContextInfo{}, fmt.Errorf("multiple Cloud Hub contexts found (%s); specify the target with --to-context NAME", strings.Join(names, ", "))
		}
	}

	if fromCtx.Name == toCtx.Name {
		return hubContextInfo{}, hubContextInfo{}, fmt.Errorf("source and target contexts are both %q; pass a Cloud Hub with --to-context NAME", fromCtx.Name)
	}
	return fromCtx, toCtx, nil
}

// RunLocalPush implements `cub local push`: one-command Local Hub -> Cloud Hub promotion.
func RunLocalPush(args []string, out io.Writer) error {
	if hasHelpFlag(args) {
		fmt.Fprint(out, localPushHelp)
		return nil
	}
	flags := words.NewFlags("local push")
	fromFlag := flags.String("from-context", "", "Local Hub cub context (auto-detected if omitted)")
	toFlag := flags.String("to-context", "", "Target Cloud Hub cub context (auto-detected if omitted)")
	dryRun := flags.Bool("dry-run", false, "show what would be pushed and linked without modifying either hub")
	noConnect := flags.Bool("no-connect", false, "copy Components up without linking the Local Hub to the Cloud Hub")
	var components []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		components = append(components, strings.Split(rest[0], ",")...)
		rest = rest[1:]
	}

	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cfg = filepath.Join(home, ".confighub")
		}
	}
	cubBin := localPushFindCub(cfg)
	if cubBin == "" {
		var err error
		cubBin, err = ensureOpenSourceTools(cfg, false, false, out)
		if err != nil {
			return err
		}
	}

	contexts, err := localPushListContexts(cubBin, cfg)
	if err != nil {
		return err
	}
	fromCtx, toCtx, err := resolveLocalPushContexts(contexts, strings.TrimSpace(*fromFlag), strings.TrimSpace(*toFlag))
	if err != nil {
		return err
	}

	scopeLabel := "all Local Hub Components"
	if len(components) > 0 {
		scopeLabel = strings.Join(components, ", ")
	}
	fmt.Fprintf(out, "Local Hub:  %s (%s)\n", fromCtx.Name, fromCtx.ServerURL)
	fmt.Fprintf(out, "Cloud Hub:  %s (%s)\n", toCtx.Name, toCtx.ServerURL)
	fmt.Fprintf(out, "Components: %s\n", scopeLabel)

	copyArgs := []string{"--to-context", toCtx.Name}
	connectArgs := []string{"--to-context", toCtx.Name}
	if *dryRun {
		copyArgs = append(copyArgs, "--dry-run")
		connectArgs = append(connectArgs, "--dry-run")
	}
	copyArgs = append(copyArgs, components...)
	connectArgs = append(connectArgs, components...)

	if *dryRun {
		fmt.Fprintf(out, "Dry run — would run:\n")
		fmt.Fprintf(out, "  1. copy    --from %s --to-context %s %s\n", fromCtx.Name, toCtx.Name, strings.Join(components, " "))
		if !*noConnect {
			fmt.Fprintf(out, "  2. connect --from %s --to-context %s %s\n", fromCtx.Name, toCtx.Name, strings.Join(components, " "))
		}
		fmt.Fprintf(out, "Web GUI:    %s\n", strings.TrimRight(toCtx.ServerURL, "/"))
		return nil
	}

	prevCfg, hadCfg := os.LookupEnv("CUB_CONFIG")
	prevCtx, hadCtx := os.LookupEnv("CUB_CONTEXT")
	_ = os.Setenv("CUB_CONFIG", cfg)
	_ = os.Setenv("CUB_CONTEXT", fromCtx.Name)
	defer func() {
		if hadCfg {
			_ = os.Setenv("CUB_CONFIG", prevCfg)
		} else {
			_ = os.Unsetenv("CUB_CONFIG")
		}
		if hadCtx {
			_ = os.Setenv("CUB_CONTEXT", prevCtx)
		} else {
			_ = os.Unsetenv("CUB_CONTEXT")
		}
	}()

	if err := localPushCopy(cubBin, copyArgs); err != nil {
		return fmt.Errorf("copy to %s: %w", toCtx.Name, err)
	}
	if !*noConnect {
		if err := localPushConnect(cubBin, connectArgs); err != nil {
			return fmt.Errorf("connect %s to %s: %w", fromCtx.Name, toCtx.Name, err)
		}
	}
	fmt.Fprintf(out, "\nPushed to %s (%s).\n", toCtx.Name, strings.TrimRight(toCtx.ServerURL, "/"))
	fmt.Fprintf(out, "Open Web GUI: %s\n", strings.TrimRight(toCtx.ServerURL, "/"))
	if !*noConnect {
		fmt.Fprintf(out, "Future local changes can be offered up with: cub local offer\n")
	}
	return nil
}
