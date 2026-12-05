# Install the Local Hub (`cub-server`)

The **Local Hub** runs a real ConfigHub server, Web UI, and PostgreSQL locally on your laptop so you can test staging vs. approval-gated production without creating a cloud account.

Local Hub server installation is provided by the official **[`confighub/cub-server`](https://github.com/confighub/cub-server)** plugin for `cub`. The Claude Code / Codex plugin in this repository (`confighub-mini-plugin`) is **100% MIT-licensed Zero-Hub client code** and never bundles or redistributes the ConfigHub server binary.

## The current release

| Component | Source | License |
|---|---|---|
| **Zero-Hub plugin (Claude Code · Codex · Antigravity)** (`v0.99.47`) | [`confighubai/confighub-mini-plugin/releases`](https://github.com/confighubai/confighub-mini-plugin/releases) (~4.8 MB gzipped, macOS & Linux, zero server) | MIT |
| **Official Local Hub installer** (`cub-server v0.5.1+`) | `cub plugin install confighub/cub-server` ([`confighub/cub-server`](https://github.com/confighub/cub-server); Apple Silicon macOS, ~125 MB total, loopback `127.0.0.1`) | Plugin: MIT · ConfigHub server: [Evaluation License](https://github.com/confighub/cub-server/blob/main/EVALUATION-LICENSE.txt) |
| **Full `cub` CLI** | `v0.11` or later ([`docs.confighub.com`](https://docs.confighub.com)) | MIT |

**Which commands need a hub vs. Zero Hub (plugin alone):**
- **Zero Hub (plugin alone — offline, zero server, zero account):** `cub env share|join|exec`, `cub bundle init|validate|build|inspect|podspec`, `cub agent why|changes|lock|undo|halt|card`, `cub repo inventory|review|drift|starter-export`.
- **Local Hub (`cub server local up` / `cub local start`) or Remote Hub (`hub.confighub.com`):** `cub repo adopt|set|upload|deliver|rollback`, `cub inbox list|approve|refuse`, `cub secret set|list|files`, `cub env preview|try`, `cub local connect|offer`.

## What you are installing

- **On Apple Silicon macOS (no Docker, no Kubernetes):** `cub server local up` (`v0.5.1+`) downloads the official ConfigHub server, Web UI, and PostgreSQL (~125 MB total: 59 MB server + 4 MB UI + 62 MB Postgres) into `~/.confighub/local`, binds loopback-only (`127.0.0.1` via `CONFIGHUB_LISTEN_ADDRESS`), runs migrations, starts all three as ordinary local processes, and signs `cub` in automatically. Use of the ConfigHub server is governed by the [ConfigHub Evaluation License Agreement](https://github.com/confighub/cub-server/blob/main/EVALUATION-LICENSE.txt) saved at `~/.confighub/local/EVALUATION-LICENSE.txt`.
- **On Linux, Intel macOS, or Kubernetes:** use a **Cloud Hub** (`hub.confighub.com`) or run `cub server install -i` (from the same `confighub/cub-server` plugin) to deploy ConfigHub into an existing cluster or a local `kind` cluster.
- **Or skip Local Hub completely:** sign up at [hub.confighub.com](https://hub.confighub.com) and run `cub auth login` for a Cloud Hub (Remote / Hosted).

## Install in one step, from Claude Code

1. Install the MIT Zero-Hub Claude Code plugin:
   ```bash
   claude plugin marketplace add confighubai/confighub-mini-plugin
   claude plugin install confighub@confighub
   ```
2. Install the official `cub-server` plugin and start your Local Hub:
   ```bash
   cub plugin install confighub/cub-server
   cub server local up
   ```
   *(Once `cub` is installed, `cub local start`, `cub local status`, `cub local open`, `cub local stop`, and `cub local uninstall --delete-data` delegate directly to `cub server local up|status|open|down|down --purge`.)*
3. Inside Claude Code, run `/confighub:staging` in your app folder to create `base`, `staging`, and approval-gated `live` copies on the hub, or `/confighub:to-hub` to push local change history to either your Local Hub or Remote Hub.

## Install by hand, without the plugin

These commands work directly in any terminal without Claude Code:

```bash
# 1. Install the official server plugin for cub
cub plugin install confighub/cub-server

# 2. Start ConfigHub server + Web UI + PostgreSQL locally (Apple Silicon macOS, ~45s first run)
cub server local up

# 3. Verify it answers and open the Web UI signed in
cub space list
cub server local status
cub server local open
```

For Linux or Intel macOS (uses Docker + `kubectl`):

```bash
cub plugin install confighub/cub-server
cub server install -i
```

## Move to a newer confighub mini

To upgrade the `cub-server` plugin and move your Local Hub instance to the newest ConfigHub release:

```bash
cub plugin upgrade server
cub server local up --upgrade
```

To upgrade the Claude Code Zero-Hub plugin:

```bash
claude plugin marketplace update confighub
claude plugin update confighub@confighub
```

## Remove the hub

Stop the Local Hub processes (keeps your data in `~/.confighub/local`):

```bash
cub server local down
# or: cub local stop
```

To delete all local data, stop the instance and remove `~/.confighub/local`.

## In a container or a CI job

- **Zero-Hub CI & PR review (no server needed):** the MIT plugin binary runs offline (`cub bundle validate`, `cub bundle build`, `cub repo inventory`, `cub repo review`).
- **Hub-backed CI & PR audit:** sign in to a Remote Hub (`hub.confighub.com` or self-hosted Helm) or deploy an ephemeral cluster with `cub plugin install confighub/cub-server && cub server install -i`. See [CI and sandboxes](ci-and-sandboxes.md).

## What the package contains

- **`confighub-mini-plugin` (this repo, MIT):** Claude Code & Codex hooks, 6 slash commands, skills, and the ~5 MB Zero-Hub client binary (`plugins/confighub/bin/confighub-*.gz`, verified against `SHA256SUMS`). Contains **no** ConfigHub server and **no** PostgreSQL.
- **`confighub/cub-server` (official server plugin):** downloads the official ConfigHub server binary, Web UI, and PostgreSQL directly on your machine under the [ConfigHub Evaluation License Agreement](https://github.com/confighub/cub-server/blob/main/EVALUATION-LICENSE.txt).

## Report a problem

- Plugin, CLI, or walkthrough issues: open an issue on [`confighubai/confighub-mini-plugin`](https://github.com/confighubai/confighub-mini-plugin/issues).
- Local server (`cub server local up`) issues: open an issue on [`confighub/cub-server`](https://github.com/confighub/cub-server/issues).
