# AI for Flux: pair the ConfigHub plugin with Flux in your GitOps repo

Flux reconciles your clusters. ConfigHub keeps the config intent—what each folder deploys, why a value changed, how staging and production differ, and a human approval gate before live changes ship.

You do not need upstream `flux` to bundle anything. This walkthrough shows both ways that work today:

1. **In the GitOps repo itself (`.claude/settings.json` + `AGENTS.md`):** any teammate who clones your Flux repo and opens Claude Code gets prompted once to enable the ConfigHub plugin automatically.
2. **At the AI layer (`flux-with-confighub` skill + Flux MCP server):** for teams that already run Flux, pair Flux's own CLI or MCP server (live cluster state) with ConfigHub's plugin (inventory, change reasons, and approvals).

**1-Screen Claude Code Card** — Paste into Claude Code inside your Flux repo: *"Map what this Flux repo deploys, check live Flux reconciliation status, and explain why ORDER_LIMIT differs between staging and production."*

```text
╭─ ConfigHub × Flux · orders ────────────────────────────────────╮
│ ├── Inventory   ✓ 1 Kustomization · overlays/{staging,prod}    │
│ ├── Flux MCP    ✓ prod synced (rev main@a1b2c3d)               │
│ ├── Staging     ✓ updated by agent   ORDER_LIMIT: 100 → 250    │
│ └── Production  ⏳ waiting for you   prod stays at 100         │
│                 └── your gate: cub mini approve BASE/ORDER     │
╰────────────────────────────────────────────────────────────────╯
```

> **Which Flux repos fit which stage?**
> - **`HelmRelease`-heavy and Kustomize repos alike** get read-only inventory (`/confighub:inventory`), values diff across environments, why-history (`/confighub:why`), and GitHub PR review comments on day one—with no hub, no account, and no cluster access required.
> - **Kustomize-based Flux repos** can add step 4 below (human-gated OCI delivery via the [`kustomize-flux`](../../starters/kustomize-flux.yaml) starter and the [full Kustomize + Flux OCI walkthrough](starter-kustomize-flux.md)).

## Ready-to-copy starter files

All files for this walkthrough live in [`examples/gitops-ai/flux/`](../gitops-ai/flux/README.md):

- [`.claude/settings.json`](../gitops-ai/flux/.claude/settings.json) — repo-scoped plugin declaration (`extraKnownMarketplaces` + `enabledPlugins`)
- [`.mcp.json`](../gitops-ai/flux/.mcp.json) — optional Flux MCP server entry (`flux-operator-mcp`)
- [`AGENTS.md`](../gitops-ai/flux/AGENTS.md) — division of labor between Flux and ConfigHub
- [`skills/flux-with-confighub/SKILL.md`](../gitops-ai/flux/skills/flux-with-confighub/SKILL.md) — reusable agent skill for Claude Code or Codex

## Human

### Step 1 — Wire your Flux repo once (works for every teammate who clones it)

Add `.claude/settings.json`, `AGENTS.md`, and the `flux-with-confighub` skill to your Flux repository:

```sh
mkdir -p .claude/skills/flux-with-confighub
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

Copy [`AGENTS.md`](../gitops-ai/flux/AGENTS.md) to your repository root and [`skills/flux-with-confighub/SKILL.md`](../gitops-ai/flux/skills/flux-with-confighub/SKILL.md) to `.claude/skills/flux-with-confighub/SKILL.md` (or `~/.codex/skills/flux-with-confighub/SKILL.md` for Codex CLI).

When any teammate clones the repository and opens Claude Code, Claude prompts once to trust and enable `confighub@confighub` for that project. Nothing in `~/.claude/` is modified behind their back.

### Step 2 — Pair with Flux CLI or the Flux MCP server (optional)

If your team uses Flux's MCP server (`flux-operator-mcp`), add `.mcp.json` beside `.claude/settings.json`:

```json
{
  "mcpServers": {
    "flux-operator": {
      "command": "flux-operator-mcp",
      "args": ["serve"]
    }
  }
}
```

If you do not run the MCP server, skip `.mcp.json`—the skill falls back cleanly to read-only `flux get kustomizations,helmreleases -A` and `flux diff`.

### Step 3 — Start read-only (no hub, no cluster access needed)

Open Claude Code in the repo and try:

- `/confighub:inventory` — maps every `Kustomization` (including parent paths that deploy subfolders without a `kustomization.yaml`), every `HelmRelease` chart and version, and the `flux-system` folder.
- *"Why is `ORDER_LIMIT` set to 250 in staging?"* — checks `/confighub:why` and recorded edit reasons across sessions.
- *"Check whether staging and production disagree on replicas or timeouts, and inspect live Flux reconciliation status."* — combines ConfigHub inventory with Flux CLI/MCP.

### Step 4 — Optional: gate Kustomize production releases over OCI

When you are ready for human-approved production delivery on a Kustomize Flux app, follow the [Kustomize + Flux OCI walkthrough](starter-kustomize-flux.md) (uses [`starters/kustomize-flux.yaml`](../../starters/kustomize-flux.yaml), keeps Flux as your controller, and moves delivery to approved OCI releases with zero pod restarts).

### Undo it

Delete `.claude/settings.json`, `.claude/skills/flux-with-confighub/`, `AGENTS.md`, and `.mcp.json` from the repository. Your Flux manifests, `flux-system`, and cluster stay untouched.

## Agent

When working inside a repository containing [`AGENTS.md`](../gitops-ai/flux/AGENTS.md) and `flux-with-confighub`:

- **Use Flux CLI / Flux MCP** for live cluster reconciliation, `Kustomization` and `HelmRelease` health, and cluster events.
- **Use ConfigHub** (`/confighub:inventory`, `/confighub:why`, `cub mini upload --change-desc`) for repo mapping, cross-environment diffs, change history, and Kustomize production proposals.
- **Never** run `cub mini approve`, `cub mini deploy-from-hub`, or `kubectl apply` against a production cluster yourself. Always hand the exact printed `cub mini approve BASE/ORDER` command to the person.

## What this verifies

- Works with zero upstream changes to `flux` and respects CNCF neutrality.
- Keeps Flux MCP / CLI and ConfigHub strictly complementary rather than overlapping.
- Gives `HelmRelease` and Kustomize teams immediate read-only value on day one, with a clean step up to gated OCI delivery for Kustomize apps.
