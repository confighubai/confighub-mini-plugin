<!-- walkthrough
id: starter-flux-ai
starts_with: plugin
starter: flux-ai
needs: [Claude Code or Codex CLI, Git, ConfigHub plugin, optional Flux CLI or flux-operator-mcp]
budget_seconds: 120
-->
# AI for Flux: pair the ConfigHub plugin with Flux in your GitOps repo

Flux reconciles your clusters. ConfigHub keeps the config intent—what each folder deploys, why a value changed, how staging and production differ, and a human approval gate before live changes ship. All copy-ready files live in [`examples/gitops-ai/flux/`](../gitops-ai/flux/README.md) (`HelmRelease` and Kustomize repos work read-only on day one; Kustomize repos can add [gated OCI delivery](starter-kustomize-flux.md)).

## Quick start

You need: a Flux GitOps repository, Git, and Claude Code or Codex CLI (zero upstream changes to `flux`, zero hub or cluster access required on day one). Existing `cub` users can add the plugin in one line: `cub plugin install confighubai/confighub-mini-plugin`.

| | By hand | Ask your agent |
|---|---|---|
| Wire the repo (or run non-globally in a Space) | Copy `.claude/settings.json`, `AGENTS.md`, and `flux-with-confighub` from [`examples/gitops-ai/flux/`](../gitops-ai/flux/README.md) (step 1), or launch non-globally with `cub agent run claude --space flux-staging --test` | "Add the Flux + ConfigHub repo setup files from examples/gitops-ai/flux without touching cluster manifests." |
| Map & diff envs | `/confighub:inventory` and `flux get kustomizations,helmreleases -A` (step 3) | "Map what this Flux repo deploys, compare staging vs. production, and check live Flux reconciliation status." |
| Explain, lock, & graduate changes | `/confighub:why ORDER_LIMIT` (step 4), lock critical fields with `cub agent lock`, and promote local `values.yaml` / `AppConfig/YAML` / K8s changes + guards via `cub local to-hub --space flux-staging --yes` | "Why is ORDER_LIMIT set to 250 in staging instead of 100? Promote our staging `values.yaml` decisions and locks to ConfigHub." |
| Undo repo setup | Delete `.claude/settings.json`, `.claude/skills/flux-with-confighub/`, `AGENTS.md`, and `.mcp.json` (step 5) | "Remove the ConfigHub AI setup files from this repo and leave all Flux manifests untouched." |

Without ConfigHub: an AI agent with Flux CLI or MCP sees live reconciliation status but has no record of why values changed across sessions or which folders differ before committing to Git.

## Deeper dive

The rest of this page shows the exact repo files (`.claude/settings.json`, optional `.mcp.json` for `flux-operator-mcp`, `AGENTS.md`, and `flux-with-confighub`), the five human steps, agent rules, and verification checks.

<details>
<summary>Show the full walkthrough</summary>

## Human

### What you need

A Flux GitOps repository (`HelmRelease` or Kustomize), Git, and Claude Code or Codex CLI. Optional: `flux` CLI or `flux-operator-mcp` for live reconciliation status.

### Steps

1. Copy the starter files from [`examples/gitops-ai/flux/`](../gitops-ai/flux/README.md) into your Flux repository (works for every teammate who clones it; Claude prompts once to trust `confighub@confighub` without editing `~/.claude/` behind their back).
   <!-- run: setup -->
   ```sh
   mkdir -p .claude/skills/flux-with-confighub
   cp examples/gitops-ai/flux/.claude/settings.json .claude/settings.json
   cp examples/gitops-ai/flux/AGENTS.md AGENTS.md
   cp examples/gitops-ai/flux/skills/flux-with-confighub/SKILL.md .claude/skills/flux-with-confighub/SKILL.md
   ```
2. Optionally add `.mcp.json` to pair ConfigHub with Flux's MCP server (`flux-operator-mcp`). Skip this step if you prefer read-only `flux` CLI commands.
   <!-- run: pair-mcp -->
   ```sh
   cp examples/gitops-ai/flux/.mcp.json .mcp.json
   ```
3. Run read-only inventory before changing anything (zero hub and zero cluster credentials needed) to map every `Kustomization`, `HelmRelease`, and cross-environment value diff.
   <!-- run: inventory -->
   ```sh
   ./plugins/confighub/bin/confighub mini inventory --dir .
   ```
4. Edit a non-production staging value in Claude Code and verify `/confighub:why` (or `mini changes --why`) keeps the reason across sessions; pair with `flux get kustomizations,helmreleases -A` for live cluster status.
   <!-- run: inspect-why -->
   ```sh
   ./plugins/confighub/bin/confighub mini changes --why ORDER_LIMIT --dir .
   ```
5. To add human-approved production delivery for Kustomize apps, step up to the [Kustomize + Flux OCI walkthrough](starter-kustomize-flux.md) (uses [`starters/kustomize-flux.yaml`](../../starters/kustomize-flux.yaml)). To undo this repo setup at any time, remove only the AI files.
   <!-- run: undo-setup -->
   ```sh
   rm -rf .claude/settings.json .claude/skills/flux-with-confighub AGENTS.md .mcp.json
   ```

### Undo it

Delete `.claude/settings.json`, `.claude/skills/flux-with-confighub/`, `AGENTS.md`, and `.mcp.json`. Your Flux manifests, `flux-system`, and clusters stay untouched.

## Agent

When working inside a Flux repository with [`AGENTS.md`](../gitops-ai/flux/AGENTS.md) and `flux-with-confighub`:

- **Use Flux CLI / Flux MCP** for live cluster reconciliation, `Kustomization` and `HelmRelease` health, and cluster events.
- **Use ConfigHub** (`/confighub:inventory`, `/confighub:why`, `cub repo upload --change-desc`) for repo mapping, cross-environment diffs, change history, and Kustomize production proposals.
- **Never** run `cub variant approve --change-order`, `cub repo deploy-from-hub`, or `kubectl apply` against a production cluster yourself. Always hand the exact printed `cub variant approve --change-order BASE/ORDER` command to the person.

## Testing

<!-- agent-task: deploy -->
> Wire this Flux GitOps repository with the ConfigHub plugin declaration, AGENTS.md, and flux-with-confighub skill without modifying any Flux manifests.
<!-- agent-check deploy: test -f .claude/settings.json && grep -q 'confighub@confighub' .claude/settings.json && test -f AGENTS.md && test -f .claude/skills/flux-with-confighub/SKILL.md -->
<!-- agent-task: update -->
> Add the optional Flux MCP pairing (.mcp.json) and explain how staging and production differ using read-only inventory.
<!-- agent-check update: test -f .mcp.json && grep -q 'flux-operator-mcp' .mcp.json -->
<!-- agent-task: undo -->
> Remove the optional Flux MCP file while keeping the ConfigHub repo setup intact.
<!-- agent-check undo: test ! -f .mcp.json && test -f .claude/settings.json -->
<!-- agent-task: move -->
> Point me to the step-up walkthrough for human-approved Kustomize OCI delivery on a shared hub without changing my Flux manifests.
<!-- agent-check move: grep -q 'starter-kustomize-flux' AGENTS.md || grep -q 'cub mini' AGENTS.md -->
<!-- agent-task: delete -->
> Remove the ConfigHub AI setup files cleanly from this repository and leave all Flux manifests untouched.
<!-- agent-check delete: test ! -f .claude/settings.json && test ! -f .claude/skills/flux-with-confighub/SKILL.md -->
<!-- next-step boundary=plugin-to-mini: gate Flux Kustomize over OCI | Your Flux repo now pairs Flux CLI/MCP with ConfigHub inventory and change reasons. Want to put Kustomize production delivery behind human-approved OCI releases? -->

This proves: a Flux GitOps repository can adopt ConfigHub's plugin, `AGENTS.md`, and `flux-with-confighub` skill with zero upstream changes to `flux`, giving `HelmRelease` and Kustomize teams immediate read-only inventory and change history while keeping Flux MCP/CLI strictly complementary.

</details>
