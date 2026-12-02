# AI for Argo CD: pair the ConfigHub plugin with Argo CD in your GitOps repo

Argo CD keeps your clusters synced to desired state. ConfigHub keeps the config intent—which `Application` or `ApplicationSet` deploys each chart or overlay, why a value changed, how staging and production differ, and a human approval gate before production ships.

You do not need upstream `argocd` to bundle anything. This walkthrough shows both ways that work today:

1. **In the GitOps repo itself (`.claude/settings.json` + `AGENTS.md`):** any teammate who clones your Argo CD repo and opens Claude Code gets prompted once to enable the ConfigHub plugin automatically.
2. **At the AI layer (`argocd-with-confighub` skill + Argo CD MCP server):** for teams that already run Argo CD, pair Argo CD's CLI or MCP server (live `Application` health and diffs) with ConfigHub's plugin (inventory for Helm and Kustomize, change reasons, and approvals).

**1-Screen Claude Code Card** — Paste into Claude Code inside your Argo CD repo: *"Map every Argo CD Application and Helm values file in this repo, check live Application health, and tell me why production replicas differ from staging."*

```text
╭─ ConfigHub × Argo CD · orders ─────────────────────────────────╮
│ ├── Inventory   ✓ 2 Applications · overlays/{staging,prod}     │
│ ├── Argo CD     ✓ Healthy · Synced (rev main@a1b2c3d)          │
│ ├── Staging     ✓ updated by agent   ORDER_LIMIT: 100 → 250    │
│ └── Production  ⏳ waiting for you   prod stays at 100         │
│                 └── your gate: cub mini approve BASE/ORDER     │
╰────────────────────────────────────────────────────────────────╯
```

> **Which Argo CD repos fit which stage?**
> - **Helm `values-*.yaml` and Kustomize repos alike** get read-only inventory (`/confighub:inventory`), cross-environment value diffs, why-history (`/confighub:why`), and GitHub PR review comments on day one—with no hub, no account, and no cluster access required.
> - **Kustomize-based Argo CD repos (Argo CD 3.1+)** can add step 4 below (human-gated OCI delivery via the [`kustomize-argocd`](../../starters/kustomize-argocd.yaml) starter and the [full Kustomize + Argo CD OCI walkthrough](starter-kustomize-argocd.md)).

## Ready-to-copy starter files

All files for this walkthrough live in [`examples/gitops-ai/argocd/`](../gitops-ai/argocd/README.md):

- [`.claude/settings.json`](../gitops-ai/argocd/.claude/settings.json) — repo-scoped plugin declaration (`extraKnownMarketplaces` + `enabledPlugins`)
- [`.mcp.json`](../gitops-ai/argocd/.mcp.json) — optional Argo CD MCP server entry (`argocd-mcp`, reading `ARGOCD_BASE_URL` and `ARGOCD_API_TOKEN` from your shell env)
- [`AGENTS.md`](../gitops-ai/argocd/AGENTS.md) — division of labor between Argo CD and ConfigHub
- [`skills/argocd-with-confighub/SKILL.md`](../gitops-ai/argocd/skills/argocd-with-confighub/SKILL.md) — reusable agent skill for Claude Code or Codex

## Human

### Step 1 — Wire your Argo CD repo once (works for every teammate who clones it)

Add `.claude/settings.json`, `AGENTS.md`, and the `argocd-with-confighub` skill to your Argo CD repository:

```sh
mkdir -p .claude/skills/argocd-with-confighub
```

Save `.claude/settings.json`:

```json
{
  "extraKnownMarketplaces": {
    "confighub": {
      "source": {
        "source": "github",
        "repo": "confighubai/confighub-mini-plugin"
      }
    }
  },
  "enabledPlugins": {
    "confighub@confighub": true
  }
}
```

Copy [`AGENTS.md`](../gitops-ai/argocd/AGENTS.md) to your repository root and [`skills/argocd-with-confighub/SKILL.md`](../gitops-ai/argocd/skills/argocd-with-confighub/SKILL.md) to `.claude/skills/argocd-with-confighub/SKILL.md` (or `~/.codex/skills/argocd-with-confighub/SKILL.md` for Codex CLI).

When any teammate clones the repository and opens Claude Code, Claude prompts once to trust and enable `confighub@confighub` for that project.

### Step 2 — Pair with Argo CD CLI or the Argo CD MCP server (optional)

If your team uses the Argo CD MCP server, add `.mcp.json` beside `.claude/settings.json` (and keep `ARGOCD_API_TOKEN` in your shell environment, never in Git):

```json
{
  "mcpServers": {
    "argocd": {
      "command": "npx",
      "args": ["-y", "argocd-mcp@latest", "stdio"],
      "env": {
        "ARGOCD_BASE_URL": "${ARGOCD_BASE_URL}",
        "ARGOCD_API_TOKEN": "${ARGOCD_API_TOKEN}"
      }
    }
  }
}
```

If you do not use MCP, skip `.mcp.json`—the skill works directly with read-only `argocd app list`, `argocd app get`, and `argocd app diff`.

### Step 3 — Start read-only (no hub, no cluster access needed)

Open Claude Code in the repo and try:

- `/confighub:inventory` — maps every `Application`, `ApplicationSet`, Helm chart/values file, and Kustomize overlay, plus orphaned files nothing deploys.
- *"Why did we raise `resources.limits.memory` in `values-prod.yaml`?"* — checks `/confighub:why` and recorded edit reasons across sessions.
- *"Compare `values-staging.yaml` against `values-prod.yaml` and check live Argo CD sync status for `orders`."* — pairs ConfigHub with Argo CD CLI/MCP.

### Step 4 — Optional: gate Kustomize production releases over OCI (Argo CD 3.1+)

For Kustomize apps, follow the [Kustomize + Argo CD OCI walkthrough](starter-kustomize-argocd.md) (uses [`starters/kustomize-argocd.yaml`](../../starters/kustomize-argocd.yaml), keeps Argo CD as your controller, and serves only approved OCI revisions with zero pod restarts).

For Helm charts where you want to keep custom values cleanly across upstream chart upgrades, see [your own Helm chart](../../docs/your-own-chart.md).

### Undo it

Delete `.claude/settings.json`, `.claude/skills/argocd-with-confighub/`, `AGENTS.md`, and `.mcp.json` from the repository. Your Argo CD Applications and clusters stay untouched.

## Agent

When working inside a repository containing [`AGENTS.md`](../gitops-ai/argocd/AGENTS.md) and `argocd-with-confighub`:

- **Use Argo CD CLI / Argo CD MCP** for live `Application` sync status, health, and cluster diffs.
- **Use ConfigHub** (`/confighub:inventory`, `/confighub:why`, `cub mini upload --change-desc`) for repo mapping, cross-environment diffs, change history, and Kustomize production proposals.
- **Never** run `argocd app sync` on production, `cub mini approve`, `cub mini deploy-from-hub`, or `kubectl apply` yourself. Always hand the exact printed `cub mini approve BASE/ORDER` command to the person.

## What this verifies

- Works with zero upstream changes to `argocd` and respects CNCF neutrality.
- Gives Helm `values-*.yaml` and Kustomize teams immediate read-only value on day one, with a clean step up to gated OCI delivery for Kustomize apps on Argo CD 3.1+.
