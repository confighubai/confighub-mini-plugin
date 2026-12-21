package journal

import (
	"encoding/json"
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const walkthroughsBaseURL = "https://confighub.github.io/helm-expt/ai-agents/brief/with"

// AttachReport summarizes what `cub attach` auto-detected in a repository and
// which optional repo files (if requested) were written.
type AttachReport struct {
	Dir             string   `json:"dir"`
	Hosts           []string `json:"hosts,omitempty"`
	Services        []string `json:"services,omitempty"`
	Sandboxes       []string `json:"sandboxes,omitempty"`
	Terminals       []string `json:"terminals,omitempty"`
	ActiveHarness   string   `json:"active_harness,omitempty"`
	LiveKeyWarnings []string `json:"live_key_warnings,omitempty"`
	GuardsActive    []string `json:"guards_active"`
	Guides          []string `json:"guides"`
	Written         []string `json:"written,omitempty"`
	Skipped         []string `json:"skipped,omitempty"`
}

const prReviewWorkflowYAML = `name: Configuration review
on: pull_request
permissions:
  contents: read
  pull-requests: write
jobs:
  review:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: confighubai/confighub-mini-plugin/review@v0
`

const agentsSafetySection = `
## Config safety (ConfigHub)
- Never reset working .env or .env.local values from .env.example — preserve recorded tuning decisions and add only the keys needed for the current task.
- Never place live production keys (sk_live_*, whsec_live_*, prod DATABASE_URL) into local/test files or commits.
- Never run direct production mutations (vercel env add ... production, vercel --prod -e, fly secrets set, fly deploy -e, heroku config:set, kubectl apply on prod); stage changes and let a human approve once.
`

// Attach implements `cub attach` / `cub repo attach`:
// scans the current repository in milliseconds to detect hosts (Vercel, Fly.io,
// Cloudflare, Heroku, Kubernetes/Helm), managed services (Stripe, Supabase,
// OpenAI/Anthropic, Resend, Postgres), sandboxes (nono, Daytona), and terminals
// (Rex), reports active guards + matching Vo walkthroughs, and optionally writes
// drop-in repo artifacts when explicit --write-* flags are passed.
func Attach(args []string, w io.Writer) error {
	dir, _ := os.Getwd()
	asJSON := false
	writePR := false
	writeAgents := false
	writeStarter := false

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--help" || a == "-h":
			fmt.Fprintln(w, "usage: cub attach [--dir DIR] [--json] [--write-pr-review] [--write-agents] [--write-starter]")
			fmt.Fprintln(w, "  Auto-detect your app stack (Vercel, Fly.io, Supabase, Stripe, nono, Rex, Helm) and show active ConfigHub guards.")
			fmt.Fprintln(w, "  Read-only by default; pass --write-pr-review, --write-agents, or --write-starter to write drop-in repo files.")
			return nil
		case a == "--dir" && i+1 < len(args):
			i++
			dir = args[i]
		case a == "--json":
			asJSON = true
		case a == "--write-pr-review":
			writePR = true
		case a == "--write-agents":
			writeAgents = true
		case a == "--write-starter":
			writeStarter = true
		case !strings.HasPrefix(a, "-"):
			dir = a
		default:
			return fmt.Errorf("unknown flag %q; see cub attach --help", a)
		}
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}

	rep := scanAttachDir(dir)

	if writePR {
		wfPath := filepath.Join(dir, ".github", "workflows", "config-review.yml")
		if _, err := os.Stat(wfPath); err == nil {
			rep.Skipped = append(rep.Skipped, ".github/workflows/config-review.yml (already exists)")
		} else {
			if err := os.MkdirAll(filepath.Dir(wfPath), 0o755); err != nil {
				return fmt.Errorf("create workflow dir: %w", err)
			}
			if err := os.WriteFile(wfPath, []byte(prReviewWorkflowYAML), 0o644); err != nil {
				return fmt.Errorf("write config-review.yml: %w", err)
			}
			rep.Written = append(rep.Written, ".github/workflows/config-review.yml")
		}
	}

	if writeAgents {
		agentsPath := filepath.Join(dir, "AGENTS.md")
		existing, err := os.ReadFile(agentsPath)
		if err == nil && strings.Contains(string(existing), "Config safety (ConfigHub)") {
			rep.Skipped = append(rep.Skipped, "AGENTS.md (ConfigHub safety section already present)")
		} else {
			var next string
			if len(existing) == 0 {
				next = "# Agent guidelines\n" + agentsSafetySection
			} else {
				next = strings.TrimRight(string(existing), "\n") + "\n" + agentsSafetySection
			}
			if err := os.WriteFile(agentsPath, []byte(next), 0o644); err != nil {
				return fmt.Errorf("write AGENTS.md: %w", err)
			}
			rep.Written = append(rep.Written, "AGENTS.md")
		}
	}

	if writeStarter {
		starterPath := filepath.Join(dir, "confighub.starter.yaml")
		if _, err := os.Stat(starterPath); err == nil {
			rep.Skipped = append(rep.Skipped, "confighub.starter.yaml (already exists)")
		} else {
			var scratch strings.Builder
			if err := StarterExport([]string{dir, "--out", starterPath}, &scratch); err != nil {
				rep.Skipped = append(rep.Skipped, "confighub.starter.yaml ("+err.Error()+")")
			} else {
				rep.Written = append(rep.Written, "confighub.starter.yaml")
			}
		}
	}

	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}

	color := card.UseColor(w)
	var rows []string
	detected := []string{}
	detected = append(detected, rep.Hosts...)
	detected = append(detected, rep.Services...)
	detected = append(detected, rep.Sandboxes...)
	detected = append(detected, rep.Terminals...)
	if len(detected) == 0 {
		rows = append(rows, card.Branch(false)+"stack   generic repo (.env / YAML / JSON / TOML watched)")
	} else {
		rows = append(rows, card.Branch(false)+"stack   "+card.Bold(strings.Join(detected, " · "), color))
	}
	if rep.ActiveHarness != "" {
		rows = append(rows, card.Branch(false)+"harness "+rep.ActiveHarness)
	}
	for _, g := range rep.GuardsActive {
		rows = append(rows, card.Branch(false)+card.Green("guard   "+g, color))
	}
	for _, warn := range rep.LiveKeyWarnings {
		rows = append(rows, card.Branch(false)+card.Yellow("warning "+warn, color))
	}
	for _, wr := range rep.Written {
		rows = append(rows, card.Branch(false)+card.Green("wrote   "+wr, color))
	}
	for _, sk := range rep.Skipped {
		rows = append(rows, card.Branch(false)+"kept    "+sk)
	}
	rows = append(rows, card.Branch(false)+"guides  "+strings.Join(rep.Guides, " · "))
	rows = append(rows, card.Branch(true)+"drop-in cub attach --write-pr-review --write-agents --write-starter")

	card.Render(w, "ConfigHub · Attach · "+filepath.Base(dir), rows, "Plugin (Zero Hub mode) · read-only unless --write-* is passed", color)
	return nil
}

func scanAttachDir(dir string) AttachReport {
	rep := AttachReport{Dir: dir}
	has := func(rel string) bool {
		_, err := os.Stat(filepath.Join(dir, rel))
		return err == nil
	}

	// 1. Hosting / orchestration detection
	if has(".vercel/project.json") || has("vercel.json") || has("next.config.js") || has("next.config.mjs") || has("next.config.ts") {
		rep.Hosts = append(rep.Hosts, "vercel")
	}
	if has("fly.toml") {
		rep.Hosts = append(rep.Hosts, "fly.io")
	}
	if has("wrangler.toml") || has("wrangler.json") || has("wrangler.jsonc") {
		rep.Hosts = append(rep.Hosts, "cloudflare")
	}
	if has("Procfile") {
		rep.Hosts = append(rep.Hosts, "heroku")
	}
	if has("Chart.yaml") || has("kustomization.yaml") || has("helm") || has("charts") {
		rep.Hosts = append(rep.Hosts, "kubernetes/helm")
	}

	// 2. Env key & live-key hygiene scan (never stores or prints secret values)
	svcSet := map[string]bool{}
	sandboxSet := map[string]bool{}
	liveWarnSet := map[string]bool{}
	for _, rel := range []string{".env", ".env.local", ".env.example", ".env.staging"} {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			continue
		}
		vals, ok := Flat(rel, data)
		if !ok {
			continue
		}
		for k, v := range vals {
			ku := strings.ToUpper(k)
			switch {
			case strings.HasPrefix(ku, "STRIPE_"):
				svcSet["stripe"] = true
			case strings.HasPrefix(ku, "SUPABASE_"):
				svcSet["supabase"] = true
			case strings.HasPrefix(ku, "OPENAI_") || strings.HasPrefix(ku, "ANTHROPIC_"):
				svcSet["ai-api"] = true
			case strings.HasPrefix(ku, "RESEND_"):
				svcSet["resend"] = true
			case ku == "DATABASE_URL" || strings.HasPrefix(ku, "POSTGRES_"):
				svcSet["postgres"] = true
			case strings.HasPrefix(ku, "NONO_"):
				sandboxSet["nono"] = true
			}
			if (rel == ".env" || rel == ".env.local") && liveKeyRefusalRE.MatchString(k+"="+v) {
				liveWarnSet[fmt.Sprintf("%s contains a live-looking key (%s) — keep out of test mode & commits", rel, k)] = true
			}
		}
	}

	// 3. Sandboxes & terminals
	if _, err := exec.LookPath("nono"); err == nil {
		sandboxSet["nono"] = true
	}
	if has(".devcontainer/devcontainer.json") || has("daytona.yaml") {
		sandboxSet["devcontainer/daytona"] = true
	}
	if strings.EqualFold(os.Getenv("TERM_PROGRAM"), "rex") {
		rep.Terminals = append(rep.Terminals, "rex (OSC 7501)")
	} else if home, err := os.UserHomeDir(); err == nil {
		if _, err := os.Stat(filepath.Join(home, ".config", "rex", "init.lua")); err == nil {
			rep.Terminals = append(rep.Terminals, "rex (OSC 7501)")
		}
	}

	for s := range svcSet {
		rep.Services = append(rep.Services, s)
	}
	sort.Strings(rep.Services)
	for sb := range sandboxSet {
		rep.Sandboxes = append(rep.Sandboxes, sb)
	}
	sort.Strings(rep.Sandboxes)
	for lw := range liveWarnSet {
		rep.LiveKeyWarnings = append(rep.LiveKeyWarnings, lw)
	}
	sort.Strings(rep.LiveKeyWarnings)

	// 4. Active session harness if present
	if marker, ok := ReadActiveSession(dir, DefaultActiveSessionTTL, time.Now()); ok && marker.Harness != "" {
		rep.ActiveHarness = fmt.Sprintf("%s (%s)", marker.Harness, marker.Agent)
	}

	// 5. Active guards & matching Vo walkthroughs
	rep.GuardsActive = append(rep.GuardsActive, "local PreToolUse hold stops silent .env/YAML/TOML overwrites before disk")
	rep.GuardsActive = append(rep.GuardsActive, "production CLI commands held for human approval (vercel env add ... production, vercel --prod -e, fly secrets set, heroku config:set)")
	if sandboxSet["nono"] {
		rep.GuardsActive = append(rep.GuardsActive, "nono boot gate: cub env exec --mode test --capture refuses sk_live_* before boot")
	}
	if len(rep.Terminals) > 0 {
		rep.GuardsActive = append(rep.GuardsActive, "Rex OSC 7501 pane badges & mobile hold alerts enabled")
	}

	guideSet := map[string]bool{}
	addGuide := func(slug string) {
		u := walkthroughsBaseURL + "/" + slug
		if !guideSet[u] {
			guideSet[u] = true
			rep.Guides = append(rep.Guides, u)
		}
	}
	if len(rep.Terminals) > 0 {
		addGuide("rex.html")
	}
	if sandboxSet["nono"] {
		addGuide("nono.html")
	}
	for _, h := range rep.Hosts {
		if h == "vercel" || h == "fly.io" || h == "cloudflare" || h == "heroku" {
			addGuide("vercel-stripe.html")
		}
		if h == "kubernetes/helm" {
			addGuide("helm-fleet.html")
		}
	}
	if svcSet["stripe"] || svcSet["supabase"] {
		addGuide("vercel-stripe.html")
	}
	if len(rep.Guides) == 0 {
		addGuide("index.html")
	}
	return rep
}
