# The ConfigHub plugin, for Claude Code, Codex CLI & Google Antigravity

The plugin keeps a record of what an AI agent changes in your configuration, and why—starting in **Zero Hub** mode (offline, no server, no account), stepping up to a **Local Hub** on your laptop when you want previews and production approvals, and graduating to a **Cloud Hub** (`confighub.com` or self-hosted Helm) when your team joins. When an agent opens a file that earlier sessions changed, the plugin tells it what changed and why before it makes changes of its own.

## What it records (Zero Hub)

- **Values the agent changes** in Kubernetes files, Helm values, Kustomize, Compose, GitHub Actions workflows, settings files, Terraform variables and agent configuration.
- **Commands the agent runs** with `kubectl`, `helm`, `argocd`, `flux`, `terraform` or `cub`: where each one went, whether it changed something, and the values it set, such as `--replicas=5` or `helm --set`.
- **What the agent said** at the end of each turn.
- **What the agent said about each value it changed**: what it chose and what it set aside, in its own words, kept with that change. It is read from the session; the agent is asked nothing.

It never keeps a command's output, a copy of a file, or anything that looks like a password, key or token. The record is kept in `~/.confighub/agent-changes`, outside your repository. Nothing in the repository changes unless you turn that on.

## Slash commands in Claude Code, Codex & Antigravity

9 focused `/cub:*` slash commands cover every stage (**Zero Hub → Cloud Hub**, plus optional offline **Local Hub**):

- `/cub:help` prints a 1-screen, repo-aware menu of what ConfigHub can do in the current folder across Zero Hub, Cloud Hub, and optional Local Hub.
- `/cub:story [3-agents|cold-handoff|rds-lock|prod-hold|1..36] [--from-repo .]` runs an interactive AI-led ConfigHub story in an isolated `/tmp` Space (synthetic sample app by default, or secret-free rehearsal copy of your own repo with `--from-repo .`).
- `/cub:why replicas` shows every recorded change to one value, and why. From a terminal, `cub agent why NAME --vercel production` also reads a linked Vercel project's setting and compares local env files.
- `/cub:lock KEY --reason WHY` freezes a sensitive setting with a pre-write hold (`cub agent lock --list` / `--unlock KEY`).
- `/cub:card` prints the live `● ConfigHub ON` Space status card, active locks, and connected stack bindings.
- `/cub:changes` shows what agents changed in recent sessions, and why.
- `/cub:inventory` maps Kustomize overlays, Helm releases, and Argo CD / Flux apps offline with zero cluster calls.
- `/cub:staging` (**Zero → Hub**) attaches staging and approval-gated production copies (`cub agent preview --staging` / `--production` previews without modifying repo files).
- `/cub:to-hub` (**Zero → Cloud Hub**) graduates local Space decisions, `AppConfig/*`, and field locks via `cub agent push --cloud` (or optional Apple Silicon Local Hub via `cub server local up`).

## Terminal commands (`cub agent` + `cub bundle` preview)

On the CLI, **`cub agent`** is the single primary Agents Tier noun added on top of classic `cub` (plus `cub bundle` as a narrow K8s 1.36+ Image Volumes preview; legacy prefixes `cub env`, `cub repo`, `cub local`, and `cub mini` remain quiet backwards-compatible aliases):

- **`cub agent`** (*Zero Hub → Cloud Hub*): `story`, `claude|codex|agy [--in nono|daytona:SB|coder:WS] [--with STACK]`, `connect`, `starter`, `sandbox`, `why`, `lock`, `changes [--export-md diff.md]`, `undo [--dry-run]`, `card`, `share` / `join` (memory-only `--proxy` staging handoffs, zero `.env` on disk), `preview`, `push [--cloud|--local]`, `halt` / `resume`, `require-approval`, `setup`, `test`.
- **`cub bundle`** (*Zero Hub preview*): `init`, `validate`, `build`, `inspect`, `podspec` for structured YAML and deterministic OCI Config Bundles (Kubernetes 1.36+ `volumes[].image`, past etcd's 1 MiB `ConfigMap` cap).
- **Classic `cub` (`space`, `unit`, `variant`, `changeorder`, `release`, `audit`, `secret`, `server local`, `auth`)**: Cloud Hub team Spaces, `cub variant approve --change-order BASE/ORDER`, `cub secret list` (`confighub/cub-secret`), and optional Apple Silicon offline Local Hub (`cub server local up`).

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
