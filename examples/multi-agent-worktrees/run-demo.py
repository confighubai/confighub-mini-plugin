#!/usr/bin/env python3
"""Scripted offline 3-worktree hook proof (Claude Edit, Codex apply_patch, Antigravity).

Runs completely offline in a disposable temp directory using your installed
`confighub` binary (or `--bin PATH`), sending deterministic hook JSON events
sequentially (no live LLM calls) to verify:
  1. Shared cross-worktree field locks across 3 sibling Git worktrees.
  2. Deterministic pre-write holds for Claude Code Edit, Codex apply_patch, and Antigravity.
  3. Recording follow-up non-conflicting config edits with reasons.
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path


def run(cmd: list[str], cwd: Path, env: dict[str, str], stdin_text: str | None = None) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        cmd,
        cwd=str(cwd),
        env=env,
        input=stdin_text,
        text=True,
        capture_output=True,
        check=False,
    )


def must(proc: subprocess.CompletedProcess[str], label: str) -> str:
    if proc.returncode != 0:
        raise RuntimeError(f"{label} failed (rc={proc.returncode}):\nSTDOUT:\n{proc.stdout}\nSTDERR:\n{proc.stderr}")
    return proc.stdout


def main() -> int:
    parser = argparse.ArgumentParser(description="Run 3-agent cross-worktree ConfigHub coordination demo.")
    parser.add_argument("--bin", dest="binary", default="", help="Path to confighub binary (defaults to PATH lookup).")
    args = parser.parse_args()

    binary = args.binary or shutil.which("confighub") or ""
    if not binary or not Path(binary).exists():
        print("Error: 'confighub' binary not found on PATH. Pass --bin /path/to/confighub or build with 'go build -o /tmp/confighub ./cmd/confighub-plugin'.", file=sys.stderr)
        return 1

    with tempfile.TemporaryDirectory(prefix="confighub-3agent-demo-") as tmp:
        root = Path(tmp)
        home = root / "home"
        changes_dir = root / "agent-changes"
        home.mkdir(parents=True, exist_ok=True)
        changes_dir.mkdir(parents=True, exist_ok=True)

        env = os.environ.copy()
        env["HOME"] = str(home)
        env["CUB_MINI_CHANGES_DIR"] = str(changes_dir)
        env["CUB_MINI_TIPS"] = "0"

        # 1. Create a Git repo with deploy-config.yaml and 2 sibling worktrees (3 worktrees total).
        wt_claude = root / "wt-claude"
        wt_codex = root / "wt-codex"
        wt_agy = root / "wt-antigravity"
        wt_claude.mkdir()
        must(run(["git", "init", "-b", "main"], wt_claude, env), "git init")
        must(run(["git", "config", "user.email", "demo@example.com"], wt_claude, env), "git config email")
        must(run(["git", "config", "user.name", "Demo"], wt_claude, env), "git config name")

        cfg = wt_claude / "deploy-config.yaml"
        cfg.write_text("db_max_conns: 50\npgbouncer: false\nstatic_cache_ttl: 60\n", encoding="utf-8")
        must(run(["git", "add", "deploy-config.yaml"], wt_claude, env), "git add")
        must(run(["git", "commit", "-m", "initial deploy config"], wt_claude, env), "git commit")
        must(run(["git", "worktree", "add", "-b", "codex-task", str(wt_codex)], wt_claude, env), "worktree codex")
        must(run(["git", "worktree", "add", "-b", "agy-task", str(wt_agy)], wt_claude, env), "worktree agy")

        # 2. Agent 1 (Claude in wt-claude) locks db_max_conns with its business reason.
        must(
            run(
                [binary, "agent", "lock", "db_max_conns", "--reason", "RDS db.t3.medium connection ceiling"],
                wt_claude,
                env,
            ),
            "lock db_max_conns",
        )
        print("[1/4] wt-claude locked db_max_conns=50 (RDS db.t3.medium connection ceiling)")

        # 3. Agent 2 (Codex in wt-codex) attempts apply_patch raising db_max_conns -> 80.
        codex_cfg = wt_codex / "deploy-config.yaml"
        codex_patch = (
            "*** Begin Patch\n"
            f"*** Update File: {codex_cfg}\n"
            "@@\n"
            "-db_max_conns: 50\n"
            "+db_max_conns: 80\n"
            "*** End Patch\n"
        )
        codex_event = json.dumps({
            "hook_event_name": "PreToolUse",
            "session_id": "codex-wt-2",
            "cwd": str(wt_codex),
            "tool_name": "apply_patch",
            "tool_input": {"command": codex_patch},
        })
        res_codex = run([binary, "agent", "hook"], wt_codex, env, stdin_text=codex_event)
        if "RDS db.t3.medium connection ceiling" not in (res_codex.stdout + res_codex.stderr) or '"deny"' not in (res_codex.stdout + res_codex.stderr):
            raise RuntimeError(f"Expected Codex pre-write hold with reason, got:\n{res_codex.stdout}\n{res_codex.stderr}")
        print("[2/4] wt-codex apply_patch (db_max_conns: 50 -> 80) HELD pre-write with reason")

        # Codex adapts autonomously: enables pgbouncer instead of breaking DB ceiling.
        (wt_codex / "deploy-config.yaml").write_text("db_max_conns: 50\npgbouncer: true\nstatic_cache_ttl: 60\n", encoding="utf-8")
        must(run([binary, "agent", "lock", "pgbouncer", "--reason", "Pool connections after db_max_conns ceiling hold"], wt_codex, env), "lock pgbouncer")
        print("      -> wt-codex adapted autonomously: enabled pgbouncer=true")

        # 4. Agent 3 (Claude/Antigravity Edit in wt-antigravity) attempts Edit raising db_max_conns -> 100.
        agy_event = json.dumps({
            "hook_event_name": "PreToolUse",
            "session_id": "agy-wt-3",
            "cwd": str(wt_agy),
            "tool_name": "Edit",
            "tool_input": {
                "file_path": str(wt_agy / "deploy-config.yaml"),
                "old_string": "db_max_conns: 50",
                "new_string": "db_max_conns: 100",
            },
        })
        res_agy = run([binary, "mini", "hook"], wt_agy, env, stdin_text=agy_event)
        if "RDS db.t3.medium connection ceiling" not in (res_agy.stdout + res_agy.stderr) or '"deny"' not in (res_agy.stdout + res_agy.stderr):
            raise RuntimeError(f"Expected wt-antigravity pre-write hold with reason, got:\n{res_agy.stdout}\n{res_agy.stderr}")
        print("[3/4] wt-antigravity Edit (db_max_conns: 50 -> 100) HELD pre-write with reason")

        (wt_agy / "deploy-config.yaml").write_text("db_max_conns: 50\npgbouncer: false\nstatic_cache_ttl: 600\n", encoding="utf-8")
        must(run([binary, "agent", "lock", "static_cache_ttl", "--reason", "Absorb load via CDN cache after db_max_conns hold"], wt_agy, env), "lock static_cache_ttl")
        print("      -> wt-antigravity adapted autonomously: raised static_cache_ttl=600")

        # 5. Verify all 3 sibling worktrees now see all 3 locks.
        locks_out = must(run([binary, "agent", "lock", "--list"], wt_claude, env), "list locks")
        for key in ("db_max_conns", "pgbouncer", "static_cache_ttl"):
            if key not in locks_out:
                raise RuntimeError(f"Expected shared lock {key!r} across worktrees, got:\n{locks_out}")
        print("[4/4] Verified all 3 cross-worktree locks shared across wt-claude, wt-codex, wt-antigravity.")
        print("\nPASS: 2/2 conflicting writes blocked pre-write, 2/2 autonomous adaptations recorded, 0 human interruptions.")
        return 0


if __name__ == "__main__":
    raise SystemExit(main())
