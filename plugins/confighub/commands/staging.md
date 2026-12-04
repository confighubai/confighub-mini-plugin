---
description: Zero Hub → Local Hub: give this app staging and approval-gated production settings on your laptop
argument-hint: "[FOLDER] [--heroku APP | --unikraft SERVICE] (auto-detects Vercel & Fly)"
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" mini staging $ARGUMENTS 2>&1`

Show the person the output above exactly as it is, in a code block, and add nothing to it.
