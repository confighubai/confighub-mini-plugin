# Three-Agent Multi-Worktree Coordination (Local-First → Optional Hub Guards)

Demonstrates **three coding assistants** (Claude Code, Codex CLI, and Antigravity) working concurrently across **three sibling Git worktrees** of one repository:

1. **Worktree 1 (`wt-claude`)** sets `db_max_conns: 50` and locks it (`RDS db.t3.medium connection ceiling`).
2. **Worktree 2 (`wt-codex`)** tries to raise `db_max_conns` to `80` via `apply_patch` → **blocked pre-write** with the exact reason → adapts autonomously by adding `pgbouncer: true` (zero human interruptions).
3. **Worktree 3 (`wt-antigravity`)** tries to edit `db_max_conns` → **blocked pre-write** → adapts by tuning `static_cache_ttl: 600` instead.
4. **Optional (`--with-hub`):** promotes all local locks to server-enforced ConfigHub guards via `confighub local to-hub --apply-guards` and verifies that a second scoped Ed25519 ServiceAccount cannot overwrite the guarded field.

## Run offline in 5 seconds (Zero Hub)
```sh
python3 examples/multi-agent-worktrees/run-demo.py
```

If `confighub` is built locally from source:
```sh
go build -o /tmp/confighub ./cmd/confighub-plugin
python3 examples/multi-agent-worktrees/run-demo.py --bin /tmp/confighub
```

Everything runs inside an isolated temporary directory and leaves your repository and `~/.confighub` untouched.
