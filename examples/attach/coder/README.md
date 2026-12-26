# ConfigHub + Coder (Intra-Sandbox & Cross-Sandbox Durable Spaces)

- **Sandbox** (Coder workspace, Daytona container, `nono`, Git worktree) = **disposable compute** that dies when you run `coder delete`.
- **Space** (ConfigHub) = **durable operational memory** attached to that workspace — your local `.env`, `pyproject.toml`, `config.toml`, `wrangler.jsonc`, `config.yaml`, decision reasons (`why`), and field locks — that survives fresh chats, worktrees, and container teardown.

Human guide: https://confighub.github.io/helm-expt/ai-agents/brief/with/coder.html  
Agent runbook: https://confighub.github.io/helm-expt/ai-agents/brief/with/coder.md

## Files
- [`main.tf`](main.tf) — Coder Docker template (`confighub-agent`) that installs the pinned, SHA-256-verified `cub` binary at workspace boot, persists `~/.local/bin` on `PATH`, wires hooks + runs `cub agent test`, binds `CONFIGHUB_SPACE` and optional scoped `CUB_TOKEN` (`confighub_agent_token`).

## 1. Push the template once
```sh
coder templates push confighub-agent --directory examples/attach/coder --yes
```

## 2. Intra-sandbox (Zero Hub local Space — zero signup)
Create one workspace without a Hub account and seed defaults/locks with the built-in `coder` starter (`confighub.starter.yaml` lets any cloned workspace restore them via `cub agent starter apply`):
```sh
coder create agent-1 --template confighub-agent --parameter confighub_space=shop-staging --yes
coder ssh agent-1
coder@agent-1:~$ cub agent starter coder --space shop-staging --save
coder@agent-1:~$ claude
```
Inside chat 1, lock a setting (`cub agent lock DB_MAX_CONNS --reason "RDS db.t3.medium connection ceiling"`). Open a fresh chat or second terminal inside `agent-1` and ask Claude or Codex to raise `DB_MAX_CONNS` to `80`—ConfigHub pauses the edit pre-write and quotes the exact reason.

## 3. Cross-sandbox (Cloud Hub Space — survives `coder delete`)
Promote your local Space operational memory & locks to Cloud Hub (`cub auth login && cub agent push --cloud --space shop-staging --apply-guards --guard-unit deploy-config --yes`), mint a scoped proposer key (`cub agent require-approval shop --variant live --agent agent-2`), and pass it via `confighub_agent_token`:
```sh
coder create agent-2 --template confighub-agent \
  --parameter confighub_space=shop-staging \
  --parameter confighub_agent_token="$CUB_AGENT_TOKEN" --yes
coder ssh agent-2
coder@agent-2:~$ claude
```
```text
✻ Welcome to Claude Code!
> fix the checkout timeout by raising DB_MAX_CONNS to 80
● Read(deploy-config.yaml)
● Edit(deploy-config.yaml)
  ⏸ ConfigHub held DB_MAX_CONNS=50 — locked by agent-1 ("RDS connection ceiling")
● Edit(pgbouncer.yaml)  # adds connection pooling instead of breaking the DB
```

## 4. Same Space flow from a laptop terminal (direct `--in coder:WORKSPACE` or local)
Launch Claude directly inside a Coder workspace or locally with zero edits to `~/.claude` or `~/.codex`:
```sh
cub agent claude --space shop-staging --in coder:agent-2   # launches inside Coder workspace agent-2
cub agent claude --space shop-staging                      # or locally in Zero Hub
```
*(Inside the Coder workspace itself, the template already binds `CONFIGHUB_SPACE` and hooks — just type `claude` or `codex`.)*
