---
description: Play an interactive, AI-led ConfigHub story in an isolated /tmp Space — synthetic sample app by default, or add --from-repo . to rehearse on a secret-free /tmp copy of your own repo
argument-hint: "[3-agents|cold-handoff|rds-lock|prod-hold|share-env|sandbox|approval-gate|gitops-fleet|app-config|1..36|starter] [--from-repo .] [--with STACK] [--in SANDBOX]"
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

Lead the person through a live, interactive ConfigHub story right inside this chat without touching their real repository (invoke `"${CLAUDE_PLUGIN_ROOT}/bin/confighub"` so this works identically in Claude Code, Dock-launched Claude Desktop, and `c3agent` pods):

1. If `$ARGUMENTS` is empty or `list`, run `"${CLAUDE_PLUGIN_ROOT}/bin/confighub" agent story` (or `agent story --all` if they asked for all stories), show the card clearly, and offer two safe choices: **sample app in `/tmp`** (`cub agent story 3-agents`) or **secret-free rehearsal copy of your own repo** (`cub agent story 3-agents --from-repo .` — excludes `.env*` and secrets).
2. Otherwise, run `"${CLAUDE_PLUGIN_ROOT}/bin/confighub" agent story $ARGUMENTS --setup-only` so ConfigHub creates an isolated `/tmp/confighub-story-...` scratch repo (synthetic sample by default, or secret-free copy when `--from-repo .` is passed), durable Space, real locks, and `.confighub-story.md` (original repo untouched).
3. Read `.confighub-story.md` inside that scratch folder, show the echoed `❯ cub ...` stdout and `● ConfigHub ON` status, set the scene in 2–3 short lines, and invite the person to trigger the real ConfigHub catch live:
   - For **`3-agents`** (or Story 28 / 35): show `wt-claude`'s lock on `db_max_conns=50`, then either ask the person to instruct `wt-codex` to raise `db_max_conns` to `80` or spawn a fresh cold subagent in `wt-codex` with zero memory of `wt-claude` so ConfigHub's real `PreToolUse` hook holds it and adapts with `pgbouncer: true`, followed by `wt-antigravity` tuning `static_cache_ttl: 600`.
   - For all other stories: run real `"${CLAUDE_PLUGIN_ROOT}/bin/confighub" agent ...` commands (with `CUB_MINI_CHANGES_DIR` pointing at the scratch `.story-changes` dir shown by `--setup-only`) and let the person trigger the real hold/block/undo live.
4. Keep turns crisp (3–5 lines each — never spoil the punchline upfront). At the end, offer either the next story along the Zero Hub → Cloud Hub (or optional Local Hub) ladder or wiring ConfigHub onto their real repo (`cub agent setup`), and offer to delete the temporary `/tmp/confighub-story-...` folder.
