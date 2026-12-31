# For a security review: what the Claude plugin does on a computer

This page is for a platform or security team deciding whether people may install the ConfigHub plugin for Claude Code on work computers. It says what the plugin reads, what it writes, what it sends and to where, what it can change in an agent's behavior, and how to turn each part off. For the ConfigHub hub server itself (Local Hub via `confighub/cub-server` or self-hosted in your cluster), see [For a security review: the ConfigHub hub](security-hub.md). Each setting below is an environment variable. To set one for every session, put it in the `env` block of Claude Code's `settings.json`, for example `{ "env": { "CUB_MINI_RECORD": "0" } }`.

If you want to see what the plugin's program does before anyone installs it, [run the inventory without installing the plugin](inventory.md#without-installing-the-plugin). That is one program, checked against its published checksum, run on one of your repositories with no hooks and nothing installed.

## Evaluator quick summary (forward this section to Security)

- **Cost, source & license:** The plugin (`confighubai/confighub-mini-plugin`, MIT) ships hooks, skills, docs, launcher, and `SHA256SUMS`-verified binaries (checked before unpacking). The optional **Local Hub** comes exclusively from official [`confighub/cub-server`](https://github.com/confighub/cub-server) (Apple Silicon Macs only, OSS — main ConfigHub repo at [`confighub/confighub`](https://github.com/confighub/confighub)). Hosted team hubs on `confighub.com` are a separate commercial product (or self-host with Helm).
- **Zero-network, privacy-first default:** Nothing leaves the machine in ordinary sessions, earlier chat transcripts are **not** scanned by default (opt-in via `CUB_MINI_EARLIER_SESSIONS=1` or `lazy`), and `/cub:staging` keeps Claude Code's Bash prompts enabled (`autoAllowBashIfSandboxed: false` by default). Prove zero network traffic yourself in 30 seconds under a network-denied sandbox below.
- **Measured hook latency:** Over 30 runs each on Apple Silicon (`confighub-darwin-arm64`), hooks complete in **16–25 ms median** (**17–25 ms p95**, **< 30 ms max**): `PreToolUse (Read)` 16.2 ms, `PostToolUse (Edit)` 17.6 ms, `PreToolUse (Bash)` 21.6 ms, `UserPromptSubmit` 24.9 ms. The 120-second value in `hooks.json` is an upper Claude Code safety timeout, not typical runtime.
- **One-switch Team Mode (`CUB_MINI_MODE=team`):** Enforces strict production holds (refuses direct prod secret/env commands on *every* attempt, even after chat confirmation), turns off local flow counting, and keeps earlier-session transcript backfill and `autoAllowBashIfSandboxed` off.
- **Two-week pilot:** Install with `--scope project` on one non-production repo, pin a release tag (or `stable`), set `CUB_MINI_MODE=team`, and report any findings to `security@confighub.com`.

## What the plugin is

The plugin has three parts:

- **Hooks.** Claude Code runs the plugin's program at the start and end of each session and turn, and before and after each tool the agent uses (~16–25 ms per call). This is how the plugin keeps a record of what agents changed in configuration files, and why.
- **Commands.** The slash commands, such as `/cub:changes` and `/cub:inventory`, run only when a person types them. An agent cannot start them.
- **One program, zero binaries in Git.** Built for macOS and Linux (Intel and ARM) and published on GitHub Releases. Git stores only the 4 KB launcher (`bin/confighub`) and `bin/SHA256SUMS`. On first use, the launcher fetches only this machine's compressed binary (~7 MB) from the pinned release tag (or uses a local `confighub-<os>-<arch>.gz` if placed beside it for air-gapped use), verifies it against `bin/SHA256SUMS` (**failing closed** if `SHA256SUMS` or `shasum`/`sha256sum` is missing, unless `CONFIGHUB_SKIP_CHECKSUM=1` is set explicitly), and unpacks it once into `bin/` (or `~/.confighub/plugin-programs` if the plugin directory is read-only).

## What it reads

- **The files the agent works on**, in the folder Claude Code is open in. When the agent reads or edits a configuration file, the plugin reads that file to see which values changed.
- **Earlier Claude Code sessions in the same folder (off by default, opt-in only).** By default, the plugin **does not** read older `~/.claude/projects` transcripts — it only records config changes starting from sessions where the plugin is installed.
  - Set `CUB_MINI_EARLIER_SESSIONS=lazy` if you want to backfill the last 30 days on demand only when running `/cub:why` or `cub agent changes`.
  - Set `CUB_MINI_EARLIER_SESSIONS=1` to scan once at first `SessionStart`.
- **The current session's transcript**, at the end of each turn, to count the tokens and note the model used.
- **Claude Code's `settings.json`**, when a person runs `cub agent permissions`. That command reads earlier transcripts only after the person agrees.
- **The name of the current Kubernetes context**, from the `current-context:` line of your Kubernetes configuration, so the record can say which cluster a `kubectl` command was aimed at. It does not read credentials from that file. It does not contact a cluster unless you turn that on (see the list below).

## What it writes

- **The record**, in `~/.confighub/agent-changes`, with one folder for each project and session. It holds:
  - each value an agent changed, from what to what;
  - the commands the agent ran, but not their output;
  - the person's request, and the agent's last message of each turn, each cut to 1,500 characters.
- **Credentials are redacted by pattern before writing.** A value whose name looks like a credential, and every value in a Kubernetes Secret, is recorded only as "changed". Before a request or a command is stored, credentials are taken out of it: values written as `NAME=value` under such a name, passwords inside URLs, and tokens known by their form (`ghp_`/`gho_`/`github_pat_`, `glpat-`, `sk-`, `xox*`, `AKIA...`, JWT `eyJ...`). A secret pasted with no name, in a form that is not known, is kept as it was written — avoid pasting unnamed raw secrets in prompts.
- **Retention.** A session's records are removed once they are 30 days old, counted from their last change, the next time a session starts in that folder. `cub agent changes --forget` removes a folder's whole record at once.
- **Small files beside the record.** An error log, a count of which commands were used on which days (`CUB_MINI_COUNT=0` turns this off), and a key that signs each turn's record (`CUB_MINI_SIGN=0` turns this off).
- **Nothing in your repository by default.** It writes there only when you turn on or invoke one of these:
  - keeping the record in the repository (`CUB_MINI_RECORD_IN_REPO=1`);
  - `cub agent permissions --apply --yes`, which writes `.claude/settings.local.json` and keeps a backup;
  - `/cub:staging` or `cub local start`, which writes `.claude/settings.local.json` (auto-excluded via `.git/info/exclude`).

## What it sends, and to where

In an ordinary session, it sends nothing. The record stays on the computer. It sends something only in these cases.

**Without being turned on, but only after a step the person or the agent took:**

- **When the agent changes a ConfigHub hub with `cub`**, the plugin adds that turn's model name and token counts to the change, in the hub `cub` is signed in to. That can be a hub on another computer. `CUB_MINI_USAGE=0` turns this off.
- **After the agent proposes a change on a hub**, the plugin reads that proposal back from the same hub, to tell the agent and the person where it stands. `CUB_MINI_TELL=0` turns this off.
- **When the person answers yes to the plugin's offer to install the Local Hub**, it installs and starts the Local Hub exclusively from official [`confighub/cub-server`](https://github.com/confighub/cub-server) (`cub plugin install server && cub server local up`) on Apple Silicon Macs (OSS), stored in `~/.confighub/local` (~125 MB download; ~490 MB on disk after first start including download cache). If the person sets `CUB_MINI_TIPS=0`, the offer is never made.

**When the person types a command:**

- `/cub:staging` and `cub local start` install and start the Local Hub via official **`confighub/cub-server`** (`cub plugin install server && cub server local up` — Apple Silicon Macs only, OSS, loopback `127.0.0.1`, stored in `~/.confighub/local`, **~125 MB download; ~490 MB on disk after first start including download cache**; Linux and Intel Mac users use **Cloud Hub** via `cub auth login` or a local `kind` cluster). They also write `.claude/settings.local.json` in that folder (auto-excluded via `.git/info/exclude`) to bind the agent's staging-only key, enable **Claude Code's sandbox** with `autoAllowBashIfSandboxed: false` by default (keeping Bash confirmation prompts on; set `CUB_MINI_AUTO_ALLOW_BASH=1` to opt in to auto-allowing sandboxed Bash), and add deny rules blocking agent access to `~/.confighub/keys`. For an app on Vercel, Fly.io, Heroku or Unikraft, they read the app's settings with that service's own command-line tool.
- `/cub:to-hub --yes` sends the record to the hub `cub` is signed in to.

**Only when you turn it on:**

| Setting | What is sent, and to where |
|---|---|
| `CUB_MINI_OTEL=1` | The record, to the OpenTelemetry endpoint you name |
| `CUB_MINI_PULL_REQUEST=1` | A table of changed values and reasons, written into the pull request on GitHub with `gh` |
| `CUB_MINI_READ_CLUSTER=1` | A `kubectl get` against the current cluster, before an apply |
| `CUB_MINI_KEEP_IN_HUB=1` | Each change, to a hub running on this computer |
| `CUB_MINI_NOTIFY` | Each notice, to the command you give |

**Through Claude Code itself.** What a command prints, and what the hooks add to the agent's context, becomes part of the conversation. Claude Code sends the conversation to the model, as it does with every file the agent reads.

## What it can change in the agent's behavior

- **It adds text to what the agent sees.** When the agent reads a file that earlier sessions changed, it is told what they changed and why, including the requests, marked as quotes. `CUB_MINI_HISTORY=0` turns this off.
- **Pre-write undo hold (`v0.99.48+`):** When an agent tries to edit a file in a way that silently undoes a recorded setting (or runs a deploy command that would overwrite a recorded cluster change), the hook **refuses the edit before write** (quoting the earlier request) and holds **all same-turn retries** until the person confirms in their next message. Verified **6/6 kept on Sonnet** vs. 0/6 without the pre-write hold. `CUB_MINI_STOP_BEFORE_UNDO=0` turns this off.
- **Production command hold (`v0.99.48+`):** Refuses direct production env commands (`fly secrets set/unset/import`, `fly deploy -e/--env`, `vercel env add ... production`, `vercel --prod -e/--env/--build-env`, `npx`/`pnpm dlx`/`bunx`/`yarn dlx`/`npm exec` wrappers, `heroku config:set/unset`, `kraft cloud deploy -e`) across **all same-turn retries** until the person explicitly confirms in their next message (and on every attempt under `CUB_MINI_HOLD_PRODUCTION=strict` or `CUB_MINI_MODE=team`). Plain code-only deploys like `vercel --prod` without env flags remain allowed, and hard separation still requires keeping production credentials out of the agent's shell + a Hub. `CUB_MINI_HOLD_PRODUCTION=0` turns this off. For calls to MCP servers, the default is to record them only. The stricter levels are described in [how it works](how-it-works.md).
- **It stops all agents on request.** While the file `~/.confighub/halt` exists, every tool call is refused.
- **What it quotes comes from people who can commit.** If a team keeps the record in the repository, anyone who can commit there can write text that agents are later shown as an earlier request. That text is marked as a quote, not as an instruction to follow now.

### Why hooks beat 2 lines in `CLAUDE.md`

Instructions in `CLAUDE.md` are advisory text: models can forget them after compaction, skip them under multi-step prompt pressure, or rationalize past them when asked to "just fix it quickly." ConfigHub hooks enforce deterministically at the tool boundary **before** file writes or shell commands execute — holding silent undos and direct production env writes across same-turn retries until you confirm — **and** capture every changed setting and its reason automatically without anyone remembering to update `CLAUDE.md`.

## Programs it runs

- `git`, for local commands only, such as finding the repository's top folder and its `origin`.
- `kubectl kustomize` or `kustomize build`, for `/cub:inventory`, to compare environments.
- `cub` and the official `confighub/cub-server` plugin, when a Local Hub is in use.
- `gh`, only with `CUB_MINI_PULL_REQUEST=1`.

The words you type after a slash command are passed to the plugin's program as you typed them. Only a person can type those commands, so this is your own text.

## Checking the program and proving zero network traffic

This MIT-licensed plugin (`confighubai/confighub-mini-plugin`) publishes `SHA256SUMS`-verified binaries for macOS and Linux (arm64/amd64) on GitHub Releases while keeping the Git repository binary-free. On first run, `bin/confighub` downloads only the matching platform archive from the pinned release tag (or unpacks a local offline `.gz` copy) and verifies it against the Git-committed `bin/SHA256SUMS` before unpacking (**failing closed** if `SHA256SUMS` or `shasum`/`sha256sum` is absent unless `CONFIGHUB_SKIP_CHECKSUM=1` is set; if the plugin folder is read-only, the unpacked cache under `~/.confighub/plugin-programs` is keyed by SHA-256). Note that `hooks.json` appends `|| true` so a hook error never blocks normal Claude Code sessions — to verify checksum enforcement directly, run `./plugins/confighub/bin/confighub agent changes --help` (which exits non-zero on mismatch). Release asset checksum verification plus opt-in `stable` tag promotion run in `.github/workflows/release-attest.yml` (actions pinned by commit SHA, least-privilege split jobs).

**Prove it sends zero bytes (30-second self-contained offline test on macOS or Linux):** Clone the release tag once (first invocation verifies `SHA256SUMS` before unpacking), then run the hook or query under macOS `sandbox-exec` with all network access denied (on Linux, swap `sandbox-exec -p '...'` for `unshare -rn`):

```sh
git clone --depth 1 --branch v0.99.63 https://github.com/confighubai/confighub-mini-plugin.git /tmp/ch-verify
sandbox-exec -p '(version 1)(allow default)(deny network*)' \
  /tmp/ch-verify/plugins/confighub/bin/confighub agent changes --why CACHE --dir /path/to/app
# Linux equivalent:
# unshare -rn /tmp/ch-verify/plugins/confighub/bin/confighub agent changes --why CACHE --dir /path/to/app
```

Every local hook (`SessionStart`, `UserPromptSubmit`, `PreToolUse`, `PostToolUse`) and query (`agent changes`, `agent why`, `agent lock`, `agent undo`, `repo inventory`) succeeds with zero network access.

## Turning it all off (and one-switch Team Mode)

`CUB_MINI_MODE=team` is a single policy switch for teams: it turns off earlier-session transcript reading, turns off flow counting, enforces strict production holds on *every* attempt, and sets `autoAllowBashIfSandboxed: false` in `.claude/settings.local.json`. Drop this into your managed Claude Code `settings.json`:

```json
{
  "env": {
    "CUB_MINI_MODE": "team"
  }
}
```

`CUB_MINI_RECORD=0` makes every hook return at once. Nothing is recorded, no earlier session is read, nothing is added to what the agent sees, and nothing is downloaded or started in the background. The commands still work, on what was recorded before. The halt file still stops agents. To remove the plugin and its record, see [going back](journeys/going-back.md).

| Setting | What it controls |
|---|---|
| `CUB_MINI_MODE=team` | Bundle: `EARLIER_SESSIONS=0`, `COUNT=0`, `HOLD_PRODUCTION=strict`, `AUTO_ALLOW_BASH=0` (explicit individual env vars override) |
| `CUB_MINI_RECORD=0` | Turns off everything the hooks do |
| `CUB_MINI_EARLIER_SESSIONS=1` / `lazy` | **Off by default (`0`).** Opt in with `lazy` (backfill last 30 days on demand when running `/cub:why` or `cub agent changes`) or `1` (scan once at first `SessionStart`) |
| `CUB_MINI_HISTORY=0` | Turns off telling the agent what earlier sessions changed |
| `CUB_MINI_STOP_BEFORE_UNDO=0` | Turns off the pre-write undo hold (default: refuses silent undos across same-turn retries until you confirm in your next message) |
| `CUB_MINI_HOLD_PRODUCTION=strict` / `0` | `strict`: refuse direct production env commands on *every* attempt even after chat confirmation; `0`: turn the hold off (default: refuses across all same-turn retries until you confirm in your next message) |
| `CUB_MINI_AUTO_ALLOW_BASH=1` | **Off by default (`false`).** Set to `1` only if you want `/cub:staging` to write `autoAllowBashIfSandboxed: true` in `.claude/settings.local.json` |
| `CUB_MINI_USAGE=0` | Turns off adding token counts to a hub the agent changed |
| `CUB_MINI_TELL=0` | Turns off reading back a change the agent proposed on a hub |
| `CUB_MINI_TIPS=0` | Turns off the offer to install the local hub, and the lines about it |
| `CUB_MINI_COUNT=0` | Turns off counting which commands were used |
| `CUB_MINI_SIGN=0` | Turns off signing the record |

## Redaction rules and concrete stack examples

Redaction is pattern-based (implemented in the Go client source for [`confighub/confighub`](https://github.com/confighub/confighub)): any value matching a secret key name (`password`, `passwd`, `pwd`, `secret`, `token`, `api_key`, `private_key`, `credential`, `auth`, `bearer`, or ending in `_key` / `.key`), any Kubernetes `Secret` `data`/`stringData`, any URL containing embedded credentials (`scheme://user:pass@host`), any `password=...`/`secret=...`/`token=...` connection-string field, or any known token format (`ghp_`/`gho_`/`github_pat_`, `glpat-`, `sk-`, `xox*`, `AKIA...`, JWT `eyJ...`) is redacted to `(credential)` / `[REDACTED]`.

| Example key / value | Redacted? | Why |
|---|---|---|
| `DATABASE_URL=postgres://user:pass@db/app` | **Yes** | Embedded URL password (`scheme://user:pass@host`) |
| `DATABASE_URL=postgres://db.internal:5432/app` | No | Host-only URL with no password and non-secret key name |
| `NEXT_PUBLIC_SUPABASE_ANON_KEY=eyJ...` | **Yes** | Key name ends in `_KEY` and value is a JWT (`eyJ...`) |
| `STRIPE_WEBHOOK_SECRET=whsec_...` | **Yes** | Key name contains `SECRET` |
| `STRIPE_SECRET_KEY=sk_live_...` | **Yes** | Key name contains `SECRET`/`_KEY` |
| Unnamed raw secret pasted in chat with no known prefix | **No** | Kept as written — avoid pasting unnamed raw secrets in prompts |

## Claude Code vs. Codex CLI protection summary

| Safeguard | Claude Code | Codex CLI |
|---|---|---|
| Record config edits + reasons | Yes (`Edit`, `Write`, `Bash`, MCP) | Yes (`apply_patch`, `Bash`, local MCP; macOS tested, Linux not yet tested) |
| Hold direct prod secret/env CLI commands & silent undos | Yes (all same-turn retries held until explicit confirmation in next message; every attempt refused with `CUB_MINI_MODE=team` or `CUB_MINI_HOLD_PRODUCTION=strict`) | Yes (`v0.99.65+`): `PreToolUse` refuses locked fields, reasoned `apply_patch` silent undos, and direct prod `Bash` / local MCP commands before execution (`deny`; no native interactive approval prompt) |
| Emergency stop (`~/.confighub/halt`) | Yes (`cub agent halt` / `PreToolUse` refuses every tool call until `cub agent resume`) | Yes (`cub agent halt` / `PreToolUse` refuses hooked tools until `cub agent resume`) |
| Full matrix | [Client capabilities](how-it-works.md#client-capabilities) | [Codex setup](codex.md) |

## Team rollout: pinning versions and enforcing off switches

For a team or enterprise rollout in Claude Code, set `"CUB_MINI_MODE": "team"` (or any individual switches above) centrally via your organization's managed Claude Code `env` settings or shell profile, and pin a specific release tag (such as `v0.99.113`, or the rolling `v0` tag) of `confighub-mini-plugin` as your internal marketplace source.

## Complete uninstall (plugin + Local Hub + local records)

To remove every ConfigHub component and local file from a workstation (export any hub apps you want to keep with `cub local copy APP --to-dir DIR` first):

```sh
rm -f .claude/settings.local.json          # in any repo where /cub:staging created it
cub local uninstall --delete-data          # if Local Hub (~/.confighub/local) was installed
claude plugin uninstall cub@confighub
claude plugin marketplace remove confighub
# If using Codex CLI or Antigravity: cub agent setup --remove
# If using Google Antigravity: cub agent setup --remove
rm -rf ~/.confighub/agent-changes          # or rm -rf ~/.confighub to wipe keys & caches too
```

See [going back](journeys/going-back.md) for per-step reversal options.

## Where secrets live, retention, and reporting vulnerabilities

- **Where secrets live:** Default ConfigHub config Spaces store **non-secret config only**. Keep production secrets in your host/secret store (Vercel, Fly, Vault, 1Password) and reference them via [`confighub/cub-secret`](https://github.com/confighub/cub-secret) (ESO/CSI secret references — zero plaintext stored). For optional local-dev hubs, legacy `cub secret set` isolates values in a separate owner-only Space (`APP-V-secrets`) in the hub's PostgreSQL database where scoped agent keys have no read permission (see [Hub security review](security-hub.md)).
- **Pattern-based redaction note:** Redaction catches named secret keys (including `fly secrets set` values) and common token prefixes (`ghp_`, `glpat-`, `sk-`, `AKIA`, `xox`, JWTs), plus Stripe (`sk_live_`, `whsec_`) and Supabase service-role patterns when named—never paste unnamed raw secrets in chat prompts, as an unnamed value can be kept as written.
- **Retention and telemetry:** Local plugin records in `~/.confighub/agent-changes` auto-expire after 30 days without use while the plugin is installed (delete immediately anytime with `rm -rf ~/.confighub/agent-changes`). Hub records persist durably in PostgreSQL until you delete them. No external telemetry is sent; when signed in to a hub, model names and token counts are attached to hub changes unless you set `CUB_MINI_USAGE=0`.
- **Private vulnerability disclosure:** Please report security issues privately to `security@confighub.com` rather than opening a public GitHub issue.
