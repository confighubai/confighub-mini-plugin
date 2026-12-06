---
description: Zero Hub → Local Hub (via confighub/cub-server on Apple Silicon Mac) or Cloud Hub: give this app staging and approval-gated production settings
argument-hint: "[FOLDER] [--heroku APP | --unikraft SERVICE] (auto-detects Vercel & Fly)"
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" local staging $ARGUMENTS 2>&1`

Show the person the output above exactly as it is, in a code block. If no hub is running yet, note concisely: on Apple Silicon Macs, Local Hub starts via official `confighub/cub-server` (`cub plugin install confighub/cub-server && cub server local up`, Evaluation License, `~/.confighub/local`, loopback `127.0.0.1`); on Linux or Intel Macs, connect to a **Cloud Hub** (`cub auth login`) or deploy into a local `kind` cluster (`cub server install -i`). Do not add anything else.
