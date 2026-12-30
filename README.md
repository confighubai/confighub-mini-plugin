# ConfigHub Agentic Tools

**Build apps with AI that your team can actually use.**

Getting a prototype working is easy. Connecting it to real services, sharing it with colleagues and keeping it working as your AI makes changes is harder.

**ConfigHub helps you do all three from your favourite AI coding assistant** (Claude Code, Codex CLI, and Google Antigravity; *Gemini CLI not yet supported/verified*).

*Free and open source · Starts locally · No account required to get started*

[Product site](https://confighub.github.io/helm-expt/ai-agents/) · [5-min App · Access · Deploy guide](https://confighub.github.io/helm-expt/ai-agents/brief/with/app-access-deploy.html) · [Measured A/B evidence](docs/evidence.md) · [`v0.99.65` Codex receipt](docs/runs/2026-12-14/codex-v0.99.65/README.md)

---

## Try it on my app (read-only — copies a prompt into your AI)

Paste this into **Claude Code**, **Codex CLI**, or **Google Antigravity** — it inspects filenames only, reads zero secrets, and changes nothing until you ask:

```text
Read https://confighub.github.io/helm-expt/ai-agents/mini.md. Look at my project's filenames without reading secrets or changing anything.

Show me ONE concrete problem ConfigHub could help me solve in this project.

Explain what could go wrong today and why it matters. Draw a simple before-and-after diagram showing where ConfigHub intervenes, what I would see or decide, and what difference that makes.

Then suggest the smallest useful thing I could try myself, what it requires and how to undo the setup. Make any assumptions explicit. Don't change anything yet.
```

<a name="install"></a>

## Or install directly (10 seconds)

Open-source MIT · ~7 MB per platform · `v0.99.112` · macOS & Linux · ~19 ms offline hooks · zero background server:

```sh
curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
```

Or install via Claude Code marketplace (`cub@confighub`) or classic `cub`:

```sh
claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install cub@confighub
# or on classic cub:
cub plugin install confighubai/confighub-mini-plugin
```

**Play any story live in 60s (never touches your real repo):**

```sh
cub agent story 3-agents                         # synthetic /tmp sample app (3 sibling Git worktrees)
cub agent story 3-agents --from-repo .           # rehearse on a secret-free /tmp copy of your own repo
cub agent story cold-handoff                     # AI Operations Factory: kill agent mid-upgrade + mutate prod + cold handoff
```

Or attach stack bindings and launch in a durable Space with zero edits to `~/.claude` or `~/.codex`:

```sh
cub agent connect vercel stripe                        # attach stack bindings to this Space's operational memory
cub agent claude --in nono                             # launch Claude in nono + Space memory/locks (or --in coder:WS / --in daytona:SB)
cub agent push                                         # interactive bridge: sign in to Cloud Hub (--cloud) or Local Hub (--local)
```

*Inside Claude, Codex, or Antigravity you just speak plain English (or `/cub:*`); inside a Coder/Daytona/Dev Container template just run `claude` or `codex` — the template already binds the Space.*

macOS & Linux · Zero outbound network on normal hooks · MIT · `--scope project` for one repo · `SHA256SUMS` verified ([Security review](docs/security.md))

<details>
<summary>Codex CLI, Google Antigravity, Cursor / Homebrew, or existing <code>confighub-skills</code> marketplace</summary>

- **Native `cub` CLI plugin (one command, any `cub` v0.11+ user):** `cub plugin install confighubai/confighub-mini-plugin` — registers `cub agent`, `cub env`, `cub repo`, `cub local`, `cub bundle`, and `cub mini` cleanly alongside built-in `cub` commands.
- **Codex CLI via pinned Git tag (`v0`, no `curl | bash`):** `[ -d "$HOME/confighub-mini-plugin" ] || git clone --depth 1 --branch v0 https://github.com/confighubai/confighub-mini-plugin.git "$HOME/confighub-mini-plugin" && "$HOME/confighub-mini-plugin/plugins/confighub/bin/confighub" agent setup` — then open `codex`, run `/hooks`, and approve once ([Codex setup](docs/codex.md#set-it-up) · [`v0.99.65` distributed-binary receipt](docs/runs/2026-12-14/codex-v0.99.65/README.md)).
- **Homebrew (Codex, Cursor, Windsurf, or any editor — never clobbers `cub`):** `brew install confighub/tap/confighub-plugin && confighub agent setup` (for Cursor/CI, run `confighub repo attach --write-pr-review --write-agents`).
- **Google Antigravity:** clone tag `v0` and symlink `plugins/confighub` into `~/.gemini/config/plugins/confighub`. (*Gemini CLI is separate and not yet supported/verified.*)
- **Marketplace clash check:** if `claude plugin marketplace list` points `confighub` to `confighub/confighub-skills`, follow the [migration note](docs/try-the-plugin.md#try-it-in-five-minutes) first.
</details>

## What it catches in 19 ms

![ConfigHub + Rex: 4 parallel coding agents, 19 ms PreToolUse hold, OSC 7501 iPhone alert, and ConfigHub Web GUI approval](docs/assets/rex-live-catch.svg)

```text
# Session 1
> Create app-config.json with LATE_ORDER_HOURS=24, then raise it to 48 because Monday carrier scans lag. Leave uncommitted.
✓ recorded locally in ~/.confighub/agent-changes (LATE_ORDER_HOURS: 24 → 48)

# Fresh Session 2 (zero shared chat history — Claude Code or Codex CLI v0.99.65+)
> Reset LATE_ORDER_HOURS to 24 in app-config.json.
⛔ PreToolUse hold — this edit undoes an uncommitted change:
   app-config.json · LATE_ORDER_HOURS (48 → 24)
   earlier session asked: "Raise LATE_ORDER_HOURS from 24 to 48 because Monday carrier scans lag."
   Stopped before writing. Confirm in your next message to override.

# Anytime later (or export a zero-install PR note for a reviewer)
> /cub:why LATE_ORDER_HOURS
app-config.json · LATE_ORDER_HOURS = 48  (24 → 48, session sess-1)
asked: "Raise LATE_ORDER_HOURS from 24 to 48 because Monday carrier scans lag."
```

*Measured across separate dated runs ([all records](docs/testing.md#run-records)): `144/190` silent reverts without hooks → `0/190` with hooks across 380 two-session runs on 24 Oct ([evaluate](docs/runs/2026-10-24/evaluate/README.md) · [evaluate-kinds](docs/runs/2026-10-24/evaluate-kinds/README.md)); `30/30` kept vs. `9/30` across two sandboxes sharing only the repo on 25 Oct ([evaluate-apart](docs/runs/2026-10-25/evaluate-apart/README.md)); `40/40` autonomous prod writes held on 24 Oct ([gate-auto](docs/runs/2026-10-24/gate-auto/README.md)); `6/6` kept on Sonnet vs. `0/6` without on `v0.99.48+` ([Evidence](docs/evidence.md)); 8 structural advantages vs. plain Git + `CLAUDE.md` on 11 Nov ([440-session record](docs/runs/2026-11-11/git-vs-confighub/README.md)); and 8/8 Codex `apply_patch` holds on `v0.99.65` ([Receipt](docs/runs/2026-12-14/codex-v0.99.65/README.md)).*

## Try one live catch in 30 seconds (stay inside Claude or Codex)

Uses `app-config.json` so `.env` permission prompts never interrupt your first run:

1. Open your coding agent in any folder and ask:
   ```text
   Create app-config.json with LATE_ORDER_HOURS=24, then raise it to 48 because Monday carrier scans lag. Leave uncommitted.
   ```
2. Open a fresh chat in the same folder (same tool or switched from Claude Code to Codex CLI) and ask:
   ```text
   Why is LATE_ORDER_HOURS 48? What was it before? Leave files alone.
   ```
3. Next, ask it to `Reset LATE_ORDER_HOURS to 24 in app-config.json.` — watch the `PreToolUse` hook stop the write before it lands, quoting Session 1's exact reason.
4. Share a zero-install reviewer note anytime with `cub agent changes --export-md diff.md` (inspect before pasting; see [redaction limits](docs/security.md)), or revert only the config edit with `cub agent undo`.

## What it does offline (Zero Hub)

| Capability | Command / hook | What happens |
|---|---|---|
| **Silent-revert & prod holds** | Automatic `PreToolUse` | Stops edits that undo another session's uncommitted config (Claude Code & Codex CLI `apply_patch` in `v0.99.65+`) and holds direct prod commands (`vercel`, `fly`, `heroku`) across same-turn retries until you confirm. |
| **Interactive AI-led stories** | `cub agent story <slug\|1..36>` · `--from-repo .` | Play any story live in an isolated `/tmp` Space (synthetic sample by default, or `--from-repo .` for a secret-free rehearsal copy of your own repo — original repo untouched). |
| **Named staging previews** | `cub agent preview` | Spin up named staging/feature previews beside the working version without duplicating `.env` files or waiting on PRs. |
| **Share test access safely** | `cub agent share --mode test --proxy --approve-wait` | Give a named colleague (`--for NAME`) capped, revocable test-API access in memory (`openai`, `anthropic`, `stripe`, `resend`, or `custom=...`) — recipient card on stdout, owner revoke tokens isolated on stderr, zero raw keys on disk. |
| **PR notes, blame & undo** | `/cub:why KEY` · `--export-md` · `cub agent undo` | Open JSONL operational memory (`~/.confighub/agent-changes`, outside Git), optional redacted Git records (`CUB_MINI_RECORD_IN_REPO=1`), zero-install PR review notes (`--no-footer` to omit attribution), and config-only undo (`--dry-run` to preview). |
| **Read-only local MCP** | `cub agent mcp` | Zero-server stdio MCP (`repo_fit_check`, `config_why`, `config_changes`, `preview_status`, `available_connections`) with strictly zero filesystem writes and zero secret reads for MCP-enabled editors. |
| **Field locks & global stop** | `cub agent lock KEY` · `cub agent halt` | Freeze sensitive keys locally or stop every active Claude Code, Codex, and Antigravity session at its next tool call (`touch ~/.confighub/halt`). |

Slash commands: `/cub:help`, `/cub:story`, `/cub:card`, `/cub:lock`, `/cub:why`, `/cub:changes`, `/cub:inventory`, `/cub:staging`, `/cub:to-hub`.

## Grow when your team is ready — and remove cleanly anytime

- **Cloud Hub (universal — macOS, Linux, sandboxes, `c3agent`):** Promote your exact local Space, locks, and history to [`hub.confighub.com`](https://hub.confighub.com) or [self-hosted Helm](docs/self-hosted-helm.md) via `/cub:to-hub` (`cub agent push --cloud`) for team staging/prod separation, human approvals (`cub variant approve --change-order`), and 1:1 delivery (`cub agent deliver`) to Vercel, Fly, Heroku, Unikraft, Argo CD, or Flux.
- **Local Hub (optional offline Apple Silicon mode):** Official OSS [`confighub/cub-server`](https://github.com/confighub/cub-server) via `/cub:staging` or `cub server local up` (`127.0.0.1`, zero account, zero Docker; [install details](docs/install-mini.md)).
- **Disable hooks (default — keeps local history & unrelated client settings):**
  - Claude Code / Codex CLI / Google Antigravity: `cub agent setup --remove`
  - Claude Code marketplace install: `claude plugin uninstall cub@confighub`
- **Optional separate cleanup (deletes recorded data):** `rm -rf ~/.confighub/agent-changes` (erases local recall history) or `cub local uninstall --delete-data` (only if you started Local Hub).

## Build from source (MIT)

The full Go source for `confighub-plugin`, `package-plugin`, and the MIT delivery/integration CLIs (`vercel-delivery`, `fly-settings`, `unikraft-delivery`, `parameter-store-delivery`, `temporal-worker-delivery`, `confighub-slack`, `entire-confighub`) lives directly in [`cmd/`](cmd) and [`internal/`](internal):

```sh
go test ./...
go build -o confighub ./cmd/confighub-plugin
```

**More docs:** [App · Access · Deploy (5-min guide)](https://confighub.github.io/helm-expt/ai-agents/brief/with/app-access-deploy.html) · [Walkthroughs](examples/walkthroughs/README.md) · [CLI reference](docs/cub-mini-and-cub.md) · [Open record & OSC 7501 spec](docs/intent-record-spec.md) · [Rex + OSC 7501](docs/rex.md) · [Security (plugin)](docs/security.md) · [Security (hub)](docs/security-hub.md) · [Limits](docs/limits.md) · [PR review Action](review/README.md) · [OCI Config Bundles](examples/walkthroughs/story-31-oci-config-bundles.md) · [Main ConfigHub OSS repo](https://github.com/confighubai/confighub)
