# Argo CD + ConfigHub AI Starter Pack

Drop these files into an Argo CD GitOps repository so Claude Code or Codex automatically pairs **Argo CD** (live `Application` sync and health via `argocd` CLI or the Argo CD MCP server) with **ConfigHub** (offline inventory for Helm and Kustomize, cross-env diffs, change reasons, and optional human-gated OCI releases).

No changes to upstream `argocd` are required.

## What is in this folder

| File | What it does |
|---|---|
| [`.claude/settings.json`](.claude/settings.json) | Declares the `confighub` plugin marketplace and enables `confighub@confighub` at repo scope. When a teammate clones the repo and opens Claude Code, Claude prompts once to trust and enable it. |
| [`.mcp.json`](.mcp.json) | Optional project-level MCP entry for `argocd-mcp` (reads `ARGOCD_BASE_URL` and `ARGOCD_API_TOKEN` from your environment—never hardcode tokens). Remove if you only use the `argocd` CLI. |
| [`AGENTS.md`](AGENTS.md) | Repo-level instructions (read by Claude Code, Codex, and Antigravity) defining when the AI uses Argo CD vs. ConfigHub and enforcing human-only production approvals. |
| [`skills/argocd-with-confighub/SKILL.md`](skills/argocd-with-confighub/SKILL.md) | Reusable skill for existing Argo CD repos — copy to `.claude/skills/argocd-with-confighub/` or `~/.codex/skills/argocd-with-confighub/`. |

## Copy into your Argo CD repository

```sh
# From your Argo CD GitOps repository root:
mkdir -p .claude/skills/argocd-with-confighub
cp path/to/examples/gitops-ai/argocd/.claude/settings.json .claude/settings.json
cp path/to/examples/gitops-ai/argocd/AGENTS.md AGENTS.md
cp path/to/examples/gitops-ai/argocd/skills/argocd-with-confighub/SKILL.md .claude/skills/argocd-with-confighub/SKILL.md

# Optional: if you use Argo CD's MCP server (export ARGOCD_BASE_URL and ARGOCD_API_TOKEN in your shell):
cp path/to/examples/gitops-ai/argocd/.mcp.json .mcp.json
```

## Related guides

- **Walkthrough (AI + Argo CD pairing):** [`examples/walkthroughs/starter-argocd-ai.md`](../../walkthroughs/starter-argocd-ai.md)
- **Kustomize OCI delivery walkthrough:** [`examples/walkthroughs/starter-kustomize-argocd.md`](../../walkthroughs/starter-kustomize-argocd.md)
- **Starter YAML:** [`starters/kustomize-argocd.yaml`](../../../starters/kustomize-argocd.yaml)
- **Read-only GitOps inventory:** [`docs/inventory.md`](../../../docs/inventory.md)
