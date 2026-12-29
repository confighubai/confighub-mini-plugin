# Connect a Cloud Hub or Install the Optional Local Hub (`cub-server`)

After starting offline with **Zero Hub** (the MIT plugin), **Cloud Hub (`hub.confighub.com` or self-hosted Helm)** is the universal next step—it works identically on **macOS (Apple Silicon & Intel), Linux, sandboxes, and `c3agent` pods** via `cub auth login`.

If you are on an **Apple Silicon Mac** and want an **optional offline laptop mode** (zero account, zero Docker, loopback `127.0.0.1`), the **Local Hub** runs a real ConfigHub server, Web UI, and PostgreSQL locally so you can test staging vs. approval-gated production without creating a cloud account.

Local Hub server installation is provided by the official **[`confighub/cub-server`](https://github.com/confighub/cub-server)** plugin for `cub`. The Claude Code / Codex plugin in this repository (`confighub-mini-plugin`) is **100% MIT-licensed Zero-Hub client code** and never bundles or redistributes the ConfigHub server binary.

## The current release

| Component | Source | License |
|---|---|---|
| **Zero-Hub plugin (Claude Code · Codex · Antigravity)** (`v0.99.68`) | [release assets](https://github.com/confighubai/confighub-mini-plugin/releases) (~7 MB gzipped, macOS & Linux, zero server) | MIT |
| **Cloud / Self-Hosted Hub** *(universal next step)* | [`hub.confighub.com`](https://hub.confighub.com) or [self-hosted Helm](self-hosted-helm.md) (macOS Apple Silicon & Intel, Linux, sandboxes, `c3agent` pods) | OSS ([`confighub/confighub`](https://github.com/confighub/confighub)) / Hosted |
| **Official Local Hub installer** *(optional offline mode, Apple Silicon Macs)* (`cub-server v0.5.1+`) | `cub plugin install server` ([`confighub/cub-server`](https://github.com/confighub/cub-server); Apple Silicon Macs only, ~125 MB download / ~490 MB on disk after first start including download cache, loopback `127.0.0.1`, stored in `~/.confighub/local`) | OSS ([`confighub/confighub`](https://github.com/confighub/confighub)) |
| **Full `cub` CLI** | `v0.11` or later ([`docs.confighub.com`](https://docs.confighub.com)) | MIT |

## Using Zero Hub without installing `cub`

- **In Zero Hub (plugin-only):** Use the 6 Claude slash commands (`/cub:why`, `/cub:changes`, `/cub:help`, `/cub:inventory`, `/cub:staging`, `/cub:to-hub`) — no separate `cub` install needed. On Codex CLI or Google Antigravity, call `~/.codex/confighub/bin/confighub` or `$HOME/confighub-mini-plugin/plugins/confighub/bin/confighub` directly.
- **Running CLI commands directly in your terminal:** Install the real, up-to-date `cub` CLI (`v0.11+`, `curl -fsSL https://hub.confighub.com/cub/install.sh | sh` — see [docs.confighub.com](https://docs.confighub.com)). When you first run a Local Hub or `cub secret` command interactively, the plugin prompts `Install ConfigHub open source tools? [y/N]` to install `cub` plus official plugins progressively.

**Which commands need a hub vs. Zero Hub (plugin alone):**
- **Zero Hub (plugin alone — offline, zero server, zero account):** `cub env share|join|exec`, `cub bundle init|validate|build|inspect|podspec`, `cub agent why|changes|lock|undo|halt|card`, `cub repo inventory|review|drift|starter-export`.
- **Cloud Hub (`hub.confighub.com` / self-hosted Helm) or optional Local Hub (`cub server local up` / `cub local start`):** `cub repo adopt|set|upload|deliver|rollback`, `cub changeorder list`, `cub variant approve --change-order BASE/ORDER [--reject --note WHY]`, `cub secret set|list|files`, `cub env preview|try`, `cub local connect|offer`.

## What you are installing

- **Universal next step — Cloud Hub (macOS Apple Silicon & Intel, Linux, sandboxes, `c3agent` pods):** sign up at [hub.confighub.com](https://hub.confighub.com) (or deploy [self-hosted Helm](self-hosted-helm.md)) and run `cub auth login`. Zero local database or architecture limits.
- **Optional offline laptop mode — Local Hub on Apple Silicon Macs (zero Docker, zero account):** `cub server local up` (`v0.5.1+`, or `/cub:staging` / `cub local start`) downloads the official OSS ConfigHub server, Web UI, and PostgreSQL (**~125 MB download; ~490 MB on disk after first start including download cache**) into `~/.confighub/local`, binds loopback-only (`127.0.0.1` via `CONFIGHUB_LISTEN_ADDRESS`), runs migrations, starts all three as ordinary local processes, and signs `cub` in automatically.
- **Self-hosted local Kubernetes option (Linux, Intel Macs, or `kind`):** deploy into a local `kind` cluster or existing Kubernetes cluster with `cub server install -i` (from the same `confighub/cub-server` plugin). Want native zero-Docker `cub server local up` on Linux or Intel macOS? Upvote or comment on [`confighub/cub-server#50`](https://github.com/confighub/cub-server/issues/50).

## Install in one step, from Claude Code

1. Install the MIT Zero-Hub Claude Code plugin:
   ```bash
   claude plugin marketplace add confighubai/confighub-mini-plugin
   claude plugin install cub@confighub
   ```
2. Install the official `cub-server` plugin and start your Local Hub:
   ```bash
   cub plugin install server
   cub server local up
   ```
   *(Once `cub` is installed, `cub local start`, `cub local status`, `cub local open`, `cub local stop`, and `cub local uninstall --delete-data` delegate directly to `cub server local up|status|open|down|down --purge`.)*
3. Inside Claude Code, run `/cub:staging` in your app folder to create `base`, `staging`, and approval-gated `live` copies on the hub, or `/cub:to-hub` to push local change history to either your Local Hub or Cloud Hub.

## Install by hand, without the plugin

These commands work directly in any terminal without Claude Code:

```bash
# 1. Install the official server plugin for cub
cub plugin install server

# 2. Start ConfigHub server + Web UI + PostgreSQL locally (Apple Silicon macOS, ~45s first run)
cub server local up

# 3. Verify it answers and open the Web UI signed in
cub space list
cub server local status
cub server local open
```

For Linux or Intel macOS (uses Docker + `kubectl`):

```bash
cub plugin install server
cub server install -i
```

## Upgrade the Local Hub or plugin

To upgrade the `cub-server` plugin (since `cub plugin install` upgrades an installed plugin in place) and move your Local Hub instance to the newest ConfigHub release:

```bash
cub plugin install server
cub server local up --upgrade
```

To upgrade the Claude Code Zero-Hub plugin:

```bash
claude plugin marketplace update confighub
claude plugin update cub@confighub
```

## Remove the hub

Stop the Local Hub processes (keeps your data in `~/.confighub/local`):

```bash
cub server local down
# or: cub local stop
```

To delete all local data, stop the instance and remove `~/.confighub/local`:

```bash
cub local uninstall --delete-data
# (delegates to: cub server local down --purge)
```

## In a container or a CI job

- **Zero-Hub CI & PR review (no server needed):** the MIT plugin binary runs offline (`cub bundle validate`, `cub bundle build`, `cub repo inventory`, `cub repo review`).
- **Hub-backed CI & PR audit:** sign in to a Cloud Hub (`hub.confighub.com` or self-hosted Helm) or deploy an ephemeral cluster with `cub plugin install server && cub server install -i`. See [CI and sandboxes](ci-and-sandboxes.md).

## What the package contains

- **`confighub-mini-plugin` (this repo, MIT):** Claude Code, Codex & Antigravity hooks, 6 slash commands, skills, and the lightweight launcher (`plugins/confighub/bin/confighub` + Git-committed `SHA256SUMS`) that fetches only your machine's ~7 MB Zero-Hub binary from GitHub Releases on first run (verified fail-closed against `SHA256SUMS`). Contains **no** compiled binaries in Git, **no** ConfigHub server, and **no** PostgreSQL.
- **`confighub/cub-server` (official server plugin, OSS):** downloads and runs the official OSS ConfigHub server, Web UI, and PostgreSQL directly on your machine (source in [`confighub/confighub`](https://github.com/confighub/confighub)).

## Report a problem

- Plugin, CLI, or walkthrough issues: open an issue on [`confighubai/confighub-mini-plugin`](https://github.com/confighubai/confighub-mini-plugin/issues).
- Local server (`cub server local up`) issues: open an issue on [`confighub/cub-server`](https://github.com/confighub/cub-server/issues).
