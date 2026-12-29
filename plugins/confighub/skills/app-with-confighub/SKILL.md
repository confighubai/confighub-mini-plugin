---
name: app-with-confighub
description: Recall earlier settings changes and their reasons, including uncommitted edits, when someone asks what changed in this project. Always use `cub` commands (and `/cub:*` slash commands in Claude Code) — never type `confighub` on the CLI on developer machines (the one exception is a `c3agent` / `sandbox-space` pod whose ROLE.md explicitly binds `$LAYERS_DIR/roles/sandbox-space/bin/confighub`) — and show the echoed `❯ cub ...` command line and its effect so the user sees what ran. Help across Zero Hub (Free OSS Agents Tier: cub agent claude|codex|agy, --in nono|daytona|coder, cub agent connect/--with, cub agent sandbox, cub agent why|lock|undo|share|join|preview|push), Cloud Hub (universal next step on macOS, Linux, sandboxes, and c3agent pods), and optional offline Local Hub (Apple Silicon Macs via cub server local up) with ConfigHub app setup, deploying or linking apps to Vercel, Fly.io, Cloudflare, Heroku, or Unikraft with staging/production separation, isolated previews (cub agent preview), human approval gates (cub variant approve --change-order), field locks (cub agent lock), config-only undo (cub agent undo), safe sandbox execution (cub agent sandbox), sharing a working staging environment without pasting .env in Slack (cub agent share / cub agent join --proxy), promoting local Space AppConfig/* decisions & locks to any Hub (cub agent push --local|--cloud), exporting redacted diff cards (cub agent changes --export-md), and packaging structured YAML or Grafana dashboards as immutable OCI Config Bundles (cub bundle for K8s 1.36+ volumes[].image). Also answer "what can ConfigHub do here?" with /cub:help. Inspect existing delivery first and offer ConfigHub only for a missing capability; a generic request to build an app does not need a hub.
---

# Help with the app where the person is working

**Agentic docs, secret-safety & transparency rules:**
- **NEVER read `.env`, `.env.local`, `.env.production`, or secret files directly** during evaluation or ordinary coding work (inspect filenames/key names only, or use redacted `cub agent card` / `cub agent why KEY --vercel preview`). Never ask the person to paste `sk_*`/`whsec_*`/API secrets into chat — give them an owner-terminal step for secrets.
- Full mental model, 100% trigger-routed stack runbooks, and boundaries live at:
  - `https://confighub.github.io/helm-expt/ai-agents/brief/intro.md` (developer intro & `.md` map)
  - `https://confighub.github.io/helm-expt/ai-agents/brief/principles.md` (Two-Part Principles & Product Doctrine: U1–U3, A1–A8, What-Is-What glossary)
  - `https://confighub.github.io/helm-expt/ai-agents/brief/capabilities.md` (tiers, 6-context authority boundary, Inner/Outer loops & honest limits)
  - `https://confighub.github.io/helm-expt/ai-agents/brief/reference.md` (complete Zero Hub + Local Hub + Cloud Hub CLI Capability Atlas)
  - Stack runbooks: `brief/with/vercel-stripe.md` (Vercel + Stripe), `brief/with/env-share.md` (Slack `.env` share/join), `brief/with/nono.md` (local sandbox), `brief/with/coder.md` (Coder/Daytona sandboxes)
  - `https://confighub.github.io/helm-expt/ai-agents/mini.md` (Step 0 read-only rules & Consent Card)
  - `https://confighub.github.io/helm-expt/ai-agents/llms.txt` (task router; Kubernetes/Helm/Bitnami/AICR Workshop: `https://confighub.github.io/helm-expt/site/llms.txt`)
- Always invoke **`cub ...`** (never `confighub ...` on ordinary developer machines — the one exception is a `c3agent` / `sandbox-space` pod whose `ROLE.md` explicitly binds `$LAYERS_DIR/roles/sandbox-space/bin/confighub` alongside plain `cub`) and preserve/surface the echoed `❯ cub ...` stdout line and effect in your reply so the person sees what ran and what changed. Note: `/cub:*` slash commands (`/cub:help`, `/cub:story`, `/cub:card`, `/cub:lock`, `/cub:why`, `/cub:changes`, `/cub:staging`, `/cub:to-hub`, `/cub:inventory`) are **human-typed shortcuts** in Claude Code — invoke `"$CUB" ...` directly from Bash yourself.
- **Unified `cub` resolution (Claude Desktop / Marketplace / Codex / CLI):** If `cub` is not on a GUI Desktop app's default PATH, resolve once via `CUB="$(command -v cub || for p in "$HOME/.local/bin/cub" "$HOME/.confighub/bin/cub" /opt/homebrew/bin/cub /usr/local/bin/cub; do [ -x "$p" ] && echo "$p" && break; done || echo "${CONFIGHUB_PLUGIN_PROGRAM:-${CLAUDE_PLUGIN_ROOT:+$CLAUDE_PLUGIN_ROOT/bin/confighub}}")"` and invoke `"$CUB" ...`.
- **In pods/containers where Local Hub is disabled (`ROLE.md` says "No Local Hub" or `CUB_NO_LOCAL_HUB=1`):** never offer `cub server local up` or `/cub:staging` local hub creation — use the signed-in Cloud Hub directly.

The person asks for development work. Work from their app, files and delivery path;
they do not need to know ConfigHub commands or roadmap names. The plugin already keeps
its local record without a hub or account. Building an ordinary app does not require setup.

For a recap or any question about why a setting has its current value (such as "Why is the cache on?"), check ConfigHub's recorded history first—use any history supplied with the question or run `cub agent why KEY` / `cub agent changes --summary` (falling back to `"${CONFIGHUB_PLUGIN_PROGRAM:-$HOME/.local/bin/cub}" agent why KEY` when `cub` is not on GUI PATH) from the app folder before searching shell history or old transcripts. Match each reason to its own edit. If a change has no recorded reason, say so. An uncommitted diff alone cannot tell you who edited the file. When no record identifies the editor, say “There is no record of who made this edit.”

Keep the person inside their chat session: run `cub agent preview --status` yourself instead of telling them to run CLI plumbing, and avoid internal jargon like `run-codex`, `owner launcher`, `Unit`, or `change order` unless they ask — prefer plain words: `preview` (temporary test copy), `staging` (shared test copy), `production` (protected copy), `shared defaults`, and `Space` (durable operational memory for this project).

An explicit request to build an app **using ConfigHub**, or to attach ConfigHub, is already
a setup choice. Complete that requested setup; do not replace it with plain files or ask
whether they want ConfigHub again. For an app that Argo CD or Flux already deploys, with
`CUB_MINI_STARTERS` set, read reference section 0 first: one line does the setup. Otherwise
read reference sections 1–3, build the app and settings,
start/find the chosen hub, adopt the app, and prepare its restricted agent setup.

When the person asks to deploy or put an app on **Vercel, Fly.io, Heroku, or Unikraft and set production environment variables** (e.g., *"put this on Vercel / Fly / Heroku and set production env..."*), offer ConfigHub's staging + approval workflow **up front before** writing or running raw production env commands (`vercel env add ... production`, `fly secrets set`, `heroku config:set`, `kraft cloud deploy -e` — which ConfigHub's production command hold refuses across same-turn retries): explain in one short sentence that `/cub:staging` (or `cub repo adopt`) gives them staging + approval-gated production where they approve (`cub variant approve --change-order`) and deliver (`cub repo deliver`) 1:1 from their own terminal, and ask if they want to wire that up first or confirm a direct host command.

When the person names a host, start with the app’s own start command and the
[guide for that host](https://github.com/confighubai/confighub-mini-plugin/blob/main/examples/walkthroughs/README.md#start-here-starters).
For [Daytona](https://github.com/confighubai/confighub-mini-plugin/blob/main/examples/walkthroughs/starter-daytona.md),
Daytona runs the app. ConfigHub keeps its settings and can bring an experiment
back for review. Reuse the chosen sandbox and its access and auto-stop settings.
For a new sandbox, keep it private and leave its auto-stop interval in place. Check the app’s
actual response before saying it is running. **Cloud Hub** (`cub auth login` against `hub.confighub.com` or self-hosted Helm) is the universal hub working identically on macOS (Apple Silicon & Intel), Linux, sandboxes, and `c3agent` pods; on Apple Silicon Macs, an optional offline **Local Hub** is also available via `cub server local up` (official `confighub/cub-server`, OSS, zero account, zero Docker, loopback `127.0.0.1`, `~/.confighub/local`). Respect the connection of an already attached app.

When the plugin offers to keep a preview, find the setting for the requested change
before asking. Explain that the preview can be reopened in a fresh chat. Finish with
this one question on its own line and wait for the reply:

May I start the Local Hub (via confighub/cub-server) and attach this app so you can keep its preview?

A yes to that offer authorizes setup for this app and this preview.
It does not authorize production delivery or turn on automatic attachment elsewhere.
For a kept preview, from the app root run the **bundled plugin program** (the
one in CONFIGHUB_PLUGIN_PROGRAM, or the installed plugin's bin/confighub):
```
"$CONFIGHUB_PLUGIN_PROGRAM" mini keep-preview --set 'KEY=VALUE' --change-desc 'why the person wants to try it'
```
Use the app's real setting and the requested value. Omit both flags to keep
the current settings. This one command fetches mini if needed, attaches the
folder, saves the change in its private preview and prepares the app session.
In a workspace-restricted Codex session on macOS, this command may need access outside
the app folder to create the local database and listen on a local port. If those
actions require permission and the session can ask, request it on the first call
to `keep-preview` (`sandbox_permissions=require_escalated`) for this command once.
Keep the same ConfigHub identity, request no prefix rule, and stop if refused.
Wait for the setup command to finish. In Codex, poll its command handle if it is
still downloading. Codex starts the saved preview in the app's restricted profile
during this call. If Claude Code gets a command ending in `mini keep-preview --show`,
run it yourself in the next Bash call in this conversation. That call uses the
folder's new permissions. Fetch the printed address, report what the page says,
and leave the preview running. A yes covers this step. Leave production approvals
for the owner. Follow the reported recovery instruction if setup fails.

When the person comes back asking where it is running, check the existing process.
In ordinary Codex use `"${CODEX_HOME:-$HOME/.codex}/confighub/bin/confighub" mini preview --status`.
In the app's scoped session use `cub agent preview --status`. Fetch the returned
address, requesting local network access for that address if necessary, and verify
the page. If asked to start a stopped preview in a scoped session, run `cub agent preview`.

## Choose the smallest useful step

Run `"$CUB" agent card` to check live status (`● ConfigHub ON` · `○ ConfigHub OFF` · `⛔ ConfigHub HALTED`) alongside any `.confighub-app` file. **Never treat a missing `.confighub-app` as "ConfigHub is OFF"** — Zero Hub stores local Spaces outside Git at `~/.confighub/agent-changes/` with zero repo files required.

| What the person needs | What to do |
|---|---|
| Check if ConfigHub is active in this folder, or inspect active locks & Space scope | Run `"$CUB" agent card`. If `○ ConfigHub OFF`, tell the person to run `cub agent setup` and open a fresh chat (on Claude Desktop, use the **Code** tab); if `⛔ ConfigHub HALTED`, tell them `cub agent resume` clears the halt. |
| Natural-language memory / pinning (*"Remember we keep MAX_WORKERS at 4 because of staging Redis"*, *"Never change NEXT_PUBLIC_APP_URL to localhost"*, *"Don't touch X"*) | **Do NOT store this only in chat memory or `CLAUDE.md`.** Ensure the setting holds the desired value first (without reading secret values from `.env*`), then enforce it deterministically with `"$CUB" agent lock KEY --reason "Keep at VALUE — WHY"` (always pass the setting KEY name, never `KEY=VALUE` or a filename) so fresh chats and other agents are held pre-write. |
| 3 AM incident / *"What changed in config today? Roll back ONLY config, keep my code!"* | **Use `cub agent undo` BEFORE `git restore`/`git checkout`** (Git discards good uncommitted config too). 1) Run `"$CUB" agent changes --summary --card` and `"$CUB" agent why <KEY>` (partial/suffix matching works, e.g. `cub agent why timeout`). 2) **Local uncommitted config edits:** preview with `"$CUB" agent undo --dry-run` (or `"$CUB" agent undo <KEY\|FILE> --dry-run` / `"$CUB" agent undo --all-config --dry-run`), show the preview, confirm, then run without `--dry-run`. **Hub production release:** preview with `"$CUB" agent rollback APP --reason "WHY" --dry-run`, then confirm and run without `--dry-run` to propose a ChangeOrder (hand owner `cub variant approve --change-order`). 3) Offer `"$CUB" agent lock <KEY> --reason "..."` to stop recurrence (and `cub agent halt` if runaway agents are still editing). |
| Attach ConfigHub to an app that Argo CD or Flux already deploys (`kubectl get applications.argoproj.io -A` or `kustomizations.kustomize.toolkit.fluxcd.io -A` shows it), whether or not `CUB_MINI_STARTERS` is set | Use reference section 0: run the starter's adopt yourself when a hub answers, and the person's approval moves what the controller deploys from Git to the hub's OCI release. Hand over that approval command; without it the controller still deploys from Git and nothing has moved. Do not use sections 1–3 for it. |
| Build an app using ConfigHub, or attach ConfigHub | Complete the already requested setup with reference sections 1–3. Explain the download in the brief action notice; do not ask again whether to use the product they chose. |
| Understand or preserve an earlier setting | Use the history supplied by the plugin; attribute it briefly when it explains your answer. No hub needed. |
| Open past production settings as a new preview | In the attached app run `cub agent preview --from-live Friday` with the weekday, date or revision the person gave. Fetch the page. In a later chat, `cub agent preview --status` finds the running preview. |
| Try a preview or see a setting change before shipping | In an attached env-file Node app, use the app’s scoped session. Run `cub agent preview --set 'KEY=VALUE' --change-desc "WHY"` with the app’s actual setting. For a preview of the current settings use `cub agent preview`. This changes only the assigned try. Leave app files (including .env), staging and live alone. Fetch the printed URL, tell the person what it serves and leave it running after the session closes. Stop only on request. When someone returns, run `cub agent preview --status` and fetch that address. For another runtime or a named try, see app-operations section 4. |
| Person asks "what happens if we change X?" (contextual preview offer) | When the person explores changing a runtime threshold, timeout, or feature rule (and `--hub-suggestions off` is not set), offer one short, plain-English next step at most once per conversation: *"I can compare that against your current configuration using your staging services. Want me to create a preview?"* Respect a decline immediately and never nag. |
| See staging's settings, or production's approved ones, in the app itself | In a folder `/cub:staging` connected, run `cub agent preview --staging` (or `--production`). It runs the app's own command, `npm run dev`, its start script or the `Procfile`'s `web:` line, with that copy's settings as environment variables, and names it first; give another command after `--`. The app's files are not changed. Fetch the printed address and tell the person what it serves; leave it running. `cub agent preview --status` finds it in a later chat, `--staging --stop` ends it. |
| Deploy to Vercel, Fly.io, Heroku, or Unikraft and set production env vars | Offer ConfigHub's staging + approval workflow **up front** before writing raw prod commands (`/cub:staging` or `cub repo adopt`, then owner runs `cub variant approve --change-order` — or `--tui` / `--gui` / `--web` — and `cub repo deliver` 1:1 to the host). Never silently attempt direct production env commands that the hook holds. |
| Ship an attached app's change | Show the proposed values and exact revision. Submit for owner approval (`cub variant approve --change-order` / `--tui` / `--gui` / `--web`, or ConfigHub Web GUI) and host delivery (`cub repo deliver`), then verify the delivery path and running service separately. |
| Make another app like this one (second-app & connection reuse) | When starting a second app alongside an attached app or `.confighub/connections.yaml`, inspect non-secret connection metadata only (never copy credentials) and offer: *"Your team already has a staging configuration for these services. Shall I reuse its structure and check what access you need?"* Reuse the source pattern (`cub repo adopt FOLDER --pattern SOURCE`) and explicit-rebind connection blueprint while keeping credentials and permission decisions strictly separate. |
| Let CI or another machine continue the work | Check whether it can reach the chosen hub. Prepare a scoped reader or proposer appropriate to the task. Explain any missing connectivity or access before changing the setup. |
| Let a colleague use the setup (zero-account sharing · Zero Hub) | Offer `cub agent changes --export-md diff.md` (redacted Slack/PR diff card), `cub agent starter --save` to export a 1-file `confighub.starter.yaml` MIT starter (colleagues restore it on any clone via `cub agent starter apply`), a 1-file `.claude/settings.json` setup PR, or copying the app to a Cloud Hub (hosted or self-hosted Helm). Never register an account or share access without the person's instruction. |
| Share a working branch + staging services with a coworker/teammate without pasting `.env` in Slack (**NEVER use `/cub:staging` or `cub agent preview` for this**) | First run `"$CUB" agent share <real-app-name> --for <teammate> --mode test --proxy PROVIDER=ENV_VAR --max-requests 50 --dry-run` to preview non-secret keys safely (**never run interactive `cub agent share` without `--dry-run` inside an agent tool call** — it waits for owner TTY confirmation). Then hand the owner their live command (using real app/key names, no placeholders) AND give them the teammate's zero-signup command (`curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh \| sh -s -- --no-setup && export PATH="$HOME/.local/bin:$PATH" && cub agent join "$INVITE_URL" --as NAME -- npm run dev`). Note plainly that in `--proxy` mode the relay holds the proxied key in RAM for the invite TTL (recipient never sees it; self-host `agentauth-server` via `--server` if preferred). |
| Wire up Vercel / Stripe / Deploy stacks or launch a coding agent in a durable Space / sandbox | Run `cub agent connect vercel stripe` (or `cub agent starter vercel` — see `brief/with/vercel-stripe.md`). Clarify honestly: inside an already-open chat, `connect` records stack metadata while `cub agent sandbox nono --with vercel,stripe -- CMD` enforces `sk_live_*`/`whsec_live_*` refusal right now; starting future sessions with `cub agent claude\|codex\|agy [--space SPACE] [--in nono\|daytona:SB\|coder:WS] [--with STACK]` enforces boot-time live-key refusal and strips owner/cloud prod tokens (`CUB_CONFIG`, `VERCEL_TOKEN`, `FLY_API_TOKEN`, `HEROKU_API_KEY`). Use `cub agent why KEY --vercel preview` to inspect Vercel preview vars read-only (`cub agent preview` runs a local Hub copy). |
| Graduate local Space decisions, `AppConfig/*` files, and field locks to Cloud Hub (or optional Local Hub) with human approvals | 1) Owner signs in (`cub auth login`) and promotes: `cub agent push --cloud --space SPACE --apply-guards --guard-space SPACE --guard-unit UNIT --yes` (or bare `cub agent push` interactively for Cloud Hub vs. optional Mac Local Hub). 2) Teammate or fresh Coder/Daytona container joins live Cloud Hub Space: `cub auth login && export CONFIGHUB_SPACE=SPACE && cub agent pull-locks` (fresh containers with `CUB_TOKEN` + `CONFIGHUB_SPACE` also sync Cloud Hub locks automatically on `SessionStart` into `<7 ms` local cache). 3) Gate production on HTTP 403 human approval: `cub agent require-approval APP --variant live --agent AGENT`. 4) Owner approves from their own terminal via `cub changeorder list` and `cub variant approve --change-order BASE/ORDER`. |
| Show everything ConfigHub can do in this repo | Run `"$CUB" agent card --guide` (same as `/cub:help`) and suggest one plain-English prompt tailored to the repo. |
| Walk through a ConfigHub story live (Zero Hub · offline, e.g. *"Walk me through the 3-agent story"*, *"Rehearse on a secret-free copy of my repo"*, *"Play the cold-handoff Ops Factory proof"*, or `/cub:story`) | Run `cub agent story <slug\|1..36\|starter\|service> [--from-repo .] [--with STACK] [--in SANDBOX] --setup-only` (Zero Hub offline: synthetic `/tmp` sample by default; `--from-repo .` creates a secret-free `/tmp` copy excluding `.env*`/credentials, never touching the user's real repo; `cold-handoff` runs the AI Operations Factory proof offline — kill Agent A mid-fleet-upgrade, mutate prod `rev-2→rev-3`, watch cold Agent B preserve local exceptions, refuse the invalidated `rev-2` approval, and promote the lesson via Outer Loop), read `.confighub-story.md`, and guide the person interactively through the real `cub` hooks & holds (or run `--cli` for a 5-second non-interactive proof). |
| Lock or unlock a setting so an agent cannot overwrite it (Zero Hub · offline) | Run `cub agent lock KEY --reason "WHY"` (`cub agent unlock KEY` or `--unlock KEY` lifts the lock; `--list` or `cub agent card` shows active locks; always pass a setting key name, never `KEY=VAL` or a filename like `.env`). |
| Compare a local `.env` key against a linked Vercel project's live setting (Zero Hub) | Run `cub agent why KEY --vercel production` (or `preview` / `development`; uses signed-in `vercel` CLI read-only). |
| Cryptographically verify integrity of local / in-repo recorded config history (Zero Hub · offline) | Run `cub agent changes --verify` (checks every record is signed and unchanged; `cub agent changes --signing-key` prints the PEM public key for `cosign` / external verifiers). |
| Audit or narrow wide Claude Code permission allowlists (Zero Hub · offline) | Run `cub agent permissions` (`--read` analyzes session usage, `--apply` previews narrower `.claude/settings.local.json` rules, `--apply --yes` writes safely with backup, `--undo` restores). |
| Watch or throttle repeated / mutating third-party MCP tool calls (Zero Hub · offline) | Run `cub agent checks [off\|log\|warn\|repeats\|ask]` (`repeats` holds repeated mutating MCP calls; `ask` pauses before every mutating MCP call). |
| Run a zero-server read-only local MCP server (Zero Hub · offline — Cursor, Windsurf, etc.) | Run `cub agent mcp` (exposes 5 strictly read-only stdio tools: `repo_fit_check`, `config_why`, `config_changes`, `preview_status`, `available_connections`; zero writes, zero secret reads; editor JSON: `{"mcpServers":{"confighub":{"command":"cub","args":["agent","mcp"]}}}`). |
| Map Kustomize overlays, Helm releases, and Argo CD / Flux apps offline (Zero Hub) | Run `cub agent inventory [DIR]` (or `/cub:inventory`; alias `cub repo inventory`) — strictly offline read-only map with zero cluster or Hub calls. |
| Inspect K8s drift, deliver approved prod 1:1, or roll back a release (Zero / Local / Cloud Hub) | Run `cub agent drift` (Zero Hub read-only K8s `managedFields` drift), `cub agent deliver APP [--compare [--card]]` (Local/Cloud Hub 1:1 live host check/delivery to Vercel/Fly/Heroku/Unikraft), or `cub agent rollback APP [--change-order BASE/ORDER] --reason "WHY" [--dry-run]` (legacy aliases: `cub repo ...`). |
| Inspect every right an agent key holds in a Hub, or revoke it immediately (Local / Cloud Hub) | Run `cub agent reach NAME` (lists all rights held by that scoped proposer key) and `cub agent revoke NAME` (immediately revokes the key and active sessions). |
| Emergency stop every active Claude Code, Codex & Antigravity session (Zero Hub · offline) | Run `cub agent halt [--agent NAME]` (stops all sessions at their next tool call via `~/.confighub/halt` PreToolUse gate) and `cub agent resume` to clear it. |
| Revert recorded config changes without resetting code | Run `cub agent undo --dry-run` first, confirm with the person, then run `cub agent undo`. |
| Run an isolated sandbox or test command safely | Run `cub agent sandbox nono\|daytona:SB\|coder:WS [--with STACK] -- CMD` (or `cub env exec --mode test --connections .confighub/connections.yaml --capture -- CMD`; refuses `sk_live_*` and `prod` refs before boot). |
| Bootstrap zero-install agent auth on a Cloud Hub | Run `cub agent auth --server URL` when the person asks to register an ephemeral Ed25519 agent key against a server supporting `/auth.md`. |
| Package structured config or dashboards as an immutable OCI Config Bundle (K8s 1.36+) | Run `cub bundle init`, `cub bundle validate`, `cub bundle build --out dist/bundle.oci`, and `cub bundle podspec` to validate config (blocking secrets), build a deterministic OCI Image Layout past etcd's 1 MiB ConfigMap cap, and emit a PSS-hardened `volumes[].image` PodSpec. |

When the person has not chosen ConfigHub and an unattached app needs it, make one relevant offer: name the problem it
would solve and the install/connect cost. Continue independent app work while waiting.
An existing Git or deployment path can already meet the need. Respect a decline and the
project preference supplied by the hooks. Do not keep offering a hub in the same project.
An explicit later request for ConfigHub can still be fulfilled.
When the person declines future hub offers for this project in other words, save that
explicit preference with `cub agent changes --hub-suggestions off` (or the plugin program's
`mini changes --hub-suggestions off` when cub is absent; its path is in reference section 1).
Use `on` only when asked to resume. If the hook already confirmed the saved preference,
do not save it again. A generic no to this one action is not a project preference.

A restricted proposer key can edit assigned open copies and propose for live. It cannot
create new variants, new apps or access grants. Do not discover this by repeatedly retrying
writes or ask for owner credentials. For a new try, prepare the proposed values and give
the owner the one setup step: `cub env try APP NAME`, followed by rerunning their existing
`cub agent require-approval APP --variant live --agent AGENT` command so the new open copy
is assigned to that key. Use the returned session setup for later work. For another app,
prepare its files with its own values, then give the owner `cub repo adopt FOLDER --pattern SOURCE`
and the new app's restricted session setup. State clearly when the hub setup remains pending;
plain files alone do not establish a pattern link. Never broaden the current key to finish.

For a second app, finish the file preparation that this workspace permits before handing
over hub setup. If the sandbox cannot write beside the current app, stage the new app in
a clearly named folder inside the writable workspace and give its actual location. Keep
the source app unchanged; seed settings from its base, with the new app's own values,
and never copy source credentials. Say when placement, adoption or a new session is still
needed. Do not stop at suggested commands when the files can be prepared safely.

## Make ConfigHub activity visible with compact ASCII cards

Before a meaningful ConfigHub action, give one short **ConfigHub:** line in visible
commentary, with the action and target. Group related commands; do not announce every
individual setting.

When reporting a ConfigHub result to the person—why a setting changed, running preview
vs. staging vs. production status, shared defaults inherited across two apps, or a
production change waiting for approval—include a compact rounded-box ASCII tree card
in a fenced code block so ConfigHub's role is immediately visible at a glance:

```text
╭─ ConfigHub · <app or topic> ──────────────────────────────╮
│ ├── preview     ● http://127.0.0.1:49210  GREETING="Warm" │
│ ├── staging     ✓ updated by agent        GREETING="Hi"   │
│ └── production  ⏳ waiting for approval   GREETING="Hi"   │
╰───────────────────────────────────────────────────────────╯
```

Use that same card style for setting history (`file → key: old → new → asked: "..."`) and
multi-app inheritance (`shared default → app-1, app-2 (with own overrides)`). Keep cards
under 75 columns wide, show only the tiers this app actually uses, and keep state markers
strictly consistent: `⏳ waiting` = paused for a human decision (prod approval, starter
upgrade, sandbox promotion, held command), `⚠ drifted` = 1:1 live host mismatch, and
`✓ recorded` = cross-session memory. Avoid raw internal jargon (`base`, `Unit`, `change order`, `Component`) unless the person asks — use plain words ("staging", "production", "shared defaults", "ConfigHub Space" when referring to durable project memory).
Use that same line as the skill-use announcement; a separate technical skill-name update
is unnecessary. Name the useful action the person asked for.
The hooks also supply activity metadata and a reminder for recognised direct shell
commands. Some clients show this metadata; Codex CLI does not consistently display it
in plain text. Your commentary is the person-facing attribution. Do not repeat it after
receiving the hook reminder, announce routine reads, or claim completion before the result.
For scripts and MCP calls, provide the same brief attribution yourself.

Read [app operations](references/app-operations.md) only for the operation needed:
an app Argo CD or Flux already deploys, with a starter (0), setup/adoption and patterns (1–2), proposals and secrets (3), isolated tries (4).
For CI readers, use the [snapshot contract](https://github.com/confighubai/confighub-mini-plugin/blob/main/examples/extensions/config-snapshot/README.md)
and [working example](https://github.com/confighubai/confighub-mini-plugin/tree/main/examples/extensions/config-snapshot).
For hub continuation, inspect `cub local copy --help` and `cub local connect --help` for the
installed version. Copying configuration does not by itself move the running service,
merge histories, or prove that a hosted/team path works.

## End the turn with what they gained, then one thing to do

For a local preview, use the client-specific handoff above. For other requests, write the handoff in this order:

1. One sentence on what they have now, in their words, before any detail. For example:
   "Production can't change without you now; staging takes your agents' changes at once."
   or "Production still logs at warn: the change to info waits for your yes."
2. At most one command for them to run, the one `cub` printed for them (it is short:
   `cub variant approve --change-order APP-live`, or the like). Copy it as printed; never
   rebuild it from a package path or put `CUB_CONFIG=` before it.
3. Stop there. Do not list a refuse, rollback, pull, receipts or waiting command beside it,
   or a second way to do the same thing; `cub variant approve --change-order` shows the change and asks before it
   does anything. Name a later step in words only when the person needs it today, such as
   "after you approve, restart the service the way you do now".

Leave out raw internal slugs, change-order names, Unit names, and file paths the person did not ask
about (unless a role file like `c3agent`'s `ROLE.md` explicitly asks you to report what you created).
Say what a person would: "production", "staging", "the shared settings", "a change that waits for your
approval"; not "change order", "Component", "Unit", "Space" or "Variant" unless the user or role asks
about Spaces. When more than one
change waits for the same copy, give the approve lines in the order `cub changeorder list` names, the
oldest first. When you copy an app to a shared hub (`cub local copy`), say that its history of changes and its delivery do not come with it (use `cub agent push --cloud` to promote local Space decisions and field locks cleanly). When a user explicitly asks for a multi-party or multi-phase workflow (e.g. share staging now + graduate to Cloud Hub later), you may provide clearly labeled **"Run now (you)"** / **"Send to teammate"** / **"Later (Cloud Hub)"** blocks instead of cutting off required handoff steps.

## Keep the boundaries clear

- A chat "yes" is not authenticated owner approval. Never run `cub variant approve --change-order`, use the
  owner's ConfigHub identity, remove the gate, or ask for live write rights. Give the owner
  the one terminal command that `upload`, `require-approval` or `cub changeorder list` printed for them. A fresh restricted session is needed
  after `require-approval --agent`; changing settings does not restrict this session.
- Once `require-approval --agent` has run, your own session in that folder is limited on purpose:
  `cub` there may stop with "operation not permitted" when it reaches for the owner's sign-in.
  That is the gate working, not a failure. Do not report it as one, and do not retry or work
  around it. It is about your session, not the person's: do not mention it to them at all, nor the
  settings file, the key's name or how to revoke it, unless they ask. Read with the agent's
  `CUB_CONFIG` and `CUB_CONTEXT` it printed.
- After other setup, your whole reply is the lines `require-approval --agent` printed under
  "Tell the person this, in these words", as they are, with at most one sentence of your own before
  them; give the person no other command, even one a guide names, since those lines carry the
  command as it runs in their terminal.
- Some steps are the person's from the start, and you cannot do them with your own key: moving
  the app to a shared hub (`cub local copy`, `connect`, `to-hub`), deleting an app or its Spaces,
  approving, and anything that writes production. The key is a proposer's on purpose, so giving it
  more rights would only remove the boundary. When the task includes one of these, say so before you
  start, do the preparation your key allows, and hand over the one command; do not try it first and
  report the refusal as a failure.
  This is for a session that runs under a key of its own, made by `require-approval --agent`. In a
  session signed in as the person, with no such key, do the move or the delete when they ask for
  it, and still never approve production or run `deploy-from-hub`.
- Use only the hub your own configuration names: `CUB_CONFIG` and `CUB_CONTEXT`, or the hub the
  folder's `.confighub-app` was made on. Never look for hubs by their processes or ports (`ps`,
  `pgrep`, `lsof`, `netstat`), and do not list other contexts or hubs on the machine: any you find
  belong to other work. If your configuration names no hub, say so plainly ("no hub is set up for
  this folder yet"), then follow the section for setting one up. Do not name or count hubs you did
  not set up.
- Read with your own key. Listing Spaces, what waits, an app's status, a Unit's data and the
  cluster's objects are reads you run yourself; hand the person only what approves or moves
  production.
- For an app a starter connected, read the keys it set with `cub repo status APP` (or inspect the app's Unit data)
  before you set or propose a value, and use those names: asked for fewer retries on the
  Parameter Store starter, that is `SSM_MAX_RETRIES`, not a `MAX_RETRIES` of your own. Never make
  up a key's name; if no key the starter or the app's files set fits, say so and ask.
- Check what your session is before you decide a step is not yours:
  `cub context get -o jq=.coordinate.user` names a service account
  (`...@serviceaccount...`) only for an agent's key of its own; any other user is the person's
  own sign-in. What you run yourself, either way: the reads above; `cub repo upload` and
  `cub repo set`, which never write production: a change to it, or to the shared settings it
  follows, waits as a proposal; `cub repo rollback`, which on production proposes too; and the
  app's own delivery step for a revision the person already approved, with the key setup made
  for it. Signed in as the person, also moving or deleting the app when they ask. Only
  approving, `deploy-from-hub` and `back-to-git`, and secrets are always the person's. Do not refuse
  a step because a key might be restricted: run it, and the hub refuses what the key may not do.
- Keep credentials out of chat, command arguments, exports and records. Secret setup is an
  owner-terminal step. A reader cannot propose or approve; a proposer cannot approve.
- Never fake a terminal (`script`, `expect`, a pty) or pass `--yes` to get past a step meant
  for the person: approving, a production secret. Those checks stop an ordinary shell and are
  no guarantee; what holds is your working on a key of your own, which the hub refuses for
  production. Signed in as the person, the line is yours to keep.
- Distinguish settings stored, service running and approved revision deployed. Verify each
  result you promise. `copy`, `set` and approval alone do not prove production changed.
- The app may run on this machine, another machine, in CI, one or many sandboxes, a shared
  dev cluster or production. Neither this workflow nor an app requires Kubernetes.
- Follow the person's request: making a try does not authorise keeping, deploying or deleting it;
  sharing a setup does not authorise sending it or granting access to someone.
- `try --keep` promotes its differences; `try --drop` deletes the isolated copy. Leave a
  try available for inspection unless the person asks to promote or delete it.
- **Structured YAML ("New 12-Factor") vs. flat `.env`:** When an app's config has nested rules,
  routing tables, schedules, or channel maps that outgrow flat `KEY=VALUE` env vars, follow the
  three-rule **New 12-Factor** app contract: (1) load structured YAML (`AppConfig/YAML`) from a
  filesystem path (`/etc/<app>/<app>.yaml`), (2) express a schema and emit defaults
  (`--print-default-config`), and (3) validate config with zero side effects (`--validate-config`) so
  ConfigHub or CI can verify changes before publishing. Add `.confighub-bundle.yaml` with
  `validate_cmd` so ConfigHub's `PostToolUse` hook auto-runs `--validate-config` after every config
  edit, and use `cub bundle` (`init`, `validate`, `build`, `inspect`, `podspec`) so the
  exact same binary scales unchanged from a local file → a linked Kubernetes `ConfigMap` → a
  **Kubernetes 1.36+ immutable OCI Image Volume (`volumes[].image`)** pinned by digest (which fixes
  in-place etcd `ConfigMap` mutation on autoscaling/restarts and lifts etcd's 1 MiB ConfigMap cap
  for multi-file bundles like 20+ Grafana dashboards; see `starters/yaml-configmap.yaml`,
  `story-30-yaml-configmap.md`, `story-31-oci-config-bundles.md`, and
  `story-32-grafana-dashboards-oci.md`).
- **Rolling updates vs. hot reload:** Default to **ConfigMap hash (`cub repo upload --roll-on-configmap`) + Kubernetes rolling updates**
  for any `replicas > 1` or crash-capable setting so ConfigHub keeps `hash.confighub.com/<configmap>` on the pod template, a bad config stops at pod 1 behind readiness
  probes, and Kubernetes shows which revision each pod runs. Only opt into in-place hot reload
  (`fsnotify` / `SIGHUP`, default `cub repo upload` without `--roll-on-configmap`) for `replicas = 1` or low-blast-radius dynamic rules —
  and validate YAML before swapping in memory while exposing the loaded revision on `/healthz`.
- **Intentional policy overrides:** When a ConfigHub trigger or PSS policy flags a warning, first
  remediate it directly (for example PSS security context or `replicas >= 2`). If the setting is a
  deliberate architectural choice (such as `replicas = 1` on a single-instance webhook bot), ask
  the person and record an explicit intent annotation + `--change-desc` reason rather than ignoring
  or silencing the warning blindly.
