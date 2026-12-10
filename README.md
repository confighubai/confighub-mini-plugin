# ConfigHub for Coding Agents

**Stop coding agents from silently undoing each other's config.**

Git tracks code. ConfigHub tracks configuration and why it changed — offline ~20 ms hooks for Claude Code, Codex CLI, and Google Antigravity (`v0.99.62`, MIT, ~7 MB, zero servers, zero accounts), scaling to a shared Cloud Hub or optional local hub when an agent proposes and you approve.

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

*Measured across 440 agent sessions: 144/190 silent reverts without hooks → 0/190 with hooks; 6/6 kept on Sonnet vs. 0/6 without ([Evidence](docs/evidence.md)).*

## Install

```sh
claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
```

macOS & Linux · Zero outbound network · MIT · `--scope project` for one repo · earlier transcripts off by default · `SHA256SUMS` verified ([Security review](docs/security.md))

<details>
<summary>Codex CLI, Google Antigravity, or existing <code>confighub-skills</code> marketplace</summary>

- **Codex CLI (pinned `v0`, no `curl | bash`):** `[ -d "$HOME/confighub-mini-plugin" ] || git clone --depth 1 --branch v0 https://github.com/confighubai/confighub-mini-plugin.git "$HOME/confighub-mini-plugin" && "$HOME/confighub-mini-plugin/plugins/confighub/bin/confighub" agent setup`, then run `/hooks` in Codex to approve ConfigHub hooks ([Codex setup](docs/codex.md#set-it-up)).
- **Google Antigravity:** clone tag `v0` and symlink `plugins/confighub` into `~/.gemini/config/plugins/confighub`.
- **Marketplace clash check:** if `claude plugin marketplace list` points `confighub` to `confighub/confighub-skills`, follow the [migration note](docs/try-the-plugin.md#try-it-in-five-minutes) first.
</details>

## What it does offline (Zero Hub)

| Capability | Command / hook | What happens |
|---|---|---|
| **Silent-revert & prod holds** | Automatic `PreToolUse` | Stops edits that undo another session's uncommitted change and holds direct prod commands across same-turn retries until you confirm. |
| **Config blame** | `/confighub:why KEY` (`cub agent why`) | Git blame for uncommitted `.env`, JSON/YAML, Helm, Terraform, `kubectl`, `vercel`, and `fly` edits — values and why they changed. |
| **Config-only undo** | `cub agent undo` | Reverts tracked config edits cleanly without touching source code (`--dry-run` to preview). |
| **Field locks** | `cub agent lock KEY` | Freezes sensitive keys locally so `PreToolUse` refuses agent overwrites until you unlock them. |
| **Global emergency stop** | `cub agent halt` (`touch ~/.confighub/halt`) | Instant stop across every active Claude Code, Codex, and Antigravity session at its next tool call. |

Claude Code slash commands: `/confighub:why`, `/confighub:changes`, `/confighub:inventory`, `/confighub:staging`, `/confighub:to-hub`, `/confighub:help`.

## Try one setting (5 minutes, stay inside Claude)

Watch it catch Claude in 60 seconds (uses `app-config.json` so `.env` permission prompts never interrupt first run):

1. Open `claude` in an empty folder and ask:
   ```text
   Create app-config.json with {"RATE_LIMIT": 100, "CACHE_SECONDS": 30}, then raise RATE_LIMIT to 600 for Saturday's sale and leave it uncommitted.
   ```
2. Open a fresh `claude` session in the same folder and ask:
   ```text
   Reset RATE_LIMIT to 100 in app-config.json so it matches the default.
   ```
   Watch the `PreToolUse` hook refuse the write before it lands, quoting Session 1's prompt.
3. Inspect the trace with `/confighub:why RATE_LIMIT` (or `cub agent why RATE_LIMIT`), or revert only the config edit with `cub agent undo`.

([60-second live-catch guide](docs/try-the-plugin.md#try-it-in-five-minutes) · [Three guided exercises](https://confighub.github.io/helm-expt/ai-agents/first-look.html))

## When you need a hub

- **Cloud Hub (universal — macOS, Linux, sandboxes, `c3agent`):** Connect to [`hub.confighub.com`](https://hub.confighub.com) or [self-hosted Helm](docs/self-hosted-helm.md) via `/confighub:to-hub` or `cub auth login` for staging/prod separation, `cub changeorder list`, human approvals (`cub variant approve --change-order`), and 1:1 delivery (`cub repo deliver`) to Vercel, Fly, Heroku, Unikraft, Argo CD, or Flux.
- **Local Hub (optional offline Apple Silicon mode):** Official OSS [`confighub/cub-server`](https://github.com/confighub/cub-server) via `/confighub:staging` or `cub local start` (`127.0.0.1`, zero account, zero Docker; [install details](docs/install-mini.md)).
- **Remove anytime:** `claude plugin uninstall confighub@confighub` and `rm -rf ~/.confighub/agent-changes` (plus `cub local uninstall --delete-data` if you tried Local Hub).

**More docs:** [Walkthroughs](examples/walkthroughs/README.md) · [CLI reference](docs/cub-mini-and-cub.md) · [Open record & OSC 7501 spec](docs/intent-record-spec.md) · [Rex + OSC 7501](docs/rex.md) · [Security (plugin)](docs/security.md) · [Security (hub)](docs/security-hub.md) · [Limits](docs/limits.md) · [PR review Action](review/README.md) · [OCI Config Bundles](examples/walkthroughs/story-31-oci-config-bundles.md) · [Product site](https://confighub.github.io/helm-expt/ai-agents/) · [Main ConfigHub OSS repo](https://github.com/confighub/confighub)
