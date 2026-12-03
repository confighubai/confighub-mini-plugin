---
description: What ConfigHub can do in this repo right now (memory, previews, prod gates, env sharing, OCI bundles)
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" mini card --guide 2>&1`

Show the card above verbatim in a code block. Follow it with one short, repo-specific prompt the person can say right now based on the detected files above. Do not run any commands or edit any files.
