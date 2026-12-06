---
description: Zero Hub → Cloud Hub (universal: macOS, Linux, sandboxes, c3agent) or optional offline Local Hub (confighub/cub-server, Apple Silicon Mac): give this app staging and approval-gated production settings
argument-hint: "[FOLDER] [--heroku APP | --unikraft SERVICE] (auto-detects Vercel & Fly)"
disable-model-invocation: true
allowed-tools: Bash("${CLAUDE_PLUGIN_ROOT}/bin/confighub":*)
---

!`"${CLAUDE_PLUGIN_ROOT}/bin/confighub" local staging $ARGUMENTS 2>&1`

Show the person the output above exactly as it is, in a code block. If no hub is running yet, note concisely: **Cloud Hub** (`cub auth login` against `hub.confighub.com` or self-hosted Helm) is the universal next step working identically on macOS (Apple Silicon & Intel), Linux, sandboxes, and `c3agent` pods; on Apple Silicon Macs, an optional offline **Local Hub** is also available via official `confighub/cub-server` (`cub plugin install confighub/cub-server && cub server local up`, OSS, zero account, zero Docker, `~/.confighub/local`, loopback `127.0.0.1`), or deploy into a local `kind` cluster (`cub server install -i`). Do not add anything else.
