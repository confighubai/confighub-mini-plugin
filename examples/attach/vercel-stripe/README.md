# ConfigHub + Vercel / Fly.io / Supabase / Stripe (60-Second Runnable Example)

Drop-in files and canonical `cub agent` commands for web apps that live on `.env.local`, Vercel, Fly.io, Supabase, and Stripe (no Terraform or Helm required).

Human guide: https://confighub.github.io/helm-expt/ai-agents/brief/with/vercel-stripe.html  
Agent runbook: https://confighub.github.io/helm-expt/ai-agents/brief/with/vercel-stripe.md

## 60-Second Quick Start (Zero Hub · MIT · Offline)
```sh
curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
cub agent starter vercel --save            # seeds secret-free defaults + locks + confighub.starter.yaml
cub agent connect vercel stripe            # binds stack metadata to this Space's operational memory
cub agent story prod-hold --with vercel    # 60s safe /tmp proof blocking direct prod env pushes
```

Optional (once `vercel link` is run, read-only live comparison):
```sh
cub agent why EDGE_CACHE_SECONDS --vercel production
```

When ready for human-approved production delivery (`cub auth login && cub agent push --cloud --yes`), approve once via `cub variant approve --change-order <BASE/ORDER>` and compare/deliver 1:1 via `cub agent deliver <app> --compare && cub agent deliver <app>`.

## Drop-in files included
- `AGENTS.md` — 4-line config safety contract any coding agent reads automatically
- `config-review.yml` — quiet GitHub PR Action (silent on code-only PRs; posts redacted config diffs + reasons on config PRs)
- `.env.example` — safe non-secret defaults
