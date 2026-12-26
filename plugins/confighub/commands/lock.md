---
description: Lock a config setting key name against agent overwrites with a reason (or --list / --unlock)
argument-hint: "KEY_NAME --reason \"why\""
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" agent lock $ARGUMENTS 2>&1`

Show the person the answer above clearly, including the echoed `❯ cub agent lock ...` command line.
