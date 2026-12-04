---
description: What agents changed in this folder's configuration, and why
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" mini changes --summary --card`

Show the record above verbatim in a code block. Follow it with one next step for the person to try in this chat.

If it lists a setting, name it in a suggested question: “Before I change SETTING back, where is it used, and what was the reason for changing it?” You can also mention `cub agent lock SETTING --reason WHY` to freeze it, `cub agent undo --dry-run` to preview reverting only config edits, `cub agent changes --export-md diff.md` (or `--export-html diff.html`) to share a redacted diff card, `cub repo starter-export --out starter.yaml` to export a reusable 1-file starter, or `/confighub:help` to see previews, prod gates, env sharing, and OCI bundles. Use only the setting name in the question. If there are no recorded settings, suggest asking for an ordinary settings edit with a reason, then asking a fresh chat in the same folder why it changed — or running `/confighub:help` to see everything ConfigHub can do in this folder. Do not run the suggestion or change any files.
