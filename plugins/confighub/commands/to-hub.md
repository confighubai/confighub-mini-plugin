---
description: Zero/Local → Local or Cloud Hub: promote what agents changed in this Space, and why, to ConfigHub (cub agent push)
disable-model-invocation: true
argument-hint: "[--local | --cloud] [--space SPACE] [--apply-guards --guard-unit UNIT] [--flow-counts] [--yes] [--context NAME]"
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" mini to-hub $ARGUMENTS 2>&1`

Show the person the output above exactly as it is, in a code block, and add nothing to it.
