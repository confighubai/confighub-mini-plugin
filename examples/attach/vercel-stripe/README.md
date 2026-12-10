# ConfigHub + Vercel / Fly.io / Supabase / Stripe (30-Second Runnable Example)

Drop-in files for web apps that live on `.env.local`, Vercel, Fly.io, Supabase, and Stripe (no Terraform or Helm required).

Human guide: https://confighub.github.io/helm-expt/ai-agents/brief/with/vercel-stripe.html  
Agent runbook: https://confighub.github.io/helm-expt/ai-agents/brief/with/vercel-stripe.md

## Drop-in files included
- `AGENTS.md` — 4-line config safety contract any coding agent reads automatically
- `config-review.yml` — quiet GitHub PR Action (silent on code-only PRs; posts redacted config diffs + reasons on config PRs)
- `.env.example` — safe non-secret defaults
