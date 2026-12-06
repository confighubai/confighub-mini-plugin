# The ConfigHub plugin, for Claude Code, Codex CLI & Google Antigravity

The plugin keeps a record of what an AI agent changes in your configuration, and why—starting in **Zero Hub** mode (offline, no server, no account), stepping up to a **Local Hub** on your laptop when you want previews and production approvals, and graduating to a **Cloud Hub** (`confighub.com` or self-hosted Helm) when your team joins. When an agent opens a file that earlier sessions changed, the plugin tells it what changed and why before it makes changes of its own.

## What it records (Zero Hub)

- **Values the agent changes** in Kubernetes files, Helm values, Kustomize, Compose, GitHub Actions workflows, settings files, Terraform variables and agent configuration.
- **Commands the agent runs** with `kubectl`, `helm`, `argocd`, `flux`, `terraform` or `cub`: where each one went, whether it changed something, and the values it set, such as `--replicas=5` or `helm --set`.
- **What the agent said** at the end of each turn.
- **What the agent said about each value it changed**: what it chose and what it set aside, in its own words, kept with that change. It is read from the session; the agent is asked nothing.

It never keeps a command's output, a copy of a file, or anything that looks like a password, key or token. The record is kept in `~/.confighub/agent-changes`, outside your repository. Nothing in the repository changes unless you turn that on.

## Slash commands in Claude Code

In a Claude Code session, 6 focused slash commands cover every stage (**Zero Hub → Local Hub → Cloud Hub**):

- `/confighub:help` prints a 1-screen, repo-aware menu of what ConfigHub can do in the current folder across Zero Hub, Local Hub, and Cloud Hub (change memory, previews, staging/prod gates, memory-only env sharing, redacted diff/starter exports, and OCI Config Bundles).
- `/confighub:why replicas` shows every recorded change to one value, and why. From a terminal, `cub agent why NAME --vercel production` also reads a linked Vercel project's setting and compares local env files (requires an installed, signed-in Vercel CLI).
- `/confighub:changes` shows what the agent changed in its latest session, and why.
- `/confighub:inventory` shows what the repository deploys: each Kustomize overlay, Helm release and Argo CD Application, and what deploys it; the values that differ between environments; and the values agents changed. It reads only the repository's files.
- `/confighub:staging` (**Zero → Local Hub**), typed in an app's folder, gives the app a staging and a production copy of its settings in a Local Hub on this machine: staging takes your agent's changes at once, production only what you approve. The first time, it fetches the Local Hub and starts it automatically. Your agent's next sessions in the folder get a key of their own that can only propose changes to production. What the plugin recorded for the folder goes into the hub in the same step. An app already on Vercel or Fly needs no settings file: in a folder linked with `vercel link`, or holding its `fly.toml`, production starts from the settings the project or app holds there (read-only), and approving a production change puts it live there. For an app on your machine, ask your agent to run the app with staging's settings, or run `cub env preview --staging` (`cub env preview --production` runs it with what you approved) without modifying your files.
- `/confighub:to-hub` (**Zero/Local → Cloud Hub**) copies what agents changed here, and why, into the ConfigHub your `cub` is signed in to: your organization's Cloud Hub, or your own. It names the hub and lists what it would write; `/confighub:to-hub --yes` writes it. With no hub at all, `--yes` first starts a Local Hub on this machine, as `/confighub:staging` does.

## Terminal commands (canonical `cub <noun> <verb>` groups)

Every workflow is available in your terminal under these `cub` command groups (*`cub mini ...` remains a silent compatibility alias for plugin commands*):

- **`cub env`** (*Zero Hub + Hub preview*): `cub env share` / `cub env join` (in-memory staging env sharing with zero `.env` on disk), `cub env exec --mode test --connections .confighub/connections.yaml --capture -- CMD` and `eval "$(cub env shell --capture-on-exit)"` (resolves `env://`, `1password://`, or `vault://` test secrets into child memory only, blocks `sk_live_*` / `prod` refs before boot, and captures non-secret diffs into `cub changeorder list`), `cub env preview`, `cub env try`.
- **`cub bundle`** (*Zero Hub*): `init`, `validate`, `build`, `inspect`, `podspec` for New 12-Factor structured YAML and deterministic OCI Config Bundles (Kubernetes 1.36+ `volumes[].image`, past etcd's 1 MiB `ConfigMap` cap).
- **`cub agent`** (*Zero Hub + Hub keys*): `cub agent why KEY`, `cub agent changes [--export-md diff.md | --export-html diff.html]`, `cub agent lock KEY --reason WHY` (`--unlock KEY`, `--list`), `cub agent undo [--dry-run]`, `cub agent card`, `cub agent halt`, `cub agent permissions` (audit/narrow Claude Code allowlists), `cub agent checks [off|log|warn|repeats|ask]` (MCP call watch level), `cub agent require-approval`, `cub agent reach`, `cub agent revoke`, `cub agent auth --server URL` (*Provisional*), `cub agent setup`.
- **`cub repo`** (*Zero → Local/Cloud*): `inventory`, `review`, `adopt`, `deliver`, `rollback`, `upload`, `set`, `status`, `drift`, `upgrade`, `starter` (propose/apply shared starters), `starter-export --out starter.yaml`, `deploy-from-hub`, `back-to-git`.
- **`cub secret`** (*Local / Cloud Hub*): Official [`confighub/cub-secret`](https://github.com/confighub/cub-secret) ESO/CSI secret references (zero plaintext in ConfigHub Core), plus legacy local-dev `set`, `list`, `files`, `pull`, `pull-key` in an isolated owner-only Space.
- **`cub changeorder` / `cub variant approve`** (*Local / Cloud Hub*): `cub changeorder list`, `cub changeorder get ORDER`, `cub variant approve --change-order BASE/ORDER [--note WHY]`, `cub variant approve --change-order BASE/ORDER --reject --note WHY`.
- **`cub local`** (*Local ↔ Cloud*): `start`, `stop`, `status`, `open`, `uninstall [--delete-data]`, `shim`, `connect`, `offer`, `copy`, `to-hub` (Local Hub comes from official `confighub/cub-server` on Apple Silicon Macs; Linux/Intel Mac use Cloud Hub or a local `kind` cluster).

## Asking for an app with ConfigHub

Ask for an app "using ConfigHub", or ask the agent to attach ConfigHub to the app you have. The plugin's skill tells the agent what to run. It writes the app and its settings file, starts a Local Hub on your machine if none answers (no account, no sign-in), and makes three copies of the settings with `cub repo adopt`: a base, a staging copy that takes changes at once, and a live copy, your production, which changes only when you run the `cub variant approve --change-order` command it prints. If you keep `.env.staging` or `.env.production`, each becomes that copy's own values from the start. With `cub agent require-approval --agent`, the agent gets a key that can propose and cannot approve.

For a local Node app that reads a setting from `.env`, ask your agent to try a change and keep the preview for tomorrow. It offers to attach the app to a Local Hub. Say yes, then reopen the app as directed. Ask for your preview there. You can come back for the same address in a fresh session while it's running.

## Settings

Each setting is off unless you turn it on, in Claude Code's settings file under `env`:

| Setting | What it adds |
|---|---|
| `CUB_MINI_ASK_REASONS=1` | The agent gives a reason for each value it changes, in its answer to you. |
| `CUB_MINI_PULL_REQUEST=1` | The record and its reasons are added to each pull request the agent opens with `gh`. |
| `CUB_MINI_RECORD_IN_REPO=1` | The record is added to each commit the agent makes, so anyone with a checkout can read it. |
| `CUB_MINI_OTEL=1` | Each changed value, each command that changed something, and each reason are sent to your OpenTelemetry collector at the end of each turn, as log events tagged with Claude Code's `session.id`. Set `CUB_MINI_OTEL_ENDPOINT` to the collector's OTLP/HTTP address, such as `http://localhost:4318`. |
| `CUB_MINI_KEEP_IN_HUB=1` | Each change is also kept in your Local Hub, so that it survives a vendor's next version. Requires the Local Hub to be installed. |

## In Codex

For the tested Codex CLI 0.163, configure the hooks explicitly. From a copy of this plugin (the one Claude Code installed, or a clone of its repository), run:

```sh
cub agent setup
```
*(Or run `bin/confighub agent setup` directly from the plugin checkout before adding `cub` to `PATH`.)*

This copies the program into `~/.codex/confighub` and adds the plugin's hooks to `~/.codex/hooks.json`, next to any hooks you already have. Then open Codex and type `/hooks` to review them. Run setup again after upgrading; changed hook definitions need a fresh review.

To read the record, run `cub agent changes` (or `~/.codex/confighub/bin/confighub agent changes`). To see what setup would do without doing it, add `--dry-run`. To remove it, run `--remove`.

In Codex, completed MCP calls are also recorded after setup. At `ask`, changing MCP calls and supported shell-file undos are refused with an explanation: the hook cannot request an approval prompt there. A refused undo is refused again on retry. Codex `apply_patch` edits are recorded afterwards but are not held before an undo; failed MCP calls can be missing because Codex 0.163 emits no completion callback for them. Read Codex's session transcript for those attempts. This is not approval in the coding-agent chat.

## What is in it

The plugin contains one program for each of macOS and Linux, on Intel and ARM, and `bin/confighub`, which runs the right one for your machine. In Zero Hub mode it has no server and no database, and needs no account.
