# Three-Worktree Hook Proof (Scripted Offline Demo → Optional Hub Guards)

> **Note — scripted hook test, not live LLM sessions:** `run-demo.py` sends deterministic, handwritten hook JSON events sequentially to the real `confighub` binary across three sibling Git worktrees and writes the follow-up config edits itself. It verifies cross-worktree lock enforcement and pre-write denial deterministically in 5 seconds; it does not measure live concurrent LLM behavior.

Exercises **three harness hook formats** (Claude Code `Edit`, Codex CLI `apply_patch`, and Antigravity `edit_file`) across **three sibling Git worktrees** of one repository:

1. **Worktree 1 (`wt-claude`)** sets `db_max_conns: 50` and locks it (`RDS db.t3.medium connection ceiling`).
2. **Worktree 2 (`wt-codex`)** sends a Codex `apply_patch` hook event raising `db_max_conns` to `80` → **blocked pre-write** with the exact reason → the script then writes `pgbouncer: true` to show a non-conflicting follow-up edit.
3. **Worktree 3 (`wt-antigravity`)** sends an Antigravity edit event targeting `db_max_conns` → **blocked pre-write** → the script then writes `static_cache_ttl: 600` instead.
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
