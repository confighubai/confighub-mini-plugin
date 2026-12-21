# ConfigHub + Coder (Intra-Sandbox & Cross-Sandbox Durable Context)

Ephemeral workspaces die when you run `coder delete`. ConfigHub keeps your config decisions, field locks, and staging boundaries alive across fresh chats, sibling worktrees, and separate Coder sandboxes—with zero laptop setup.

Human guide: https://confighub.github.io/helm-expt/ai-agents/brief/with/coder.html  
Agent runbook: https://confighub.github.io/helm-expt/ai-agents/brief/with/coder.md

## Files
- [`main.tf`](main.tf) — Coder Docker template (`confighub-agent`) that installs the pinned, SHA-256-verified `confighub` binary at workspace boot and runs `confighub agent setup` + `confighub agent test` automatically.

## 1. Push the template once
```sh
coder templates push confighub-agent --directory examples/attach/coder --yes
```

## 2. Intra-sandbox (Zero Hub — one workspace, fresh chats & parallel worktrees)
Create one workspace without a Hub account. Fresh chats and sibling Git worktrees inside `agent-1` share local memory and field locks automatically:
```sh
coder create agent-1 --template confighub-agent --yes
coder ssh agent-1
coder@agent-1:~$ claude
```
Inside chat 1, lock a setting (`confighub agent lock DB_MAX_CONNS --reason "RDS db.t3.medium connection ceiling"`). Open a fresh chat or second terminal inside `agent-1` and ask Claude or Codex to raise `DB_MAX_CONNS` to `80`—ConfigHub pauses the edit pre-write and quotes the exact reason.

## 3. Cross-sandbox (Cloud Hub — durable context across ephemeral containers)
Create two separate sandboxes joined to the same ConfigHub Space (`shop-staging`), or destroy `agent-1` and spin up `agent-2`:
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

Promote local locks from `agent-1` to server-enforced Hub guards with:
```sh
confighub local to-hub --apply-guards --space shop-staging --unit deploy-config --yes
```

## 4. Same flow on a laptop without Coder
No Coder server required—run the exact same session-scoped flow locally with zero global `~/.claude` or `~/.codex` edits:
```sh
confighub agent run claude --space shop-staging --test
```
