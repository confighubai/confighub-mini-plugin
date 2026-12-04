# ConfigHub for Claude Code & Codex

**Ship faster with coding agents—with durable config that remembers every setting and why it changed.** Spin up isolated previews, approve production rollouts on your terms, and carry your config across chats, sandboxes, hosts, and service migrations.

Free, open-source (MIT license) plugin for Claude Code & Codex that works offline in 10 seconds with **zero background servers to start** and **zero accounts** ([Security review](docs/security.md)):
- **Remember *why* every setting changed:** Records the exact change, reason, and prompt across sessions (`.env`, JSON/YAML, Kubernetes, Helm, Terraform) with pattern-based secret redaction (30-day local retention in `~/.confighub/agent-changes`; durable in PostgreSQL once connected to a hub), so the next chat builds on your work instead of undoing it.
- **Approve production on your terms:** The plugin alone refuses direct production secret/env commands (`fly secrets set`, `heroku config:set`, `vercel env add ... production`, `unikraft instances run -e`) once so the agent pauses and asks you (plain `fly deploy` / `vercel --prod` are not blocked by hooks); adding a hub (`/confighub:staging`) enforces a hard server-side approval gate where the agent proposes and **you approve (`cub mini approve BASE/ORDER`) and deliver (`cub mini deliver`) in your terminal** ([Limits](docs/limits.md)). Also supports key locks (`cub mini lock`) and config-only undo (`cub mini undo`).
- **Preview, ship, and migrate cleanly (`/confighub:staging`):** Adds a free local hub on `127.0.0.1` (server + PostgreSQL, ~300 MB disk / ~70 MB RAM; configures Claude Code’s sandbox in `.claude/settings.local.json`) to keep isolated previews and staging separate from human-approved production, deliver 1:1 to `Fly`, `Vercel`, `Heroku`, `Unikraft`, or `Argo CD` / `Flux` *(read-only inventory covers Helm & Kustomize; governed OCI delivery is Kustomize only)*, and migrate across services keeping your config.

**[Install in 10 seconds](#install)** · **[60s video & 6 slides](https://confighub.github.io/helm-expt/ai-agents/agentic-ops.html#videos)** · [6 live demos](https://github.com/confighubai/confighub-mini/tree/main/examples/demos) · [Learn step by step](docs/learn.md) · [Try in 5 minutes](#try-one-setting-5-minutes-stay-inside-claude) · [Security review](docs/security.md) · [PR review Action](review/README.md) · [Product overview](https://confighub.github.io/helm-expt/ai-agents/)

## Install

Install once (**macOS & Linux only**; Windows not yet supported)—works offline right away with zero background servers. A lightweight local hub (`cub mini`, ~300 MB disk) installs only if you later type `/confighub:staging` for previews or staging/production approvals.

```sh
claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
```

> **Before you install (transparency):**
> - **30-day transcript backfill:** On first use in a folder, the plugin reads the last 30 days of local Claude Code session transcripts (storing prompts and up to 1,500 chars of replies locally) so your very first chat can explain why last week’s setting changed. Set `CUB_MINI_EARLIER_SESSIONS=0` **before first opening a folder** to opt out ([Security review](docs/security.md)).
> - **Project-scoped install & marketplace check:** The command above installs user-wide; add `--scope project` to limit to one repo. If you already installed `confighub-skills`, check `claude plugin marketplace list` first ([migration note](docs/try-the-plugin.md#try-it-in-five-minutes)).
> - **Free & open source:** Free, open-source (MIT) plugin and local hub—stays free and offline ([SHA-256 checksums](docs/install-mini.md#the-current-release)).

<details>
<summary><strong>Using Codex CLI, standalone local hub, or already a team?</strong></summary>

- **Codex CLI:** run `curl -sSfL https://raw.githubusercontent.com/confighubai/confighub-mini-plugin/main/install-codex.sh | bash`, then `/hooks` in Codex to approve ConfigHub hooks ([Codex setup](docs/codex.md#set-it-up)).
- **Standalone local hub (no coding agent):** [install `confighub mini` on its own](docs/install-mini.md) (SHA-256 checksums included).
- **Already a team or regulated org?** Start directly on a **shared hub** (`confighub.com` or [self-hosted Helm + OIDC/SSO](docs/self-hosted-helm.md)) so full audit history lives in one place from day 1.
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

**Git** tracks committed code. **Claude or Codex** edits files and runs commands. When you add a hub (`/confighub:staging`), **ConfigHub** holds the durable settings above ephemeral chats, sandboxes, and deploys—with a 1:1 mapping to your live host and an approval gate your agent cannot bypass:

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
| `⏳ waiting` | Paused safely for **your decision** (prod approval, sandbox promotion, starter v2, upgrade) | Review & approve (`cub mini waiting --card`) |
| `↻ syncing` / `⚠ drifted` | Live host delivery state or 1:1 mismatch against your approved config | Inspect 1:1 live check (`cub mini deliver --compare --card`) |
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
| [Waiting & drift cards](#how-to-read-every-confighub-card) | Review gated changes (`cub mini waiting --card`) and 1:1 live host drift (`cub mini deliver --compare --card`) | [Decision inbox & approvals](docs/approvals.md) |
| **Personal field locks & config-only undo** | Freeze sensitive keys before edits (`cub mini lock`) or revert config edits cleanly (`cub mini undo`) | [`cub mini` & plugin commands](docs/cub-mini-and-cub.md) |
| **Safe sandbox boot & teardown capture** | Block live keys in `--mode test`, pull staging defaults at boot, resolve `.confighub/connections.yaml` (`env://`, `1password://`, `vault://`), and capture diffs on exit or `SIGTERM` (`env exec` / `env shell --capture-on-exit`, `nono`, `google-ax`) | [nono + Daytona sandbox guide](examples/walkthroughs/tool-nono-daytona.md) |
| **New 12-Factor & OCI Config Bundles (`cub mini bundle`)** | Auto-run `--validate-config` on every edit via `.confighub-bundle.yaml`, block secrets fail-closed, and pack deterministic OCI Image Volumes for K8s 1.36+ `volumes[].image` (even > 1 MiB) | [Story 30 (YAML)](examples/walkthroughs/story-30-yaml-configmap.md) · [Story 31 (OCI)](examples/walkthroughs/story-31-oci-config-bundles.md) · [Story 32 (20 Grafana dashboards)](examples/walkthroughs/story-32-grafana-dashboards-oci.md) |
| **Share a working staging env in memory (`env share` / `env join`)** | Pass staging config + X25519-sealed test keys or revocable Tier 3 `ch_proxy_` tokens straight into memory with zero `.env` in Slack *(works today against self-hosted `agentauth-server`; hosted `confighub.com` Provisional)* | [Story 29](examples/walkthroughs/story-29-share-working-env.md) |
| **Interactive storyboards, silent videos & 6 runnable demos** | Click through 4 interactive storyboards, watch calm silent videos (1m 50s overview + focused clips), or run all 6 self-contained CLI demos locally | [Interactive storyboards](https://confighub.github.io/helm-expt/ai-agents/storyboards.html) · [Silent demos](https://confighub.github.io/helm-expt/ai-agents/demos.html) · [Runnable scripts](https://github.com/confighubai/confighub-mini/tree/main/examples/demos) |
| **Shareable redacted diffs & agent bootstrap** | Export secret-redacted HTML/Markdown PR cards (`cub mini changes --export-md diff.md`, `--export-html`); `--upload-diff` and zero-install `confighub.com/auth.md` (`agent-auth`) are **Provisional** *(preview hosted endpoint not yet live on confighub.com)* | [From plugin to shared hub](docs/from-plugin-to-confighub.md) |
| **Teams & Kubernetes fleet governance (`cub`)** | Query across clusters (`cub resource list --where ...`), trace field lineage (`cub unit blame`), and attach field guards (`cub unit set-guard`) | [`cub mini` and plain `cub`](docs/cub-mini-and-cub.md) |
| Inspect an unfamiliar GitOps repo (read-only, no install needed) | `/confighub:inventory` | [Inventory](docs/inventory.md) |
| Review agent PRs on GitHub | [PR review Action](review/README.md) | [Git & GitHub](docs/git-and-github.md) |
| Staging + gated production (1:1 live host delivery) | `/confighub:staging` | [Vercel](docs/nextjs-on-vercel.md) · [Fly](docs/rails-on-fly.md) · [Heroku](docs/heroku.md) · [Unikraft](examples/walkthroughs/starter-unikraft.md) |
| Team, CI, or self-hosted Helm + OIDC/SSO audit hub | Shared hub (`confighub.com` or Helm) | [Self-hosted Helm](docs/self-hosted-helm.md) · [PR audit hub](examples/walkthroughs/tool-record-pr-hub.md) |

ConfigHub never replaces Git, your host, or Argo CD / Flux—they still run and deliver your app. ([Why not just Git?](docs/why-durable-config.md) · [All 11 steps](docs/add-as-you-grow.md))

## Commands in Claude Code

```text
/confighub:help           1-screen menu of what ConfigHub can do in this repo (memory, previews, sharing, OCI)
/confighub:why LOG_LEVEL  ASCII trace of every change to one setting and what was asked
/confighub:changes        ASCII summary of what agents changed in this folder and why
/confighub:staging        connect this folder for staging + approval-gated production
/confighub:inventory      read-only map of what this GitOps repository deploys
/confighub:permissions    what your agents may run
/confighub:checks         how closely MCP tool calls are watched
/confighub:to-hub         copy recorded history into a hub
/confighub:start-from APP start a new app inheriting shared defaults from an existing app
```

`cub` is ConfigHub’s CLI for any hub (hosted or self-hosted); `cub mini` is its local-hub helper subcommand ([`cub mini` and plain `cub`](docs/cub-mini-and-cub.md)).

## Licensing, security & downloads

- **Open source (MIT):** Plugin, hooks, YAML starters ([LICENSE](LICENSE)), [Web UI](https://github.com/confighub/ui), [Go SDK](https://github.com/confighub/sdk), [JS SDK](https://github.com/confighub/js-sdk).
- **Local hub (`cub mini`):** Free, open-source (MIT) local hub (no account or Docker; [SHA-256 download](docs/install-mini.md#the-current-release)). Remove anytime with `cub mini uninstall --delete-data` and `rm -rf ~/.confighub/agent-changes`.
- **Shared / Enterprise hub:** Hosted on [confighub.com](https://docs.confighub.com) or self-hosted via [Helm + OIDC](docs/self-hosted-helm.md).
- **Security & limits:** [Security (plugin)](docs/security.md) · [Security (hub)](docs/security-hub.md) · [Limits](docs/limits.md) · Report security issues privately to `security@confighub.com` · [Docs index](docs/README.md) · [Walkthroughs](examples/walkthroughs/README.md) · [Kubernetes Workshop](https://confighub.github.io/helm-expt/site/index.html)
