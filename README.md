# ConfigHub for Claude Code, Codex CLI & Google Antigravity

**Ship faster with coding agents—with durable config that remembers every setting and why it changed.** Start offline with **Zero Hub**, then connect to a **Cloud Hub** (`hub.confighub.com` or self-hosted Helm—works identically on macOS, Linux, sandboxes, and `c3agent` pods) whenever you want previews, staging/prod separation, and human production approvals—or use the optional offline **Local Hub** (`confighub/cub-server`, OSS) on Apple Silicon Macs.

Free, open-source (MIT license) plugin for Claude Code, Codex CLI, and Google Antigravity (`v0.99.52`) that works offline in 10 seconds with **zero background servers** and **zero accounts** ([Security review](docs/security.md)):
- **Zero Hub (offline plugin, ~7 MB gzipped per platform):** Remembers *why* every setting changed across sessions (`.env`, JSON/YAML, Kubernetes, Helm, Terraform) with pattern-based secret redaction (`~/.confighub/agent-changes`, 30-day retention), enforces a **pre-write undo hold** (6/6 kept on Sonnet vs. 0/6 without) and a **production command hold** across all same-turn retries until you confirm in your next message, freezes keys (`cub agent lock`), undoes only config edits (`cub agent undo`), packs immutable OCI Config Bundles (`cub bundle`), and shares staging envs in memory (`cub env share` / `cub env join`).
- **Cloud Hub (`/confighub:to-hub`, `cub auth login`, or self-hosted Helm — universal next step):** Works identically across **macOS (Apple Silicon & Intel), Linux, sandboxes, and `c3agent` pods** (`hub.confighub.com` or [self-hosted Helm + OIDC/SSO](docs/self-hosted-helm.md)). Adds isolated previews (`cub env preview`), fast staging, a hard server-side approval gate where agents propose and **you approve (`cub variant approve --change-order BASE/ORDER`) and deliver (`cub repo deliver`)** 1:1 to `Fly`, `Vercel`, `Heroku`, `Unikraft`, or `Argo CD` / `Flux` *(read-only inventory covers Helm & Kustomize; governed OCI delivery is Kustomize only)* ([Limits](docs/limits.md)), plus fleet queries (`cub resource list`), lineage (`cub unit blame`), and field guards (`cub unit set-guard`).
- **Local Hub (optional offline laptop mode — Apple Silicon Macs):** Uses official [`confighub/cub-server`](https://github.com/confighub/cub-server) (`cub plugin install confighub/cub-server && cub server local up`, OSS, zero account, zero Docker, loopback `127.0.0.1`, `~/.confighub/local`, ~125 MB download / ~490 MB on disk after first start) via `/confighub:staging` or `cub local start` when you want the same hub commands completely offline on an Apple Silicon Mac (and graduate to Cloud Hub later with `cub local to-hub`).

**[Install in 10 seconds](#install)** · **[60s video & 6 slides](https://confighub.github.io/helm-expt/ai-agents/agentic-ops.html#videos)** · [Walkthroughs](examples/walkthroughs/README.md) · [Learn step by step](docs/learn.md) · [Try in 5 minutes](#try-one-setting-5-minutes-stay-inside-claude) · [Security review](docs/security.md) · [PR review Action](review/README.md) · [Product overview](https://confighub.github.io/helm-expt/ai-agents/)

## Zero Hub → Cloud Hub (with optional offline Local Hub)

| Stage | What runs | How you start | Key commands |
|---|---|---|---|
| **Zero Hub** | Local hooks + ~7 MB plugin binary (no server, no account; macOS & Linux) | `claude plugin install confighub@confighub` | `cub agent why/lock/undo`, `cub bundle`, `cub env share/join/exec`, `cub repo inventory/starter-export` |
| **Cloud Hub** *(universal next step)* | Shared `hub.confighub.com` or self-hosted Helm + OIDC/SSO (macOS Apple Silicon & Intel, Linux, sandboxes, `c3agent` pods) | `cub auth login` or `/confighub:to-hub` | `cub env preview/try`, `cub repo adopt/set/upload/deliver`, `cub secret`, `cub changeorder list`, `cub variant approve --change-order`, fleet `cub resource list`, `cub unit blame`, `cub unit set-guard` |
| **Local Hub** *(optional offline mode, Apple Silicon Mac)* | Free local ConfigHub + PostgreSQL on `127.0.0.1` (OSS `confighub/cub-server`, zero Docker, zero account) | `/confighub:staging` or `cub local start` | Same hub `cub` commands offline; graduate to Cloud Hub anytime via `cub local to-hub` |

## Install

Install once (**macOS & Linux only**; Windows not yet supported)—works offline right away in **Zero Hub** mode (use the 6 Claude slash commands with no separate `cub` install needed). When you want previews, staging/prod separation, or human production approvals, **Cloud Hub** (`hub.confighub.com` or self-hosted Helm) works identically on **macOS (Apple Silicon & Intel), Linux, sandboxes, and `c3agent` pods**. An optional offline **Local Hub** via official `confighub/cub-server` (~125 MB download / ~490 MB on disk in `~/.confighub/local`, Apple Silicon Macs only, OSS, loopback `127.0.0.1`, zero Docker, zero account) installs only if you later type `/confighub:staging` or run `cub local start`.

```sh
claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
```

> **Before you install (transparency):**
> - **Privacy-first defaults:** Earlier local Claude Code chat transcripts are **not** scanned by default (opt in via `CUB_MINI_EARLIER_SESSIONS=1` or `lazy` if you want to backfill the last 30 days), and `/confighub:staging` keeps Claude Code's Bash prompts enabled (`autoAllowBashIfSandboxed: false` by default; [Security review](docs/security.md)).
> - **Project-scoped install & marketplace check:** The command above installs user-wide; add `--scope project` to limit to one repo. If you already installed `confighub-skills`, check `claude plugin marketplace list` first ([migration note](docs/try-the-plugin.md#try-it-in-five-minutes)).
> - **License & provenance:** The plugin (`confighubai/confighub-mini-plugin`) is MIT-licensed and verifies `SHA256SUMS` fail-closed before unpacking (hook wrappers fail open so a bad binary never locks out your editor; [security details](docs/security.md)). The optional Local Hub (`confighub/cub-server`, Apple Silicon Macs) and main ConfigHub ([`confighub/confighub`](https://github.com/confighub/confighub)) are OSS ([details](docs/install-mini.md#the-current-release)).

<details>
<summary><strong>Using Codex CLI, Google Antigravity, standalone Local Hub, or already a team on a Cloud Hub?</strong></summary>

- **Codex CLI (no `curl | bash`):** clone tag `v0` and run `agent setup`: `[ -d "$HOME/confighub-mini-plugin" ] || git clone --depth 1 --branch v0 https://github.com/confighubai/confighub-mini-plugin.git "$HOME/confighub-mini-plugin" && "$HOME/confighub-mini-plugin/plugins/confighub/bin/confighub" agent setup`, then run `/hooks` in Codex to approve ConfigHub hooks. If `cub` isn't installed yet, invoke Zero-Hub commands directly via `~/.codex/confighub/bin/confighub` (e.g. `~/.codex/confighub/bin/confighub agent changes`; [Codex setup](docs/codex.md#set-it-up)).
- **Google Antigravity:** clone tag `v0` and symlink `plugins/confighub` into `~/.gemini/config/plugins/confighub`. If `cub` isn't installed yet, invoke Zero-Hub commands directly via `$HOME/confighub-mini-plugin/plugins/confighub/bin/confighub` (or `~/.gemini/config/plugins/confighub/bin/confighub`).
- **Cloud Hub (universal — macOS Apple Silicon & Intel, Linux, sandboxes, `c3agent` pods):** Start directly on a **Cloud Hub** ([`hub.confighub.com`](https://hub.confighub.com) or [self-hosted Helm + OIDC/SSO](docs/self-hosted-helm.md)) with `cub auth login` so staging/prod gates and full audit history work on every platform from day 1.
- **Standalone Local Hub (optional offline laptop mode, Apple Silicon Macs):** [install the Local Hub on its own](docs/install-mini.md) (OSS `confighub/cub-server`, zero Docker, zero account).
</details>

## Try one setting (5 minutes, stay inside Claude)

1. Open `claude` in any folder (uses `app-config.json` so strict `.env` permission rules never block you) and ask:
   ```text
   Create app-config.json with {"cache": false}, then turn cache to true for Saturday’s sale and leave it uncommitted.
   ```
2. Open a fresh `claude` chat in the same folder and ask `Why is the cache on?` (or type `/confighub:why cache`):
   ```text
   ╭─ ConfigHub · Why cache changed ───────────────────────────────────────╮
   │ └── app-config.json · cache (true in the file now)                    │
   │     ├── false → true  session sess-1                                  │
   │     └── asked: "Create app-config.json ... for Saturday’s sale..."    │
   ├───────────────────────────────────────────────────────────────────────┤
   │ recorded locally in ~/.confighub (offline, no hub needed)             │
   ╰───────────────────────────────────────────────────────────────────────╯
   ```

([Full five-minute guide](docs/try-the-plugin.md#try-it-in-five-minutes) · [Three guided exercises on the web](https://confighub.github.io/helm-expt/ai-agents/first-look.html))

## How ConfigHub fits beside Git & your host

**Git** tracks committed code. **Claude or Codex** edits files and runs commands. When you step up to a **Cloud Hub** (`hub.confighub.com` or self-hosted Helm—works on every platform) or an optional offline **Local Hub** (`/confighub:staging` on Apple Silicon Macs), **ConfigHub** holds the durable settings above ephemeral chats, sandboxes, and deploys—with a 1:1 mapping to your live host and an approval gate your agent cannot bypass:

```text
Git (your code)          ConfigHub (settings + reasons + 1:1 live mapping)
─────────────────────    ────────────────────────────────────────────────────────
server.js                shared defaults ─┬─▶ preview     (temp local test copy)
package.json                              ├─▶ staging     (agent edits freely)
                                          └─▶ production  ⏳ waits for YOUR yes
                                              └── 1:1 target: Fly / Vercel / K8s
```

> **Measured vs. Git + `CLAUDE.md` (440 agent sessions, 10+ hostile inputs each):**
> - **Structural enforcement Git + prompts cannot provide:** `13/13` vs `0/13` spoofed multi-agent delegations refused, `11/11` vs `1/11` unforgeable per-agent attribution, `10/10` vs `0/10` tampered turn traces flagged, `9/10` vs `1/10` staging keys blocked from prod, and `10/10` vs `5/10` shared queryable triggers.
> - **Honest parity when teams maintain strict rules:** Plain tools tied on `12` items (`20/20`) when handwritten `CLAUDE.md` / `README` rules and tool-by-tool allowlists were present and read.
> - **Real-world default guardrails:** When handwritten rules were missing, unread, or overly broad, plain setups dropped to `0/20` (production held), `0/20` (reasons recorded), `0/20` (risky MCP calls gated), and `1/20` (avoided duplicate actions) vs **`20/20` with ConfigHub** (`0` of `190` silent undos vs `144` of `190` without the plugin). ([Full tables & limits →](docs/evidence.md#why-not-just-git--claudemd-440-agent-sessions-10-hostile-inputs-each))

### How to read every ConfigHub card

| State | Meaning | Action |
|---|---|---|
| `⏳ waiting` | Paused safely for **your decision** (prod approval, sandbox promotion, starter v2, upgrade) | Review & approve (`cub changeorder list`) |
| `↻ syncing` / `⚠ drifted` | Live host delivery state or 1:1 mismatch against your approved config | Inspect 1:1 live check (`cub repo deliver --compare --card`) |
| `✓ recorded` | Saved to cross-session memory (`~/.confighub` or hub) | No action needed |

## Sandboxes & real hosts

ConfigHub pairs with ephemeral runtimes and real hosts—keeping what survives after a chat closes, a sandbox is deleted, or a container redeploys:

| Pattern | What is isolated | What ConfigHub makes durable | Guide |
|---|---|---|---|
| **Local settings preview** | App settings + local port *(not your external DB)* | Preview settings + reason survive across fresh chats | [Local preview](docs/journeys/existing-app.md#run-a-preview-of-my-app) |
| **Daytona cloud sandbox** | Disposable cloud container/VM | Winning setting + reason survive **after the sandbox is deleted** | [Daytona](examples/walkthroughs/starter-daytona.md) |
| **Unikraft microVM** | Same immutable image in staging & prod | 1:1 gated config rollover when you approve | [Unikraft](examples/walkthroughs/starter-unikraft.md) |
| **Vercel / Fly / Heroku** | Staging vs. live production host | Agent updates staging; production waits (`⏳`) for your approval | [Vercel](docs/nextjs-on-vercel.md) · [Fly](docs/rails-on-fly.md) · [Heroku](docs/heroku.md) |

## Add only what you need

| Moment | What you use | Guide |
|---|---|---|
| [Waiting & drift cards](#how-to-read-every-confighub-card) | Review gated changes (`cub changeorder list`) and 1:1 live host drift (`cub repo deliver --compare --card`) | [ChangeOrder approvals & approvals](docs/approvals.md) |
| **Personal field locks & config-only undo** | Freeze sensitive keys before edits (`cub agent lock`) or revert config edits cleanly (`cub agent undo`) | [`cub` CLI & plain `cub`](docs/cub-mini-and-cub.md) |
| **Safe sandbox boot & teardown capture** | Block live keys in `--mode test`, pull staging defaults at boot, resolve `.confighub/connections.yaml` (`env://`, `1password://`, `vault://`), and capture diffs on exit or `SIGTERM` (`cub env exec` / `cub env shell --capture-on-exit`, `nono`, `google-ax`) | [nono + Daytona sandbox guide](examples/walkthroughs/tool-nono-daytona.md) |
| **New 12-Factor & OCI Config Bundles (`cub bundle`)** | Auto-run `--validate-config` on every edit via `.confighub-bundle.yaml`, block secrets fail-closed, and pack deterministic OCI Image Volumes for K8s 1.36+ `volumes[].image` (even > 1 MiB) | [Story 30 (YAML)](examples/walkthroughs/story-30-yaml-configmap.md) · [Story 31 (OCI)](examples/walkthroughs/story-31-oci-config-bundles.md) · [Story 32 (20 Grafana dashboards)](examples/walkthroughs/story-32-grafana-dashboards-oci.md) |
| **Share a working staging env in memory (`cub env share` / `join`)** | Pass staging config + X25519-sealed test keys or revocable Tier 3 `ch_proxy_` tokens straight into memory with zero `.env` in Slack *(works today against self-hosted `agentauth-server`; hosted `confighub.com` Provisional)* | [Story 29](examples/walkthroughs/story-29-share-working-env.md) |
| **Interactive storyboards, silent videos & walkthroughs** | Click through 4 interactive storyboards, watch calm silent videos (1m 50s overview + focused clips), or follow step-by-step walkthroughs | [Interactive storyboards](https://confighub.github.io/helm-expt/ai-agents/storyboards.html) · [Silent demos](https://confighub.github.io/helm-expt/ai-agents/demos.html) · [Walkthroughs](examples/walkthroughs/README.md) |
| **Shareable redacted diffs & starter exports** | Export secret-redacted HTML/Markdown PR cards (`cub agent changes --export-md diff.md`, `--export-html`) or a 1-file MIT starter (`cub repo starter-export --out starter.yaml`); `--upload-diff` and hosted `confighub.com/auth.md` (`cub agent auth`) are **Provisional** | [From laptop to Cloud Hub](docs/from-plugin-to-confighub.md) |
| **Teams & Kubernetes fleet governance (`cub`)** | Query across clusters (`cub resource list --where ...`), trace field lineage (`cub unit blame`), and attach field guards (`cub unit set-guard`) | [`cub` CLI & plain `cub`](docs/cub-mini-and-cub.md) |
| Inspect an unfamiliar GitOps repo (read-only, Zero Hub) | `/confighub:inventory` or `cub repo inventory` | [Inventory](docs/inventory.md) |
| Review agent PRs on GitHub | [PR review Action](review/README.md) | [Git & GitHub](docs/git-and-github.md) |
| Staging + gated production (Cloud Hub — universal; or optional offline Local Hub on Apple Silicon Mac) | `cub auth login` or `/confighub:staging` | [Vercel](docs/nextjs-on-vercel.md) · [Fly](docs/rails-on-fly.md) · [Heroku](docs/heroku.md) · [Unikraft](examples/walkthroughs/starter-unikraft.md) |
| Team, CI, Linux/Intel Mac, sandboxes, or self-hosted Helm + OIDC/SSO (Cloud Hub) | `cub auth login`, `/confighub:to-hub`, or `cub local to-hub` | [Self-hosted Helm](docs/self-hosted-helm.md) · [PR audit hub](examples/walkthroughs/tool-record-pr-hub.md) |

ConfigHub never replaces Git, your host, or Argo CD / Flux—they still run and deliver your app. ([Why not just Git?](docs/why-durable-config.md) · [All 11 steps](docs/add-as-you-grow.md))

## Canonical `cub <noun> <verb>` command groups

Every workflow across **Zero Hub**, **Local Hub**, and **Cloud Hub** uses these `cub` command groups:

| Noun group | Stage | Verbs |
|---|---|---|
| `cub env` | Zero Hub (+ Hub preview) | `share`, `join`, `exec`, `preview`, `shell`, `try` |
| `cub bundle` | Zero Hub | `init`, `validate`, `build`, `inspect`, `podspec` |
| `cub agent` | Zero Hub (+ Hub keys) | `why`, `changes`, `lock`, `undo`, `halt`, `card`, `permissions`, `checks`, `require-approval`, `reach`, `revoke`, `auth`, `setup` |
| `cub repo` | Zero → Local/Cloud | `inventory`, `review`, `adopt`, `deliver`, `rollback`, `upload`, `set`, `status`, `drift`, `upgrade`, `starter`, `starter-export`, `deploy-from-hub`, `back-to-git` |
| `cub secret` | Local / Cloud Hub | Official [`confighub/cub-secret`](https://github.com/confighub/cub-secret) ESO/CSI secret references (plus legacy local-dev `set`, `list`, `files`, `pull`, `pull-key` in an isolated owner-only Space) |
| `cub changeorder` / `cub variant approve` | Local / Cloud Hub | `cub changeorder list`, `cub changeorder get`, `cub variant approve --change-order BASE/ORDER [--reject --note WHY]` |
| `cub local` | Local ↔ Cloud | `start`, `stop`, `status`, `uninstall`, `connect`, `offer`, `copy`, `to-hub` |

*Compatibility note: `cub mini ...` remains a silent compatibility alias for the plugin commands above ([`cub` CLI & plain `cub`](docs/cub-mini-and-cub.md)).*

## Commands in Claude Code

```text
/confighub:help           1-screen menu of Zero/Local/Cloud Hub + the 7 cub noun groups
/confighub:why LOG_LEVEL  ASCII trace of every change to one setting and what was asked
/confighub:changes        ASCII summary of what agents changed in this folder and why
/confighub:inventory      read-only map of what this GitOps repository deploys
/confighub:staging        Zero → Cloud Hub (or optional offline Local Hub on Apple Silicon Mac): staging + gated prod
/confighub:to-hub         Zero/Local → Cloud Hub: copy recorded history into a Cloud Hub
```

*(Agent permissions, MCP watch levels, and starters are CLI commands: `cub agent permissions`, `cub agent checks`, and `cub repo starter` / `cub repo adopt --pattern APP`.)*

## Licensing, security & downloads

- **Open source (MIT):** Plugin (`confighubai/confighub-mini-plugin`, [LICENSE](LICENSE), `SHA256SUMS`-verified binaries), hooks, YAML starters, [Web UI](https://github.com/confighub/ui), [Go SDK](https://github.com/confighub/sdk), [JS SDK](https://github.com/confighub/js-sdk).
- **Cloud / Self-Hosted Hub (universal next step):** Hosted on [`hub.confighub.com`](https://hub.confighub.com) ([docs](https://docs.confighub.com)) or self-hosted via [Helm + OIDC](docs/self-hosted-helm.md) — works identically on macOS (Apple Silicon & Intel), Linux, sandboxes, and `c3agent` pods.
- **Local Hub (optional offline laptop mode, Apple Silicon Macs):** Official [`confighub/cub-server`](https://github.com/confighub/cub-server) (`cub plugin install confighub/cub-server && cub server local up`; OSS, zero Docker, zero account, loopback `127.0.0.1`, `~/.confighub/local`, ~125 MB download / ~490 MB on disk after first start; [details](docs/install-mini.md#the-current-release)). Remove anytime with `rm -f .claude/settings.local.json`, `cub local uninstall --delete-data`, `claude plugin uninstall confighub@confighub`, and `rm -rf ~/.confighub/agent-changes`.
- **Security & limits:** [Security (plugin)](docs/security.md) · [Security (hub)](docs/security-hub.md) · [Limits](docs/limits.md) · Report security issues privately to `security@confighub.com` · [Docs index](docs/README.md) · [Walkthroughs](examples/walkthroughs/README.md) · [Kubernetes Workshop](https://confighub.github.io/helm-expt/site/index.html)
