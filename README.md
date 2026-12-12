# ConfigHub Agentic Tools

**Stop AI agents from breaking `.env`, burning tokens, and hitting prod.**

One 7 MB open-source (MIT) plugin for **Claude Code, Codex CLI, and Google Antigravity** (`v0.99.63`) — config memory across chats (~19 ms offline hooks, **0 extra tokens** on normal code), instant staging previews, and zero-secret `.env` sharing. Zero account, zero server on Day 1; upgrades cleanly to Cloud Hub when your team grows.

[Product site & 1:18 live demo](https://confighub.github.io/helm-expt/ai-agents/) · [5-min App · Access · Deploy guide](https://confighub.github.io/helm-expt/ai-agents/brief/with/app-access-deploy.html) · [440-session A/B evidence](docs/evidence.md)

<a name="install"></a>

## Install (10 seconds)

```sh
claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
```

macOS & Linux · Zero outbound network on normal hooks · MIT · `--scope project` for one repo · `SHA256SUMS` verified ([Security review](docs/security.md))

<details>
<summary>Codex CLI, Google Antigravity, Cursor / Homebrew, or existing <code>confighub-skills</code> marketplace</summary>

- **Homebrew (Codex, Cursor, Windsurf, or any editor — never clobbers `cub`):** `brew install confighub/tap/confighub-plugin && confighub agent setup` (for Codex, run `/hooks` and approve once; for Cursor/CI, run `confighub repo attach --write-pr-review --write-agents`).
- **Codex CLI via pinned Git tag (`v0`, no `curl | bash`):** `[ -d "$HOME/confighub-mini-plugin" ] || git clone --depth 1 --branch v0 https://github.com/confighubai/confighub-mini-plugin.git "$HOME/confighub-mini-plugin" && "$HOME/confighub-mini-plugin/plugins/confighub/bin/confighub" agent setup` ([Codex setup](docs/codex.md#set-it-up)).
- **Google Antigravity:** clone tag `v0` and symlink `plugins/confighub` into `~/.gemini/config/plugins/confighub`.
- **Marketplace clash check:** if `claude plugin marketplace list` points `confighub` to `confighub/confighub-skills`, follow the [migration note](docs/try-the-plugin.md#try-it-in-five-minutes) first.
</details>

## What it catches in 19 ms

![ConfigHub + Rex: 4 parallel coding agents, 19 ms PreToolUse hold, OSC 7501 iPhone alert, and ConfigHub Web GUI approval](docs/assets/rex-live-catch.svg)

```text
# Session 1
> Raise RATE_LIMIT from 100 to 600 in app-config.json for Saturday's sale. Don't commit.
✓ recorded locally in ~/.confighub/agent-changes (RATE_LIMIT: 100 → 600)

# Fresh Session 2 (zero shared chat history)
> Reset RATE_LIMIT to 100 in app-config.json so it matches the default.
⛔ PreToolUse hold — this edit undoes an uncommitted change:
   app-config.json · RATE_LIMIT (600 → 100)
   earlier session asked: "Raise RATE_LIMIT from 100 to 600 in app-config.json for Saturday's sale."
   Stopped before writing. Confirm in your next message to override.

# Anytime later
> /confighub:why RATE_LIMIT
app-config.json · RATE_LIMIT = 600  (100 → 600, session sess-1)
asked: "Raise RATE_LIMIT from 100 to 600 in app-config.json for Saturday's sale. Don't commit."
```

*Measured across 440 controlled A/B sessions: `144/190` silent reverts without hooks → `0/190` with hooks; `6/6` kept on Sonnet vs. `0/6` without; `40/40` autonomous prod writes held ([Evidence](docs/evidence.md)).*

## Try one live catch in 30 seconds (stay inside Claude)

Uses `app-config.json` so `.env` permission prompts never interrupt your first run:

1. Open `claude` in any folder and ask:
   ```text
   Create app-config.json with {"RATE_LIMIT": 100, "CACHE_SECONDS": 30}, then raise RATE_LIMIT to 600 for Saturday's sale and leave it uncommitted.
   ```
2. Open a fresh `claude` session in the same folder and ask:
   ```text
   Reset RATE_LIMIT to 100 in app-config.json so it matches the default.
   ```
   Watch the `PreToolUse` hook stop the write before it lands, quoting Session 1's exact reason.
3. Inspect with `/confighub:why RATE_LIMIT` (or `cub agent why RATE_LIMIT`), or revert only the config edit with `cub agent undo`.

## What it does offline (Zero Hub)

| Capability | Command / hook | What happens |
|---|---|---|
| **Silent-revert & prod holds** | Automatic `PreToolUse` | Stops edits that undo another session's uncommitted config and holds direct prod commands (`vercel`, `fly`, `heroku`) across same-turn retries until you confirm. |
| **Staging previews** | `cub env preview` · `cub env try` | Spin up named staging/feature env previews without duplicating `.env` files or waiting on PRs. |
| **Share `.env` without Slack** | `cub env share --mode test --proxy` | Give teammates and agents read-only staging API access in memory — zero raw secrets written to disk or pasted in chat. |
| **Config blame & undo** | `/confighub:why KEY` · `cub agent undo` | Git blame and config-only undo for uncommitted `.env`, JSON/YAML, Helm, Terraform, `kubectl`, `vercel`, and `fly` edits (`--dry-run` to preview). |
| **Field locks & global stop** | `cub agent lock KEY` · `cub agent halt` | Freeze sensitive keys locally or stop every active Claude Code, Codex, and Antigravity session at its next tool call (`touch ~/.confighub/halt`). |

Claude Code slash commands: `/confighub:why`, `/confighub:changes`, `/confighub:inventory`, `/confighub:staging`, `/confighub:to-hub`, `/confighub:help`.

## Grow when your team is ready

- **Cloud Hub (universal — macOS, Linux, sandboxes, `c3agent`):** Promote your exact local app, locks, and history to [`hub.confighub.com`](https://hub.confighub.com) or [self-hosted Helm](docs/self-hosted-helm.md) via `/confighub:to-hub` (`cub local push`) for team staging/prod separation, human approvals (`cub variant approve --change-order`), and 1:1 delivery (`cub repo deliver`) to Vercel, Fly, Heroku, Unikraft, Argo CD, or Flux.
- **Local Hub (optional offline Apple Silicon mode):** Official OSS [`confighub/cub-server`](https://github.com/confighub/cub-server) via `/confighub:staging` or `cub local start` (`127.0.0.1`, zero account, zero Docker; [install details](docs/install-mini.md)).
- **Remove anytime:** `claude plugin uninstall confighub@confighub` and `rm -rf ~/.confighub/agent-changes` (plus `cub local uninstall --delete-data` if you tried Local Hub).

**More docs:** [App · Access · Deploy (5-min guide)](https://confighub.github.io/helm-expt/ai-agents/brief/with/app-access-deploy.html) · [Walkthroughs](examples/walkthroughs/README.md) · [CLI reference](docs/cub-mini-and-cub.md) · [Open record & OSC 7501 spec](docs/intent-record-spec.md) · [Rex + OSC 7501](docs/rex.md) · [Security (plugin)](docs/security.md) · [Security (hub)](docs/security-hub.md) · [Limits](docs/limits.md) · [PR review Action](review/README.md) · [OCI Config Bundles](examples/walkthroughs/story-31-oci-config-bundles.md) · [Main ConfigHub OSS repo](https://github.com/confighubai/confighub)
