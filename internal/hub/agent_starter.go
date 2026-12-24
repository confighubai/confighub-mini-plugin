package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/starter"
	"github.com/confighubai/confighub-mini-plugin/starters"
)

const agentStarterHelp = `cub agent starter: apply curated, secret-free ConfigHub starters in Stage Zero (offline).

Usage:
  cub agent starter [list] [--json]
  cub agent starter inspect <NAME> [--json]
  cub agent starter <NAME> [--space SPACE] [--dir DIR] [--dry-run] [--no-lock] [--out FILE] [--json]

What applying a starter does (Stage Zero — offline, zero secrets):
  1. Connects the matching stack(s) to this Space (connections.json)
  2. Appends missing secret-free defaults + reasons to .env.example (never touches .env)
  3. Locks each starter default in this Space with its rationale (use --no-lock to skip)
  4. Ready to graduate to Local or Cloud Hub anytime via: cub agent push --apply-guards

Aliases:
  fly -> rails-fly · nextjs -> nextjs-vercel · resend -> resend-mail
  flux -> kustomize-flux · argocd -> kustomize-argocd · ssm -> parameter-store
  temporal -> temporal-worker · configmap -> yaml-configmap

Examples:
  cub agent starter list
  cub agent starter inspect vercel
  cub agent starter vercel --dry-run
  cub agent starter stripe --space shop-staging
  cub agent starter nono --space shop-staging
`

var starterAliases = map[string]string{
	"fly":        "rails-fly",
	"flyio":      "rails-fly",
	"nextjs":     "nextjs-vercel",
	"next":       "nextjs-vercel",
	"resend":     "resend-mail",
	"flux":       "kustomize-flux",
	"argocd":     "kustomize-argocd",
	"argo":       "kustomize-argocd",
	"ssm":        "parameter-store",
	"temporal":   "temporal-worker",
	"configmap":  "yaml-configmap",
	"appconfig":  "yaml-configmap",
}

// starterStackMap maps a starter name to the canonical `cub agent connect`
// stack name(s) that should be attached durably to the Space.
var starterStackMap = map[string][]string{
	"vercel":           {"vercel"},
	"nextjs-vercel":    {"vercel"},
	"rails-fly":        {"fly"},
	"stripe":           {"stripe"},
	"supabase":         {"supabase"},
	"openai":           {"openai"},
	"resend-mail":      {"resend"},
	"kustomize-flux":   {"flux"},
	"kustomize-argocd": {"argocd"},
}

func loadBuiltinStarters() ([]*starter.Manifest, error) {
	entries, err := fs.ReadDir(starters.BuiltinFS, ".")
	if err != nil {
		return nil, fmt.Errorf("read embedded starters: %w", err)
	}
	var out []*starter.Manifest
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		raw, err := fs.ReadFile(starters.BuiltinFS, e.Name())
		if err != nil {
			return nil, fmt.Errorf("read embedded starter %s: %w", e.Name(), err)
		}
		m, err := starter.Parse(e.Name(), raw)
		if err != nil {
			return nil, fmt.Errorf("parse embedded starter %s: %w", e.Name(), err)
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Starter < out[j].Starter })
	return out, nil
}

func findBuiltinStarter(name string) (*starter.Manifest, error) {
	want := strings.ToLower(strings.TrimSpace(name))
	want = strings.TrimSuffix(want, ".yaml")
	if alias, ok := starterAliases[want]; ok {
		want = alias
	}
	all, err := loadBuiltinStarters()
	if err != nil {
		return nil, err
	}
	for _, m := range all {
		if strings.ToLower(m.Starter) == want {
			return m, nil
		}
	}
	var names []string
	for _, m := range all {
		names = append(names, m.Starter)
	}
	return nil, fmt.Errorf("unknown starter %q (available: %s)", name, strings.Join(names, ", "))
}

type starterListEntry struct {
	Name     string   `json:"name"`
	Version  int      `json:"version"`
	About    string   `json:"about"`
	Defaults int      `json:"defaults"`
	Owns     []string `json:"owns,omitempty"`
}

type starterApplyResult struct {
	Starter         string   `json:"starter"`
	Space           string   `json:"space"`
	SpaceScope      string   `json:"space_scope"`
	DryRun          bool     `json:"dry_run"`
	ConnectedStacks []string `json:"connected_stacks,omitempty"`
	DefaultsAdded   []string `json:"defaults_added,omitempty"`
	DefaultsKept    []string `json:"defaults_kept,omitempty"`
	LocksArmed      []string `json:"locks_armed,omitempty"`
	EnvExamplePath  string   `json:"env_example_path,omitempty"`
	ExportedYAML    string   `json:"exported_yaml,omitempty"`
}

func agentStarter(args []string, w io.Writer) error {
	var (
		dir     string
		space   string
		outFile string
		dryRun  bool
		noLock  bool
		asJSON  bool
		pos     []string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help" || a == "help":
			fmt.Fprint(w, agentStarterHelp)
			return nil
		case a == "--dry-run":
			dryRun = true
		case a == "--no-lock":
			noLock = true
		case a == "--json":
			asJSON = true
		case a == "--dir" && i+1 < len(args):
			i++
			dir = args[i]
		case strings.HasPrefix(a, "--dir="):
			dir = strings.TrimPrefix(a, "--dir=")
		case a == "--space" && i+1 < len(args):
			i++
			space = args[i]
		case strings.HasPrefix(a, "--space="):
			space = strings.TrimPrefix(a, "--space=")
		case a == "--out" && i+1 < len(args):
			i++
			outFile = args[i]
		case strings.HasPrefix(a, "--out="):
			outFile = strings.TrimPrefix(a, "--out=")
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("cub agent starter: unknown flag %q (run 'cub agent starter --help')", a)
		default:
			pos = append(pos, a)
		}
	}

	if len(pos) == 0 || pos[0] == "list" {
		return renderStarterList(w, asJSON)
	}
	if pos[0] == "inspect" {
		if len(pos) < 2 {
			return fmt.Errorf("usage: cub agent starter inspect <NAME>")
		}
		m, err := findBuiltinStarter(pos[1])
		if err != nil {
			return err
		}
		return renderStarterInspect(w, m, asJSON)
	}

	m, err := findBuiltinStarter(pos[0])
	if err != nil {
		return err
	}

	cwd := strings.TrimSpace(dir)
	if cwd == "" {
		cwd, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	project := journal.Project(cwd)
	if project == "" {
		project = cwd
	}

	restore, err := journal.WithSpace(space)
	if err != nil {
		return err
	}
	defer restore()

	spaceName, spaceScope := journal.SpaceScopeSummary(project)
	res := starterApplyResult{
		Starter:    m.Starter,
		Space:      spaceName,
		SpaceScope: spaceScope,
		DryRun:     dryRun,
	}

	// 1. Connect matching stack(s) to Space
	stacks := starterStackMap[m.Starter]
	if len(stacks) > 0 {
		res.ConnectedStacks = stacks
		if !dryRun {
			if _, err := journal.AddSpaceConnections(project, stacks); err != nil {
				return err
			}
		}
	}

	// 2. Append missing secret-free defaults into .env.example (never touch .env)
	if len(m.Defaults) > 0 {
		envExample := filepath.Join(project, ".env.example")
		res.EnvExamplePath = envExample
		existing := readEnvExampleKeys(envExample)
		var toAppend strings.Builder
		for _, d := range m.Defaults {
			if existing[d.Key] {
				res.DefaultsKept = append(res.DefaultsKept, d.Key)
				continue
			}
			res.DefaultsAdded = append(res.DefaultsAdded, d.Key)
			if d.Reason != "" {
				fmt.Fprintf(&toAppend, "# %s\n", d.Reason)
			}
			fmt.Fprintf(&toAppend, "%s=%s\n", d.Key, d.Value)
		}
		if !dryRun && toAppend.Len() > 0 {
			var prefix string
			if raw, err := os.ReadFile(envExample); err == nil && len(raw) > 0 {
				prefix = string(raw)
				if !strings.HasSuffix(prefix, "\n") {
					prefix += "\n"
				}
				prefix += "\n"
			}
			header := fmt.Sprintf("# ConfigHub starter: %s (v%d — secret-free defaults)\n", m.Starter, m.Version)
			if err := os.WriteFile(envExample, []byte(prefix+header+toAppend.String()), 0o644); err != nil {
				return err
			}
		}
	}

	// 3. Arm local Space field locks with starter rationale unless --no-lock
	if !noLock && len(m.Defaults) > 0 {
		for _, d := range m.Defaults {
			res.LocksArmed = append(res.LocksArmed, d.Key)
			if !dryRun {
				reason := d.Reason
				if reason == "" {
					reason = fmt.Sprintf("starter %s default (%s)", m.Starter, d.Value)
				}
				var sink bytes.Buffer
				lockArgs := []string{"--dir", project, d.Key, "--reason", reason}
				if err := journal.FieldLocks(lockArgs, &sink); err != nil {
					return err
				}
			}
		}
	}

	// 4. Optional starter YAML export (--out FILE)
	if outFile != "" {
		res.ExportedYAML = outFile
		if !dryRun {
			if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(outFile, m.Raw, 0o644); err != nil {
				return err
			}
		}
	}

	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}

	color := card.UseColor(w)
	verb := "Applied"
	if dryRun {
		verb = "Dry-run"
	}
	lines := []string{
		card.Branch(false) + fmt.Sprintf("space        %s %s (%s)", card.Green("●", color), res.Space, res.SpaceScope),
		card.Branch(false) + fmt.Sprintf("about        %s", m.About),
	}
	if len(res.ConnectedStacks) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("stacks       %s connected %s", card.Green("✓", color), strings.Join(res.ConnectedStacks, ", ")))
	}
	if len(res.DefaultsAdded) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf(".env.example %s %d default(s): %s", card.Green("✓", color), len(res.DefaultsAdded), strings.Join(res.DefaultsAdded, ", ")))
	} else if len(res.DefaultsKept) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf(".env.example %s kept existing key(s): %s", card.Dim("·", color), strings.Join(res.DefaultsKept, ", ")))
	}
	if len(res.LocksArmed) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("locks        %s armed %d lock(s) with starter reasons", card.Yellow("🔒", color), len(res.LocksArmed)))
	}
	if res.ExportedYAML != "" {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("yaml         %s %s", card.Green("✓", color), res.ExportedYAML))
	}
	nextCmd := fmt.Sprintf("cub agent card --space %s · cub agent claude --space %s · cub agent push --cloud --space %s", res.Space, res.Space, res.Space)
	lines = append(lines, card.Branch(true)+fmt.Sprintf("next         %s", nextCmd))
	card.Render(w, fmt.Sprintf("ConfigHub · %s starter %q (v%d)", verb, m.Starter, m.Version), lines, "secret-free defaults · never touches .env secrets · promote anytime with cub agent push", color)
	return nil
}

func renderStarterList(w io.Writer, asJSON bool) error {
	all, err := loadBuiltinStarters()
	if err != nil {
		return err
	}
	if asJSON {
		entries := make([]starterListEntry, 0, len(all))
		for _, m := range all {
			entries = append(entries, starterListEntry{
				Name:     m.Starter,
				Version:  m.Version,
				About:    m.About,
				Defaults: len(m.Defaults),
				Owns:     m.Owns,
			})
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	color := card.UseColor(w)
	lines := make([]string, 0, len(all))
	for i, m := range all {
		about := m.About
		if len(about) > 74 {
			about = about[:71] + "..."
		}
		lines = append(lines, card.Branch(i == len(all)-1)+fmt.Sprintf("%-18s %s (%d defaults)", card.Bold(m.Starter, color), about, len(m.Defaults)))
	}
	card.Render(w, fmt.Sprintf("ConfigHub · %d Built-In Stage-Zero Starters (offline · secret-free)", len(all)), lines, "Try: cub agent starter vercel --dry-run · cub agent starter stripe · cub agent starter inspect nono", color)
	return nil
}

func renderStarterInspect(w io.Writer, m *starter.Manifest, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"starter":  m.Starter,
			"version":  m.Version,
			"about":    m.About,
			"owns":     m.Owns,
			"defaults": m.Defaults,
			"wires":    m.Wires,
		})
	}
	color := card.UseColor(w)
	lines := []string{
		card.Branch(false) + fmt.Sprintf("about    %s", m.About),
	}
	if len(m.Owns) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("owns     %s", strings.Join(m.Owns, ", ")))
	}
	for i, d := range m.Defaults {
		last := i == len(m.Defaults)-1
		lines = append(lines, card.Branch(last)+fmt.Sprintf("%s=%s — %s", card.Bold(d.Key, color), d.Value, d.Reason))
	}
	if len(m.Defaults) == 0 {
		lines = append(lines, card.Branch(true)+"no static defaults (manifest wires rules/GitOps structure)")
	}
	card.Render(w, fmt.Sprintf("ConfigHub · Starter %q (v%d)", m.Starter, m.Version), lines, fmt.Sprintf("Apply in Stage Zero: cub agent starter %s [--dry-run]", m.Starter), color)
	return nil
}

func readEnvExampleKeys(path string) map[string]bool {
	keys := map[string]bool{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return keys
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, _, ok := strings.Cut(line, "="); ok {
			k = strings.TrimSpace(strings.TrimPrefix(k, "export "))
			if k != "" {
				keys[k] = true
			}
		}
	}
	return keys
}
