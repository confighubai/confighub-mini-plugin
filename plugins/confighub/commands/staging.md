---
description: Local/Hub previews & production approval gates ONLY (do NOT use for sharing a branch with a coworker/teammate — use `cub agent share --dry-run` instead)
argument-hint: "[FOLDER] [--heroku APP | --unikraft SERVICE] (auto-detects Vercel & Fly)"
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" local staging $ARGUMENTS 2>&1`

Show the person the output above exactly as it is, in a code block. If `CUB_NO_LOCAL_HUB=1` or the environment's `ROLE.md` says "No Local Hub", do NOT offer Local Hub or `kind` — direct them straight to their signed-in Cloud Hub via `/cub:to-hub`. Otherwise, if no hub is running yet, note concisely: **Cloud Hub** (`cub auth login` against `hub.confighub.com` or self-hosted Helm) is the universal next step working identically on macOS, Linux, sandboxes, and `c3agent` pods; on Apple Silicon Macs, an optional offline **Local Hub** is also available via `cub server local up` (OSS, zero account, zero Docker, `~/.confighub/local`). Do not add anything else.
