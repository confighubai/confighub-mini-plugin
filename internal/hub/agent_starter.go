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
  cub agent starter --save [--dir DIR] [--out FILE] [--dry-run]     # save this repo's locks & guardrails to confighub.starter.yaml
  cub agent starter apply [FILE] [--space SPACE] [--dir DIR] [--dry-run] [--no-lock] [--json]
  cub agent starter [list] [--dir DIR] [--json]
  cub agent starter inspect <NAME> [--json]
  cub agent starter <NAME> [--space SPACE] [--dir DIR] [--dry-run] [--no-lock] [--save] [--out FILE] [--json]

What applying a starter does (Stage Zero — offline, zero secrets):
  1. Connects the matching stack(s) to this Space (connections.json)
  2. Appends missing secret-free defaults + reasons to .env.example (never touches .env)
  3. Locks each starter guardrail in this Space with its rationale (use --no-lock to skip)
  4. With --save, validates and writes confighub.starter.yaml (your explicit locks & reasoned guardrails) so teammates cloning this repo can run:
       cub agent starter apply

Aliases:
  fly -> rails-fly · nextjs -> nextjs-vercel · resend -> resend-mail
  flux -> kustomize-flux · argocd -> kustomize-argocd · ssm -> parameter-store
  temporal -> temporal-worker · configmap -> yaml-configmap

Examples:
  cub agent starter --save
  cub agent starter apply
  cub agent starter list
  cub agent starter inspect vercel
  cub agent starter vercel --space shop-staging --save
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

func normalizeStarterToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, ".yaml")
	s = strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(s)
	return s
}

func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	m, n := len(ar), len(br)
	if m == 0 {
		return n
	}
	if n == 0 {
		return m
	}
	prev := make([]int, n+1)
	curr := make([]int, n+1)
	for j := 0; j <= n; j++ {
		prev[j] = j
	}
	for i := 1; i <= m; i++ {
		curr[0] = i
		for j := 1; j <= n; j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			best := del
			if ins < best {
				best = ins
			}
			if sub < best {
				best = sub
			}
			curr[j] = best
		}
		prev, curr = curr, prev
	}
	return prev[n]
}

func wrapList(items []string, maxWidth int) string {
	var lines []string
	cur := "  "
	for i, it := range items {
		sep := ", "
		if i == len(items)-1 {
			sep = ""
		}
		token := it + sep
		if len(cur)+len(token) > maxWidth && cur != "  " {
			lines = append(lines, strings.TrimRight(cur, " "))
			cur = "  " + token
		} else {
			cur += token
		}
	}
	if cur != "  " {
		lines = append(lines, strings.TrimRight(cur, " "))
	}
	return strings.Join(lines, "\n")
}

func findBuiltinStarter(name string) (*starter.Manifest, error) {
	want := strings.ToLower(strings.TrimSpace(name))
	want = strings.TrimSuffix(want, ".yaml")
	if alias, ok := starterAliases[want]; ok {
		want = alias
	}
	normWant := normalizeStarterToken(want)
	if alias, ok := starterAliases[normWant]; ok {
		want = alias
		normWant = normalizeStarterToken(alias)
	}
	all, err := loadBuiltinStarters()
	if err != nil {
		return nil, err
	}
	for _, m := range all {
		if strings.ToLower(m.Starter) == want || normalizeStarterToken(m.Starter) == normWant {
			return m, nil
		}
	}
	// Fuzzy suggestion (edit distance or prefix/substring match) + wrapped <=76-col list.
	var names []string
	bestName := ""
	bestDist := 999
	for _, m := range all {
		names = append(names, m.Starter)
		nm := normalizeStarterToken(m.Starter)
		d := editDistance(normWant, nm)
		if strings.Contains(nm, normWant) || strings.Contains(normWant, nm) {
			if d > 1 {
				d = 1
			}
		}
		if d < bestDist {
			bestDist = d
			bestName = m.Starter
		}
	}
	hint := ""
	if bestName != "" && bestDist <= 4 {
		hint = fmt.Sprintf(" — did you mean %q?", bestName)
	}
	return nil, fmt.Errorf("unknown starter %q%s\nAvailable starters:\n%s", name, hint, wrapList(names, 76))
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
		save    bool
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
		case a == "--save":
			save = true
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

	cwd := strings.TrimSpace(dir)
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	project := journal.Project(cwd)
	if project == "" {
		project = cwd
	}

	if len(pos) == 0 && save {
		target := outFile
		if target == "" {
			target = filepath.Join(project, "confighub.starter.yaml")
		}
		var buf bytes.Buffer
		if err := journal.StarterExport([]string{project}, &buf); err != nil {
			return err
		}
		if _, err := starter.Parse(filepath.Base(target), buf.Bytes()); err != nil {
			return fmt.Errorf("starter --save self-check failed (nothing written): %w", err)
		}
		if dryRun {
			_, err := w.Write(buf.Bytes())
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, buf.Bytes(), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(w, "Exported and validated starter blueprint at %s (teammates run: cub agent starter apply)\n", target)
		return nil
	}
	if len(pos) == 0 || pos[0] == "list" {
		return renderStarterList(w, project, asJSON)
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

	var m *starter.Manifest
	var err error
	if pos[0] == "apply" {
		manifestPath := filepath.Join(project, "confighub.starter.yaml")
		if len(pos) >= 2 {
			manifestPath = pos[1]
		}
		raw, rerr := os.ReadFile(manifestPath)
		if rerr != nil {
			return fmt.Errorf("read %s: %w (run 'cub agent starter <name> --save' to create one)", manifestPath, rerr)
		}
		m, err = starter.Parse(filepath.Base(manifestPath), raw)
		if err != nil {
			return fmt.Errorf("parse %s: %w", manifestPath, err)
		}
	} else {
		m, err = findBuiltinStarter(pos[0])
		if err != nil {
			return err
		}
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
			// Never lock unreasoned fallback defaults exported from repos with zero locks/reasons.
			if strings.HasPrefix(strings.TrimSpace(d.Reason), "Default from ") {
				continue
			}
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

	// 4. Optional starter YAML export (--out FILE or --save -> confighub.starter.yaml)
	if save && outFile == "" {
		outFile = filepath.Join(project, "confighub.starter.yaml")
	}
	if outFile != "" {
		res.ExportedYAML = outFile
		if !dryRun {
			if save {
				var buf bytes.Buffer
				if err := journal.StarterExport([]string{project}, &buf); err == nil {
					if _, perr := starter.Parse(filepath.Base(outFile), buf.Bytes()); perr == nil {
						if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
							return err
						}
						if err := os.WriteFile(outFile, buf.Bytes(), 0o644); err != nil {
							return err
						}
					} else {
						if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
							return err
						}
						if err := os.WriteFile(outFile, m.Raw, 0o644); err != nil {
							return err
						}
					}
				} else {
					if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
						return err
					}
					if err := os.WriteFile(outFile, m.Raw, 0o644); err != nil {
						return err
					}
				}
			} else {
				if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(outFile, m.Raw, 0o644); err != nil {
					return err
				}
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
	totalLocks := len(journal.ListLocks(project))
	allStacks := journal.ListSpaceConnections(project)
	lines := []string{
		card.Branch(false) + fmt.Sprintf("space        %s %s (%s)", card.Green("●", color), res.Space, res.SpaceScope),
		card.Branch(false) + fmt.Sprintf("about        %s", m.About),
	}
	if len(allStacks) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("stacks       %s %s", card.Green("✓", color), strings.Join(allStacks, ", ")))
	} else if len(res.ConnectedStacks) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("stacks       %s connected %s", card.Green("✓", color), strings.Join(res.ConnectedStacks, ", ")))
	}
	if len(pos) > 0 && pos[0] != "apply" && !strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(pos[0]), ".yaml"), m.Starter) {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("alias        %s resolved %q -> %q", card.Dim("·", color), pos[0], m.Starter))
	}
	if len(res.DefaultsAdded) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf(".env.example %s %d default(s): %s", card.Green("✓", color), len(res.DefaultsAdded), strings.Join(res.DefaultsAdded, ", ")))
	} else if len(res.DefaultsKept) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf(".env.example %s kept existing key(s): %s", card.Dim("·", color), strings.Join(res.DefaultsKept, ", ")))
	}
	if len(res.LocksArmed) > 0 {
		lockNote := fmt.Sprintf("armed %d lock(s)", len(res.LocksArmed))
		if totalLocks > len(res.LocksArmed) {
			lockNote = fmt.Sprintf("armed %d lock(s) (%d total in Space)", len(res.LocksArmed), totalLocks)
		}
		lines = append(lines, card.Branch(false)+fmt.Sprintf("locks        %s %s", card.Yellow("🔒", color), lockNote))
		shown := 0
		for _, d := range m.Defaults {
			if d.Reason == "" || shown >= 4 {
				continue
			}
			shown++
			lines = append(lines, card.Branch(false)+fmt.Sprintf("  guard      %s — %s", card.Bold(d.Key, color), d.Reason))
		}
	}
	if res.ExportedYAML != "" {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("blueprint    %s %s (promoted Space defaults & locks — teammates run: cub agent starter apply)", card.Green("✓", color), filepath.Base(res.ExportedYAML)))
	}
	nextCmd := fmt.Sprintf("cub agent card --space %s · cub agent <claude|codex|agy> --space %s", res.Space, res.Space)
	lines = append(lines, card.Branch(true)+fmt.Sprintf("next         %s", nextCmd))
	card.Render(w, fmt.Sprintf("ConfigHub · %s starter %q (v%d)", verb, m.Starter, m.Version), lines, "secret-free · never touches .env · add --save to share confighub.starter.yaml", color)
	return nil
}

func detectRecommendedStarters(project string) []string {
	has := func(rel string) bool {
		_, err := os.Stat(filepath.Join(project, rel))
		return err == nil
	}
	var rec []string
	if has("vercel.json") || has("next.config.js") || has("next.config.mjs") || has("next.config.ts") {
		rec = append(rec, "nextjs-vercel")
	}
	if has("fly.toml") {
		rec = append(rec, "rails-fly")
	}
	if has("kustomization.yaml") || has("Chart.yaml") {
		rec = append(rec, "kustomize-flux")
	}
	if has(".env") || has(".env.example") {
		if raw, err := os.ReadFile(filepath.Join(project, ".env.example")); err == nil {
			s := string(raw)
			if strings.Contains(s, "STRIPE_") {
				rec = append(rec, "stripe")
			}
			if strings.Contains(s, "OPENAI_") {
				rec = append(rec, "openai")
			}
			if strings.Contains(s, "SUPABASE_") {
				rec = append(rec, "supabase")
			}
		}
	}
	return rec
}

func renderStarterList(w io.Writer, project string, asJSON bool) error {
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
	var lines []string
	if _, err := os.Stat(filepath.Join(project, "confighub.starter.yaml")); err == nil {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("%s confighub.starter.yaml found — run: cub agent starter apply", card.Green("★", color)))
	} else if rec := detectRecommendedStarters(project); len(rec) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("%s Recommended for this repo: %s", card.Green("★", color), strings.Join(rec, ", ")))
	}
	for i, m := range all {
		about := m.About
		if len(about) > 54 {
			about = about[:51] + "..."
		}
		lines = append(lines, card.Branch(i == len(all)-1)+fmt.Sprintf("%-18s %s (%d)", card.Bold(m.Starter, color), about, len(m.Defaults)))
	}
	card.Render(w, fmt.Sprintf("ConfigHub · %d Built-In Stage-Zero Starters (offline)", len(all)), lines, "Try: cub agent starter vercel --save · cub agent starter apply", color)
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
