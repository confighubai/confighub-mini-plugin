---
description: What ConfigHub can do in this repo right now (Zero Hub → Local Hub → Cloud Hub · cub agent + cub bundle)
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" mini card --guide 2>&1`

Show the card above verbatim in a code block. Below it, if helpful, briefly orient the person to the 3 stages (**Zero Hub** Free OSS Agents Tier → **Cloud Hub** via `cub agent push --cloud` or optional offline **Local Hub** on Apple Silicon via `cub server local up`), the **primary plugin noun `cub agent`** (`story`, `claude|codex|agy`, `connect`, `starter`, `sandbox`, `why`, `lock`, `share`, `join`, `preview`, `push`; plus `cub bundle` as an advanced K8s 1.36+ Image Volumes preview), and the slash commands (`/cub:help`, `/cub:story`, `/cub:card`, `/cub:lock`, `/cub:why`, `/cub:changes`, `/cub:inventory`, `/cub:staging`, `/cub:to-hub`). Remind them they can just speak plain English inside chat (e.g. *"Walk me through David's 3-agent story"*). Finish with one short, repo-specific prompt the person can say right now based on the detected files above. Do not run any commands or edit any files.
