---
description: What ConfigHub can do in this repo right now (Zero Hub → Local Hub → Cloud Hub + 7 cub nouns)
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" mini card --guide 2>&1`

Show the card above verbatim in a code block. Below it, if helpful, briefly orient the person to the 3 stages (**Zero Hub** offline plugin → **Local Hub** via `/confighub:staging` or `cub local start` → **Cloud Hub** via `/confighub:to-hub` or `cub local to-hub`) and the canonical CLI command groups (`cub env`, `cub bundle`, `cub agent`, `cub repo`, `cub secret`, `cub local`, plus core `cub changeorder list` and `cub variant approve --change-order`; `cub mini ...` remains a compatibility alias for plugin commands), plus the 6 slash commands (`/confighub:help`, `/confighub:why`, `/confighub:changes`, `/confighub:inventory`, `/confighub:staging`, `/confighub:to-hub`; use `cub agent permissions`, `cub agent checks`, and `cub repo starter` from the CLI). Finish with one short, repo-specific prompt the person can say right now based on the detected files above. Do not run any commands or edit any files.
