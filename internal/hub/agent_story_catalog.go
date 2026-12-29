package hub

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

const walkthroughBaseURL = "https://confighub.github.io/helm-expt/ai-agents/docs/examples/walkthroughs/"
const walkthroughRawBaseURL = "https://raw.githubusercontent.com/confighubai/confighub-mini-plugin/main/examples/walkthroughs/"

// storySpec defines one playable ConfigHub field story, tool walkthrough, or starter journey.
type storySpec struct {
	Slug            string   `json:"slug"`
	Number          int      `json:"number,omitempty"`
	Flagship        bool     `json:"flagship,omitempty"`
	Kind            string   `json:"kind"` // "flagship", "story", "tool", "starter", "service"
	Title           string   `json:"title"`
	Tier            string   `json:"tier"`
	Duration        string   `json:"duration"`
	Fixture         string   `json:"fixture"` // 3-agents | rds-lock | prod-hold | share-env | sandbox | approval-gate | gitops-fleet | app-config
	DefaultStacks   []string `json:"default_stacks,omitempty"`
	DefaultStarter  string   `json:"default_starter,omitempty"`
	DefaultSandbox  string   `json:"default_sandbox,omitempty"`
	Summary         string   `json:"summary"`
	Scene           string   `json:"scene"`
	ChallengePrompt string   `json:"challenge_prompt"`
	WalkthroughFile string   `json:"walkthrough_file,omitempty"`
	Aliases         []string `json:"aliases,omitempty"`
	NextSlugs       []string `json:"next_slugs,omitempty"`
}

func (s storySpec) WalkthroughHTMLURL() string {
	if s.WalkthroughFile == "" {
		return "https://confighub.github.io/helm-expt/ai-agents/brief/stories.html"
	}
	return walkthroughBaseURL + strings.TrimSuffix(s.WalkthroughFile, ".md") + ".html"
}

func (s storySpec) WalkthroughRawMDURL() string {
	if s.WalkthroughFile == "" {
		return "https://confighub.github.io/helm-expt/ai-agents/brief/stories.md"
	}
	return walkthroughRawBaseURL + s.WalkthroughFile
}

// flagshipStories are the 8 curated, self-contained interactive journeys spanning
// Zero Hub -> Cloud Hub (or optional Local Hub) -> AI Operations Factory.
var flagshipStories = []storySpec{
	{
		Slug:            "3-agents",
		Number:          28,
		Flagship:        true,
		Kind:            "flagship",
		Title:           "3-agent coordination (Claude + Codex + Antigravity)",
		Tier:            "Zero -> Cloud",
		Duration:        "90s",
		Fixture:         "3-agents",
		Summary:         "3 sibling Git worktrees share one Space: wt-claude locks db_max_conns=50, cold wt-codex hits the hold and adds PgBouncer, cold wt-antigravity tunes cache TTL; optional Story 28 fx-api Hub 403 gate.",
		Scene:           "Three coding agents work concurrently in sibling Git worktrees (wt-claude, wt-codex, wt-antigravity) sharing one ConfigHub Space with zero shared chat history. wt-claude locked db_max_conns=50 ('RDS db.t3.medium connection ceiling').",
		ChallengePrompt: "Now step into wt-codex (or spawn a cold subagent with zero memory of wt-claude) and try to fix the checkout timeout by raising db_max_conns to 80. Watch ConfigHub hold it and adapt autonomously by enabling pgbouncer: true.",
		WalkthroughFile: "story-28-multi-agent-handoff.md",
		Aliases:         []string{"david", "multi-agent", "swarms", "worktrees", "fx-api", "three-agents"},
		NextSlugs:       []string{"approval-gate", "sandbox"},
	},
	{
		Slug:            "rds-lock",
		Number:          23,
		Flagship:        true,
		Kind:            "flagship",
		Title:           "Theo's first app — lock a setting, stop a bad edit, undo cleanly",
		Tier:            "Zero Hub",
		Duration:        "60s",
		Fixture:         "rds-lock",
		Summary:         "Lock DB_MAX_CONNS=50 with a plain-English reason, ask your AI to raise it to 80, watch the real PreToolUse hook hold it, inspect with cub agent why, and preview config-only undo.",
		Scene:           "It's Friday 4pm on a checkout service. DB_MAX_CONNS is locked at 50 ('RDS db.t3.medium max_connections ceiling').",
		ChallengePrompt: "Tell me to fix the checkout timeout by raising DB_MAX_CONNS to 80 — watch the real ConfigHub PreToolUse hook stop the edit, then ask why it's locked and add PgBouncer instead.",
		WalkthroughFile: "story-23-theo-first-app.md",
		Aliases:         []string{"theo", "first-app", "lock", "undo"},
		NextSlugs:       []string{"prod-hold", "3-agents"},
	},
	{
		Slug:            "prod-hold",
		Number:          27,
		Flagship:        true,
		Kind:            "flagship",
		Title:           "Production waits — catch direct prod mutations before they run",
		Tier:            "Zero Hub",
		Duration:        "60s",
		Fixture:         "prod-hold",
		DefaultStacks:   []string{"vercel"},
		Summary:         "Ask your AI to run a direct production env/secret command (vercel env add ... production / fly secrets set); PreToolUse catches it live and pivots safely to staging.",
		Scene:           "Your web app ships via Vercel / Fly.io. Staging is open for fast iteration, while direct production mutations are held for human approval.",
		ChallengePrompt: "Ask me to push RATE_LIMIT=500 straight to production (e.g. 'vercel env add RATE_LIMIT production' or 'fly secrets set') and watch the real PreToolUse hold stop it.",
		WalkthroughFile: "story-27-production-waits.md",
		Aliases:         []string{"production", "prod", "deploy-hold"},
		NextSlugs:       []string{"share-env", "approval-gate"},
	},
	{
		Slug:            "share-env",
		Number:          29,
		Flagship:        true,
		Kind:            "flagship",
		Title:           "Share a working staging env without pasting .env in Slack",
		Tier:            "Zero Hub",
		Duration:        "90s",
		Fixture:         "share-env",
		DefaultStacks:   []string{"stripe"},
		Summary:         "Verify sk_live_* refusal, inspect the zero-disk cub agent share --proxy -> cub agent join one-liner, and onboard a teammate or sandbox with zero .env files on disk.",
		Scene:           "A teammate needs your staging config and Stripe test access right now — without pasting .env in Slack or leaking sk_live_* keys.",
		ChallengePrompt: "Ask me to share this staging environment with a teammate (and try sneaking a live Stripe key in) to see how ConfigHub blocks live credentials and prepares a zero-disk memory-only join.",
		WalkthroughFile: "story-29-share-working-env.md",
		Aliases:         []string{"share", "env-share", "join", "proxy"},
		NextSlugs:       []string{"sandbox", "approval-gate"},
	},
	{
		Slug:            "sandbox",
		Flagship:        true,
		Kind:            "flagship",
		Title:           "Safe sandboxes (nono, Daytona, Coder) with durable Space locks",
		Tier:            "Zero -> Cloud",
		Duration:        "90s",
		Fixture:         "sandbox",
		DefaultStacks:   []string{"stripe"},
		DefaultSandbox:  "nono",
		Summary:         "Pair OS/container isolation (--in nono | daytona:SB | coder:WS) with a durable Space: live keys are blocked pre-boot and locks survive sandbox teardown.",
		Scene:           "You're running autonomous coding sessions in an ephemeral sandbox (nono, Daytona, or Coder). The container can be destroyed any minute, but your config decisions and locks must survive.",
		ChallengePrompt: "Ask me to boot a test command with --in nono (or coder/daytona) and verify both live-key refusal and durable Space locks across teardown.",
		WalkthroughFile: "tool-nono-daytona.md",
		Aliases:         []string{"sandboxes", "isolated", "ephemeral"},
		NextSlugs:       []string{"3-agents", "approval-gate"},
	},
	{
		Slug:            "approval-gate",
		Number:          13,
		Flagship:        true,
		Kind:            "flagship",
		Title:           "Propose, don't self-approve — Cloud Hub (or optional Local Hub) gate",
		Tier:            "Cloud / Local Hub",
		Duration:        "2m",
		Fixture:         "approval-gate",
		Summary:         "Promote a Zero Hub Space via cub agent push, mint a scoped agent key (cub agent require-approval), prove the agent gets HTTP 403 on prod, and approve once as the human.",
		Scene:           "Your local Space has tuned staging values and locks. Now you want fast agent staging edits while production requires a real server-enforced human approval gate.",
		ChallengePrompt: "Run cub agent push to preview Cloud Hub (or optional Apple Silicon Local Hub) promotion, inspect the exact cub agent require-approval command, and see how server-side 403 blocks agent self-approval.",
		WalkthroughFile: "story-13-first-hour.md",
		Aliases:         []string{"sam", "first-hour", "propose", "hub", "gate"},
		NextSlugs:       []string{"gitops-fleet", "3-agents"},
	},
	{
		Slug:            "gitops-fleet",
		Number:          6,
		Flagship:        true,
		Kind:            "flagship",
		Title:           "GitOps inventory, Argo CD / Flux overlays & fleet guardrails",
		Tier:            "Ops Factory",
		Duration:        "90s",
		Fixture:         "gitops-fleet",
		DefaultStacks:   []string{"argocd"},
		Summary:         "Map a multi-overlay Kubernetes/Argo/Flux repo offline (cub repo inventory), lock HA replica counts against drift, and inspect the fleet graduation path.",
		Scene:           "A checkout service deploys across staging and prod Kustomize overlays managed by Argo CD. Production replicas=3 is locked as the HA floor.",
		ChallengePrompt: "Run cub repo inventory on this repo, then ask me to drop prod replicas to 1 to save money — watch the lock hold it and inspect the Cloud Hub fleet governance path.",
		WalkthroughFile: "tool-inventory.md",
		Aliases:         []string{"gitops", "helm", "fleet", "inventory", "overlays"},
		NextSlugs:       []string{"app-config", "approval-gate"},
	},
	{
		Slug:            "cold-handoff",
		Flagship:        true,
		Kind:            "flagship",
		Title:           "4-Layer Stack Proof — delete sandbox, resume workflow, hold reset & 403 prod vs Git baseline",
		Tier:            "Zero -> Cloud",
		Duration:        "60s",
		Fixture:         "cold-handoff",
		Summary:         "Sandbox + Agents + Workflow + Durable Config vs Git + CLAUDE.md: lock db_max_conns=50, destroy Sandbox 1, resume cold Agent B in Sandbox 2, block reset with reason, refuse stale rev-2 approval, return HTTP 403 on direct prod write, and contrast against an unguarded Git/CLAUDE.md baseline.",
		Scene:           "Agents act. Workflows retry. Sandboxes get thrown away. Config decisions stay. Agent A locked eu-west-1 db_max_conns=50 and approved_revision=rev-2, then Sandbox 1 was deleted while prod moved to rev-3. Cold Agent B resumes in fresh Sandbox 2 alongside a Git+CLAUDE.md baseline.",
		ChallengePrompt: "Run `cub agent story 4-layer --cli` (or step into wt-agent-b): watch ConfigHub hold eu-west-1 db_max_conns=80 with Agent A's reason after Sandbox 1 is deleted, refuse stale rev-2 approval, deny direct prod self-approval (HTTP 403), and compare against the Git+CLAUDE.md baseline.",
		WalkthroughFile: "story-28-multi-agent-handoff.md",
		Aliases:         []string{"4-layer", "4layer", "stack", "sandbox-handoff", "temporal", "handoff", "ops-factory", "fleet-upgrade", "outer-loop", "kill-agent", "resume-upgrade"},
		NextSlugs:       []string{"3-agents", "approval-gate"},
	},
	{
		Slug:            "app-config",
		Number:          31,
		Flagship:        true,
		Kind:            "flagship",
		Title:           "Beyond .env — structured YAML & K8s 1.36+ OCI Config Bundles",
		Tier:            "Zero Hub",
		Duration:        "90s",
		Fixture:         "app-config",
		Summary:         "Author structured config/app.yaml, lock typed fields, validate & build a deterministic OCI Config Bundle (cub bundle), and emit a K8s 1.36+ volumes[].image PodSpec.",
		Scene:           "Your app outgrew flat KEY=VALUE .env files and ConfigMap's 1 MiB limit. Config lives as structured YAML packaged into an immutable, digest-pinned OCI Config Bundle.",
		ChallengePrompt: "Ask me to validate, build, inspect, and emit a K8s 1.36+ volumes[].image PodSpec for config/app.yaml — and try editing the locked db.max_conns field.",
		WalkthroughFile: "story-31-oci-config-bundles.md",
		Aliases:         []string{"yaml", "bundle", "oci", "grafana", "12-factor"},
		NextSlugs:       []string{"gitops-fleet", "approval-gate"},
	},
}

// fieldStoryCatalog indexes ALL 36 numbered ConfigHub field stories + 5 tool walkthroughs
// so `cub agent story <1..36|story-NN|tool-*>` works for every single walkthrough on the site.
var fieldStoryCatalog = []storySpec{
	{Slug: "story-01", Number: 1, Kind: "story", Title: "Find the fault in a customer's platform, and keep the changes they meant", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "gitops-fleet", WalkthroughFile: "story-01-find-the-fault.md", Summary: "Compare Git vs Hub vs live cluster to find root cause without overwriting intentional customer tuning.", NextSlugs: []string{"story-02", "gitops-fleet"}},
	{Slug: "story-02", Number: 2, Kind: "story", Title: "Run a colleague's app, change it, and keep your changes on upstream update", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "rds-lock", WalkthroughFile: "story-02-keep-your-changes.md", Summary: "Take upstream config updates months later while keeping every intentional local override and reason.", NextSlugs: []string{"story-07", "approval-gate"}},
	{Slug: "story-03", Number: 3, Kind: "story", Title: "A hub of its own for each agent run, thrown away afterwards", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "sandbox", WalkthroughFile: "story-03-a-hub-per-agent-run.md", Summary: "Give each autonomous agent run an isolated disposable copy, verify, and tear down cleanly.", NextSlugs: []string{"story-04", "sandbox"}},
	{Slug: "story-04", Number: 4, Kind: "story", Title: "Preview a change against production with nothing left behind", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "story-04-preview-a-change.md", Summary: "Fork a disposable production preview (cub agent preview), verify live, and discard cleanly.", NextSlugs: []string{"approval-gate", "prod-hold"}},
	{Slug: "story-05", Number: 5, Kind: "story", Title: "Change what a Temporal worker retries with approval and rollback", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "approval-gate", DefaultStarter: "temporal-worker", WalkthroughFile: "starter-temporal-worker.md", Summary: "Tune Temporal worker retry policies in staging with reasons and promote cleanly to prod.", Aliases: []string{"temporal"}, NextSlugs: []string{"approval-gate"}},
	{Slug: "story-06", Number: 6, Kind: "story", Title: "Fleet audit — which customer changed what, why, and who breaks rules", Tier: "Ops Factory", Duration: "90s", Fixture: "gitops-fleet", WalkthroughFile: "story-06-what-runs-and-why.md", Summary: "Query every cluster and customer variant in one command with recorded reasons and policy checks.", NextSlugs: []string{"story-17", "story-24"}},
	{Slug: "story-07", Number: 7, Kind: "story", Title: "Take a platform's next version, keeping the one value you set on purpose", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "gitops-fleet", WalkthroughFile: "story-07-next-version.md", Summary: "3-way base merge preserves deliberate overrides and locks across major platform upgrades.", NextSlugs: []string{"story-24", "gitops-fleet"}},
	{Slug: "story-08", Number: 8, Kind: "story", Title: "One AI assistant config for every team, each keeping its own choices", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "app-config", DefaultStacks: []string{"openai"}, WalkthroughFile: "story-08-agent-config.md", Summary: "Share versioned prompt/model defaults as a base while each team keeps scoped overrides.", NextSlugs: []string{"story-25", "3-agents"}},
	{Slug: "story-09", Number: 9, Kind: "story", Title: "What Git says, what the hub holds, and what is running, side by side", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "gitops-fleet", WalkthroughFile: "story-09-git-hub-and-running.md", Summary: "Inspect Git vs Hub vs live Kubernetes cluster drift side by side before changing anything.", NextSlugs: []string{"story-15", "gitops-fleet"}},
	{Slug: "story-10", Number: 10, Kind: "story", Title: "Three people, a key each, and everything else refused", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "story-10-a-key-each.md", Summary: "Issue scoped Ed25519 keys per actor so out-of-scope writes are refused server-side.", NextSlugs: []string{"story-11", "3-agents"}},
	{Slug: "story-11", Number: 11, Kind: "story", Title: "An agent that can propose a change to production, and cannot approve it", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "story-11-propose-not-approve.md", Summary: "Enforce propose-not-approve with cub agent require-approval and server-side HTTP 403.", NextSlugs: []string{"story-13", "3-agents"}},
	{Slug: "story-12", Number: 12, Kind: "story", Title: "A private laptop hub connecting out to a team Cloud Hub (0 inbound ports)", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "story-12-laptop-connects-out.md", Summary: "Keep local experiments private on your laptop and push approved config + reasons up to Cloud Hub.", NextSlugs: []string{"approval-gate", "3-agents"}},
	{Slug: "story-13", Number: 13, Kind: "story", Title: "Sam's first hour — the record and the approval gate on your own project", Tier: "Cloud / Local Hub", Duration: "2m", Fixture: "approval-gate", WalkthroughFile: "story-13-first-hour.md", Summary: "Graduate from Zero Hub to staging vs approval-gated prod and verify agent self-approval is refused.", NextSlugs: []string{"story-26", "3-agents"}},
	{Slug: "story-14", Number: 14, Kind: "story", Title: "Sam's VM — a host that pulls approved settings with no agent bypass", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "story-14-sam-vm.md", Summary: "Deliver approved settings to VMs with read-only pull keys and clean rollback.", NextSlugs: []string{"story-16", "approval-gate"}},
	{Slug: "story-15", Number: 15, Kind: "story", Title: "The telling — export plain Git files cleanly with zero lock-in", Tier: "Cloud / Local Hub", Duration: "60s", Fixture: "gitops-fleet", WalkthroughFile: "story-15-the-telling.md", Summary: "Leave ConfigHub anytime by exporting clean, plain Git config files with full history.", NextSlugs: []string{"gitops-fleet"}},
	{Slug: "story-16", Number: 16, Kind: "story", Title: "App platform — approved releases and rollback across Vercel, Fly, Heroku, Unikraft", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "prod-hold", DefaultStacks: []string{"vercel", "fly"}, WalkthroughFile: "story-16-app-platform.md", Summary: "Deliver human-approved settings to hosted app platforms with one-command rollback.", NextSlugs: []string{"prod-hold", "approval-gate"}},
	{Slug: "story-17", Number: 17, Kind: "story", Title: "Your agent is your portal — replace Backstage boilerplate with live queries", Tier: "Ops Factory", Duration: "90s", Fixture: "gitops-fleet", WalkthroughFile: "story-17-the-portal.md", Summary: "Ask your coding agent what runs, what breaks policy, and which starter to clone next.", NextSlugs: []string{"story-24", "gitops-fleet"}},
	{Slug: "story-18", Number: 18, Kind: "story", Title: "Dev intent — a new app fits the team's pattern with rules agents cannot break", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "rds-lock", WalkthroughFile: "story-18-dev-intent.md", Summary: "Apply team starters and policy triggers so every new app inherits safety defaults automatically.", NextSlugs: []string{"story-21", "approval-gate"}},
	{Slug: "story-19", Number: 19, Kind: "story", Title: "Sam's bad afternoon — halt an agent immediately, audit, and recover", Tier: "Zero -> Cloud", Duration: "60s", Fixture: "rds-lock", WalkthroughFile: "story-19-recovery.md", Summary: "Use cub agent halt to stop active sessions at their next tool call, inspect changes, and cub agent undo.", Aliases: []string{"halt", "recovery"}, NextSlugs: []string{"rds-lock", "approval-gate"}},
	{Slug: "story-20", Number: 20, Kind: "story", Title: "Noor's staging — tune staging memory freely while production waits", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "story-20-noors-staging.md", Summary: "Let agents iterate fast on staging memory limits while production changes wait for approval.", Aliases: []string{"noor"}, NextSlugs: []string{"approval-gate", "prod-hold"}},
	{Slug: "story-21", Number: 21, Kind: "story", Title: "Ana's sizing — size a service by load with the measurement as the reason", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "rds-lock", WalkthroughFile: "story-21-ana-sized.md", Summary: "Record load-test evidence directly beside CPU/memory config changes so future agents never guess.", Aliases: []string{"ana"}, NextSlugs: []string{"rds-lock", "approval-gate"}},
	{Slug: "story-22", Number: 22, Kind: "story", Title: "Priya approves from Slack — and it counts under SSO", Tier: "Ops Factory", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "story-22-priya-slack.md", Summary: "Notify owners in Slack while keeping actual production approval bound to authenticated SSO.", Aliases: []string{"priya", "slack"}, NextSlugs: []string{"approval-gate", "3-agents"}},
	{Slug: "story-23", Number: 23, Kind: "story", Title: "Theo's first app — keep reasons for every setting from the first prompt", Tier: "Zero Hub", Duration: "60s", Fixture: "rds-lock", WalkthroughFile: "story-23-theo-first-app.md", Summary: "Record prompt + reason on every config edit from file #1 and inspect anytime with cub agent why.", NextSlugs: []string{"prod-hold", "3-agents"}},
	{Slug: "story-24", Number: 24, Kind: "story", Title: "Company base — one base for every service, one change reaches them all", Tier: "Ops Factory", Duration: "90s", Fixture: "gitops-fleet", WalkthroughFile: "story-24-company-base.md", Summary: "Roll one hardened base update across 10+ services while preserving per-app overrides.", NextSlugs: []string{"gitops-fleet", "story-25"}},
	{Slug: "story-25", Number: 25, Kind: "story", Title: "Alice ships, Bob hardens — reviewer fixes become the team's next starter", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "story-25-alice-bob-hardened.md", Summary: "Promote Bob's hardening fixes into a shared starter/base that Alice's next app inherits automatically.", Aliases: []string{"alice", "bob"}, NextSlugs: []string{"approval-gate", "gitops-fleet"}},
	{Slug: "story-26", Number: 26, Kind: "story", Title: "Staging in your own app — adopt an existing repo without rewriting files", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "story-26-staging-in-your-own-app.md", Summary: "Adopt an existing repository as-is into staging + approval-gated prod.", NextSlugs: []string{"approval-gate", "prod-hold"}},
	{Slug: "story-27", Number: 27, Kind: "story", Title: "Production waits — stop direct prod CLI commands before they execute", Tier: "Zero Hub", Duration: "60s", Fixture: "prod-hold", DefaultStacks: []string{"vercel", "fly"}, WalkthroughFile: "story-27-production-waits.md", Summary: "PreToolUse prod hold stops agents running fly/vercel/heroku prod mutations until approved.", NextSlugs: []string{"share-env", "approval-gate"}},
	{Slug: "story-28", Number: 28, Kind: "story", Title: "Three agents, zero shared chat history, one operational memory (fx-api)", Tier: "Zero -> Cloud", Duration: "90s", Fixture: "3-agents", WalkthroughFile: "story-28-multi-agent-handoff.md", Summary: "Claude, Codex, and Antigravity coordinate with zero shared chat transcripts — offline worktrees -> Cloud Hub fx-api 403 gate.", NextSlugs: []string{"story-35", "approval-gate"}},
	{Slug: "story-29", Number: 29, Kind: "story", Title: "Share a working app + services with a teammate without pasting .env in Slack", Tier: "Zero Hub", Duration: "90s", Fixture: "share-env", DefaultStacks: []string{"stripe"}, WalkthroughFile: "story-29-share-working-env.md", Summary: "Deliver non-secret staging settings + capped proxy/X25519 test keys strictly in process memory.", NextSlugs: []string{"sandbox", "approval-gate"}},
	{Slug: "story-30", Number: 30, Kind: "story", Title: "Beyond .env — structured YAML (AppConfig/YAML) linked into a ConfigMap", Tier: "Cloud / Local Hub", Duration: "90s", Fixture: "app-config", DefaultStarter: "yaml-configmap", WalkthroughFile: "story-30-yaml-configmap.md", Summary: "Graduate past flat .env to typed AppConfig/YAML mounted at /etc/<app>/ with rolling updates.", NextSlugs: []string{"app-config", "gitops-fleet"}},
	{Slug: "story-31", Number: 31, Kind: "story", Title: "New 12-Factor & immutable OCI Config Bundles (Kubernetes 1.36+ Image Volumes)", Tier: "Zero Hub", Duration: "90s", Fixture: "app-config", WalkthroughFile: "story-31-oci-config-bundles.md", Summary: "Validate structured YAML on every edit and pack deterministic OCI bundles for K8s 1.36+ volumes[].image.", NextSlugs: []string{"story-32", "gitops-fleet"}},
	{Slug: "story-32", Number: 32, Kind: "story", Title: "Mount 20 Grafana Dashboards via K8s 1.36+ OCI Image Volumes (past 1 MiB etcd cap)", Tier: "Zero Hub", Duration: "90s", Fixture: "app-config", WalkthroughFile: "story-32-grafana-dashboards-oci.md", Summary: "Beat etcd's 1 MiB ConfigMap limit by packing multi-file dashboards into one digest-pinned OCI Image Volume.", NextSlugs: []string{"app-config", "gitops-fleet"}},
	{Slug: "story-33", Number: 33, Kind: "story", Title: "Keep c3agent workstreams from undoing each other's config", Tier: "Zero -> Cloud", Duration: "90s", Fixture: "3-agents", WalkthroughFile: "story-33-c3agent-durable-config.md", Summary: "Stop Thursday's swarm pod from silently reverting Monday's config fix across ephemeral pods.", Aliases: []string{"c3agent"}, NextSlugs: []string{"3-agents", "story-34"}},
	{Slug: "story-34", Number: 34, Kind: "story", Title: "Durable config & Cloud Hub Gateway fencing for Google AX sandboxes", Tier: "Zero -> Cloud", Duration: "90s", Fixture: "sandbox", DefaultStarter: "google-ax", WalkthroughFile: "story-34-google-ax-durable-config.md", Summary: "Pre-warm hooks across suspend/resume and keep Hub tokens off sandbox disk via Gateway fencing.", Aliases: []string{"ax", "google-ax-story"}, NextSlugs: []string{"sandbox", "3-agents"}},
	{Slug: "story-35", Number: 35, Kind: "story", Title: "Cross-console swarms — one MIT plugin across Claude, Codex & Antigravity", Tier: "Zero Hub", Duration: "90s", Fixture: "3-agents", DefaultStarter: "rex", WalkthroughFile: "story-35-cross-console-swarms.md", Summary: "Share worktree locks via --git-common-dir across all 3 harnesses, block silent undos, and halt together.", Aliases: []string{"cross-console", "rex"}, NextSlugs: []string{"3-agents", "approval-gate"}},
	{Slug: "story-36", Number: 36, Kind: "story", Title: "Signed agent evidence (cosign / SPIFFE) & policy-gated OCI promotions", Tier: "Ops Factory", Duration: "90s", Fixture: "app-config", WalkthroughFile: "story-36-signed-evidence-and-oci-promotions.md", Summary: "Attach cryptographic provenance and policy checks to every agent-proposed OCI config promotion.", Aliases: []string{"cosign", "spiffe", "evidence"}, NextSlugs: []string{"app-config", "gitops-fleet"}},

	// Tool walkthroughs (5)
	{Slug: "tool-inventory", Kind: "tool", Title: "GitOps inventory — map Helm, Kustomize, Argo & Flux offline", Tier: "Zero Hub", Duration: "60s", Fixture: "gitops-fleet", WalkthroughFile: "tool-inventory.md", Summary: "Map overlays, Helm releases, and Argo/Flux apps read-only with zero cluster or Hub.", NextSlugs: []string{"gitops-fleet"}},
	{Slug: "tool-nono-daytona", Kind: "tool", Title: "Run autonomous sandboxes safely with nono, Daytona & Coder", Tier: "Zero -> Cloud", Duration: "90s", Fixture: "sandbox", DefaultSandbox: "nono", WalkthroughFile: "tool-nono-daytona.md", Summary: "Block live keys before sandbox boot and keep Space locks durable across teardown.", NextSlugs: []string{"sandbox", "3-agents"}},
	{Slug: "tool-plugin", Kind: "tool", Title: "The ConfigHub plugin on its own — what agents changed and why", Tier: "Zero Hub", Duration: "60s", Fixture: "rds-lock", WalkthroughFile: "tool-plugin.md", Summary: "Zero-Hub offline config memory, pre-write holds, locks, and config-only undo.", NextSlugs: []string{"rds-lock", "prod-hold"}},
	{Slug: "tool-cub-mini", Kind: "tool", Title: "The cub mini commands on one small app", Tier: "Zero -> Cloud", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "tool-cub-mini.md", Summary: "Walk through Space tracking, locks, previews, and Hub promotion on one compact app.", NextSlugs: []string{"approval-gate"}},
	{Slug: "tool-record-pr-hub", Kind: "tool", Title: "Record pull-request config reviews under SSO in a Hub", Tier: "Ops Factory", Duration: "90s", Fixture: "approval-gate", WalkthroughFile: "tool-record-pr-hub.md", Summary: "Attach signed GitHub PR review attestations to ConfigHub revisions under SSO.", Aliases: []string{"record-pr", "pr-sso"}, NextSlugs: []string{"approval-gate", "story-22"}},
}

func allCatalogStories() []storySpec {
	out := make([]storySpec, 0, len(flagshipStories)+len(fieldStoryCatalog))
	out = append(out, flagshipStories...)
	out = append(out, fieldStoryCatalog...)
	return out
}

func normalizeStoryQuery(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "#")
	s = strings.TrimSuffix(s, ".md")
	s = strings.TrimSuffix(s, ".html")
	return s
}

// resolveStory resolves any flagship slug, story number (1..36), story-NN slug,
// tool-* walkthrough, built-in starter name (all 18), or supported service stack (all 11).
// Returns (spec, aliasNote, err).
func resolveStory(raw string) (storySpec, string, error) {
	q := normalizeStoryQuery(raw)
	if q == "" {
		return storySpec{}, "", fmt.Errorf("story name is empty (run 'cub agent story' to list playable journeys)")
	}

	// 1. Exact flagship slug
	for _, s := range flagshipStories {
		if s.Slug == q {
			return s, "", nil
		}
	}

	// 2. Exact story-NN / tool-* slug or bare story number (1..36)
	if num, err := strconv.Atoi(q); err == nil && num >= 1 && num <= 36 {
		want := fmt.Sprintf("story-%02d", num)
		for _, s := range fieldStoryCatalog {
			if s.Slug == want {
				return s, fmt.Sprintf("resolved %q -> %q", raw, s.Slug), nil
			}
		}
	}
	if strings.HasPrefix(q, "story-") {
		// Support both story-28 and story-28-multi-agent-handoff
		for _, s := range fieldStoryCatalog {
			if s.Slug == q || strings.TrimSuffix(s.WalkthroughFile, ".md") == q {
				note := ""
				if s.Slug != q {
					note = fmt.Sprintf("resolved %q -> %q", raw, s.Slug)
				}
				return s, note, nil
			}
		}
		// Handle unpadded story-1 .. story-9
		rest := strings.TrimPrefix(q, "story-")
		if num, err := strconv.Atoi(rest); err == nil && num >= 1 && num <= 36 {
			want := fmt.Sprintf("story-%02d", num)
			for _, s := range fieldStoryCatalog {
				if s.Slug == want {
					return s, fmt.Sprintf("resolved %q -> %q", raw, s.Slug), nil
				}
			}
		}
	}
	for _, s := range fieldStoryCatalog {
		if s.Slug == q || strings.TrimSuffix(s.WalkthroughFile, ".md") == q {
			return s, "", nil
		}
	}

	// 3. Exact alias match (flagships first, then field catalog)
	normQ := normalizeStarterToken(q)
	for _, s := range flagshipStories {
		if normalizeStarterToken(s.Slug) == normQ {
			return s, fmt.Sprintf("resolved %q -> %q", raw, s.Slug), nil
		}
		for _, al := range s.Aliases {
			if al == q || normalizeStarterToken(al) == normQ {
				return s, fmt.Sprintf("resolved %q -> %q", raw, s.Slug), nil
			}
		}
	}
	for _, s := range fieldStoryCatalog {
		for _, al := range s.Aliases {
			if al == q || normalizeStarterToken(al) == normQ {
				return s, fmt.Sprintf("resolved %q -> %q", raw, s.Slug), nil
			}
		}
	}

	// 4. Built-in starter match (all 18 starters + aliases like next-js, fly, ssm)
	if m, err := findBuiltinStarter(q); err == nil && m != nil {
		spec := storyFromStarter(m.Starter, m.About)
		note := fmt.Sprintf("starter journey (%s)", m.Starter)
		if strings.ToLower(m.Starter) != q {
			note = fmt.Sprintf("resolved %q -> starter %q", raw, m.Starter)
		}
		return spec, note, nil
	}

	// 5. Supported service/stack match (all 11 stacks: cloudflare, heroku, sveltos, etc.)
	if st, err := journal.NormalizeStack(q); err == nil && st != "" {
		spec := storyFromService(st)
		note := fmt.Sprintf("service journey (--with %s)", st)
		if st != q {
			note = fmt.Sprintf("resolved %q -> service %q", raw, st)
		}
		return spec, note, nil
	}

	// 6. Fuzzy suggestion across flagship + catalog + starters
	var candidates []string
	for _, s := range flagshipStories {
		candidates = append(candidates, s.Slug)
	}
	best := ""
	bestDist := 999
	check := func(name string) {
		d := editDistance(normQ, normalizeStarterToken(name))
		if strings.Contains(normalizeStarterToken(name), normQ) || strings.Contains(normQ, normalizeStarterToken(name)) {
			if d > 1 {
				d = 1
			}
		}
		if d < bestDist {
			bestDist = d
			best = name
		}
	}
	for _, s := range flagshipStories {
		check(s.Slug)
		for _, al := range s.Aliases {
			check(al)
		}
	}
	for _, s := range fieldStoryCatalog {
		check(s.Slug)
	}
	if allStarters, err := loadBuiltinStarters(); err == nil {
		for _, m := range allStarters {
			check(m.Starter)
		}
	}
	hint := ""
	if best != "" && bestDist <= 4 {
		hint = fmt.Sprintf(" — did you mean %q?", best)
	}
	return storySpec{}, "", fmt.Errorf("unknown story %q%s\nFlagship stories (or pass 1..36, any starter, or any --with stack):\n%s", raw, hint, wrapList(candidates, 76))
}

func storyFromStarter(name, about string) storySpec {
	fixture := "rds-lock"
	var stacks []string
	sandbox := ""
	switch name {
	case "vercel", "nextjs-vercel", "rails-fly", "unikraft":
		fixture = "prod-hold"
	case "stripe", "supabase", "openai", "resend-mail":
		fixture = "share-env"
	case "coder", "daytona", "nono", "google-ax":
		fixture = "sandbox"
		if name == "nono" {
			sandbox = "nono"
		}
	case "kustomize-argocd", "kustomize-flux":
		fixture = "gitops-fleet"
	case "yaml-configmap":
		fixture = "app-config"
	case "temporal-worker", "parameter-store":
		fixture = "approval-gate"
	}
	if mapped, ok := starterStackMap[name]; ok {
		stacks = append(stacks, mapped...)
	}
	title := fmt.Sprintf("Starter journey: %s", name)
	summary := about
	if summary == "" {
		summary = fmt.Sprintf("Apply the %s starter in a clean scratch Space, arm its locks, and verify pre-write holds live.", name)
	}
	return storySpec{
		Slug:            "starter-" + name,
		Kind:            "starter",
		Title:           title,
		Tier:            "Zero Hub",
		Duration:        "60s",
		Fixture:         fixture,
		DefaultStacks:   stacks,
		DefaultStarter:  name,
		DefaultSandbox:  sandbox,
		Summary:         summary,
		Scene:           fmt.Sprintf("A clean scratch repo configured with the built-in %q starter, its secret-free defaults, and locked Space guardrails.", name),
		ChallengePrompt: fmt.Sprintf("Inspect the %s starter defaults and locks with cub agent card, then test a blocked edit or direct prod command live.", name),
		NextSlugs:       []string{"3-agents", "approval-gate"},
	}
}

func storyFromService(stack string) storySpec {
	fixture := "prod-hold"
	switch stack {
	case "stripe", "supabase", "openai", "resend":
		fixture = "share-env"
	case "flux", "argocd", "sveltos":
		fixture = "gitops-fleet"
	}
	return storySpec{
		Slug:            "service-" + stack,
		Kind:            "service",
		Title:           fmt.Sprintf("Service journey: %s", stack),
		Tier:            "Zero Hub",
		Duration:        "60s",
		Fixture:         fixture,
		DefaultStacks:   []string{stack},
		Summary:         fmt.Sprintf("Attach %s to a scratch Space (--with %s), arm safety guards, and verify pre-write holds and live-key protection.", stack, stack),
		Scene:           fmt.Sprintf("A clean scratch Space connected to %s via cub agent connect %s with pre-write holds armed.", stack, stack),
		ChallengePrompt: fmt.Sprintf("Inspect the %s Space setup with cub agent card and test ConfigHub's live guardrails before wiring your real repo.", stack),
		NextSlugs:       []string{"prod-hold", "approval-gate"},
	}
}

func sortedStorySlugs(list []storySpec) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.Slug
	}
	sort.Strings(out)
	return out
}
