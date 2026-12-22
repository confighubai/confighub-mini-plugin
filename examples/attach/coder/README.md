# ConfigHub + Coder (Intra-Sandbox & Cross-Sandbox Durable Spaces)

- **Sandbox** (Coder workspace, Daytona container, `nono`, Git worktree) = **disposable compute** that dies when you run `coder delete`.
- **Space** (ConfigHub) = **durable context** attached to that workspace — your local `.env`, `pyproject.toml`, `config.toml`, `wrangler.jsonc`, `config.yaml`, decision reasons (`why`), and field locks — that survives fresh chats, worktrees, and container teardown.

Human guide: https://confighub.github.io/helm-expt/ai-agents/brief/with/coder.html  
Agent runbook: https://confighub.github.io/helm-expt/ai-agents/brief/with/coder.md

## Files
- [`main.tf`](main.tf) — Coder Docker template (`confighub-agent`) that installs the pinned, SHA-256-verified `confighub` binary at workspace boot, runs `confighub agent setup` + `confighub agent test`, and attaches `CONFIGHUB_SPACE` when configured.

## 1. Push the template once
```sh
coder templates push confighub-agent --directory examples/attach/coder --yes
```

## 2. Intra-sandbox (Zero Hub local Space — one workspace, fresh chats & parallel worktrees)
Create one workspace without a Hub account. Local config files (`.env`, `pyproject.toml`, `config.toml`, `config.yaml`) and field locks stay durable inside your local Space across fresh chats and sibling Git worktrees:
```sh
coder create agent-1 --template confighub-agent --parameter confighub_space=shop-staging --yes
coder ssh agent-1
coder@agent-1:~$ claude
```
Inside chat 1, lock a setting (`confighub agent lock DB_MAX_CONNS --reason "RDS db.t3.medium connection ceiling"`). Open a fresh chat or second terminal inside `agent-1` and ask Claude or Codex to raise `DB_MAX_CONNS` to `80`—ConfigHub pauses the edit pre-write and quotes the exact reason.

## 3. Cross-sandbox (Cloud Hub Space — durable context across ephemeral containers)
Promote your local Space decisions & locks to a shared Hub Space (`cub agent push --cloud --space shop-staging --apply-guards --guard-space shop-staging --guard-unit deploy-config --yes`), then spin up separate sandboxes attached to that same Space:
```sh
coder create agent-2 --template confighub-agent --parameter confighub_space=shop-staging --yes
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
