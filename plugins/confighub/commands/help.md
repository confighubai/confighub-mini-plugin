---
description: What ConfigHub can do in this repo right now (Zero Hub → Local Hub → Cloud Hub · cub agent + cub bundle)
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" mini card --guide 2>&1`

Show the card above verbatim in a code block. Below it, if helpful, briefly orient the person to the 3 stages (**Zero Hub** Free OSS Agents Tier → **Local Hub** via `cub agent push --local` or `/confighub:staging` → **Cloud Hub** via `cub agent push --cloud` or `/confighub:to-hub`), the **2 plugin extras on classic `cub`** (`cub agent` — `claude|codex|agy`, `connect`, `sandbox`, `why`, `lock`, `share`, `join`, `preview`, `push` — and `cub bundle` for K8s 1.36+ OCI Config Bundles; `cub env`, `cub repo`, `cub local`, and `cub mini` remain compatibility aliases), plus the 6 slash commands (`/confighub:help`, `/confighub:why`, `/confighub:changes`, `/confighub:inventory`, `/confighub:staging`, `/confighub:to-hub`). Remind them they can just speak plain English inside chat. Finish with one short, repo-specific prompt the person can say right now based on the detected files above. Do not run any commands or edit any files.
