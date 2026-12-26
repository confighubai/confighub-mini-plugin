---
description: Show ConfigHub ON/OFF/HALTED status, tracked settings, and active field locks
argument-hint: "[--space NAME]"
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" agent card $ARGUMENTS 2>&1`

Show the person the answer above exactly as it is, in a code block, and add nothing to it.
