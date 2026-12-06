# Build & deploy your first app (with staging, preview, and gated production)

Build a new app with your coding agent without juggling fiddly `.env` files, worrying about agents breaking live settings, or locking yourself into one host. Start with the app you want: ask **“Build a small Node app for my neighborhood market listening on 127.0.0.1. Give it a heading I can change in .env, run it locally and give me the link.”** Open the page. When you want to compare two headings, ask for a preview you can reopen tomorrow. ConfigHub keeps that preview, helps a fresh chat find it, lets your agent build and stage while **you approve and deliver** to any service in your terminal, and makes it easy to go back anytime ([Learn step by step](../learn.md) · [Try a running preview](existing-app.md#run-a-preview-of-my-app)).

## If you want staging and production from the start

1. **Install the plugin** ([README](../../README.md#install)) and open a fresh `claude` session in an empty Git folder:
   ```sh
   mkdir greeter && cd greeter && git init -q && claude
   ```
2. **Ask for your app with “using ConfigHub”:**
   ```text
   Build me a small web service using ConfigHub, with a health endpoint, a configurable greeting, and a staging and a production setup.
   ```
3. **Review the starting settings** when you want production to use them. Paste the exact approval command Claude gives you into your own terminal, check the values and decide. You can try the preview while the order waits.
4. **Commit your app** along with `.confighub-app`.

From the next session onward, you don’t need to say “using ConfigHub”—sessions in this folder automatically run on the app’s scoped agent key ([how ordinary requests work](../agent-workflow.md)).

---

## Try a preview & change settings later

### Changing the app later

Ask Claude for changes in plain words:

1. **Test in a running preview first:**
   ```text
   Try a warmer greeting in preview and show me what the running app serves.
   ```
   `staging` and `live` stay untouched while you inspect the local preview URL.
2. **Promote to staging & propose for production:**
   Ask Claude to make the change the shared default (or edit files normally—Claude uploads via `cub repo upload`).
   - **`staging`** takes shared changes immediately (unless `.env.staging` overrides that key).
   - **`live` (production)** waits until you run `cub variant approve --change-order` in your own terminal (`cub changeorder list` lists pending orders).
   - **Overrides win:** Any key set explicitly in `.env.production` stays production’s own unless `.env.production` itself is updated.
   - **Refusals are remembered:** `cub variant approve --change-order APP-base/ORDER --reject --note "WHY"` blocks the change and warns future agent sessions why that value was rejected.

## A second app from the first

**You** choose a greeting to share. **Your agent** makes it the shared default, then checks what both apps serve in staging. **Your colleague can also fork your app** the exact same way—customizing their own overrides with reasons while still taking your future updates without losing their changes ([Colleague fork walkthrough](../../examples/walkthroughs/story-02-keep-your-changes.md)). In the greeter session, ask **“Make the preview greeting our shared default for welcoming visitors. Put it in staging and show me what the greeter serves there.”**

From the folder that **contains** the greeter repo, create a sibling folder and start a fresh Claude Code session:

```sh
mkdir catalog && cd catalog && git init -q && claude
```

Ask **“Build a small catalog service using greeter’s ConfigHub setup. Let it inherit the greeting. Run catalog with its staging settings and show me the response.”** Look for the same greeting the greeter served.

- Claude runs `cub repo adopt catalog --pattern greeter`.
- `catalog` inherits `greeter`’s shared settings and reasons immediately in staging, keeps its own app-specific settings separate, and requires its own production approval.
- Later improvements on `greeter` can flow to `catalog` via `cub repo upgrade greeter-base/app` ([walkthrough with every command](../../examples/walkthroughs/story-18-dev-intent.md)).

If you already have the catalog app and a settings file such as `.env`, open that folder and run `cub repo adopt . --pattern greeter` to link it. In an empty folder, use the request above to build the app first.

## Deploy to any service easily (and go back anytime)

Once your app works locally, connect a real host target—no clicking through fiddly env-variable screens on every cloud dashboard, and you can migrate across services later keeping your config:

- **Vercel:** [Next.js on Vercel](../nextjs-on-vercel.md) · [Vercel walkthrough](../../examples/walkthroughs/starter-vercel.md)
- **Fly.io:** [Rails on Fly](../rails-on-fly.md)
- **Heroku (or moving off Heroku):** [An app on Heroku](../heroku.md) · [Heroku walkthrough](../../examples/walkthroughs/starter-heroku.md)
- **Unikraft Cloud:** [Unikraft walkthrough](../../examples/walkthroughs/starter-unikraft.md)
- **Kubernetes / Argo CD / Flux:** [GitOps app guide](gitops-app.md)

**Need to go back?** Run `cub agent undo` to revert only config edits while leaving your code untouched, refuse any pending production change with `cub variant approve --change-order BASE/ORDER --reject`, or export plain files and remove ConfigHub anytime ([Going back](going-back.md)).

## What it takes & what you have

- **Zero Hub vs. terminal CLI:** In Zero Hub (plugin-only), use the 6 Claude slash commands (`/confighub:why`, `/confighub:changes`, `/confighub:help`, `/confighub:inventory`, `/confighub:staging`, `/confighub:to-hub`) — no separate `cub` install needed. To run `cub ...` commands in your terminal, install the real, up-to-date `cub` CLI (`v0.11+`, `curl -fsSL https://hub.confighub.com/cub/install.sh | sh` — or answer `y` to `Install ConfigHub open source tools? [y/N]` when prompted).
- **Hub choice — Cloud Hub (universal) vs. optional offline Local Hub:** **Cloud Hub** (`hub.confighub.com` or [self-hosted Helm](../self-hosted-helm.md) via `cub auth login`) is the universal next step after Zero Hub and works identically across **macOS (Apple Silicon & Intel), Linux, sandboxes, and `c3agent` pods**. On **Apple Silicon Macs**, you can also use the optional offline **Local Hub** via official **`confighub/cub-server`** (`cub plugin install confighub/cub-server && cub server local up` — or `/confighub:staging` / `cub local start`, OSS, zero account, zero Docker, loopback `127.0.0.1`, stored in `~/.confighub/local`, **~125 MB download; ~490 MB on disk after first start including download cache**; [details](../install-mini.md#the-current-release)). Setup writes `.claude/settings.local.json` (auto-excluded from Git) to bind the staging-only key, enable Claude Code’s sandbox (`autoAllowBashIfSandboxed: false` by default so Bash confirmation prompts stay on), and deny agent reads of `~/.confighub/keys`.
- **Files vs. hub after approval:** Your repo’s `.env` stays untouched when you approve production changes; use `cub secret pull` if you want to write the approved hub copy back to files. Both **approval** (`cub variant approve --change-order BASE/ORDER`) and **delivery** (`cub repo deliver`) to Vercel, Fly, Heroku, or Unikraft are person steps in your own terminal, and rolling back production is also approval-gated.
- **Connecting real deployment:** Local setup prepares hub copies and local runs; connect delivery when deploying to a cloud host, VM, or cluster ([where the app runs](../agent-workflow.md#where-the-app-runs) · [verify live state](../approvals.md#verify-the-result)).

**Inspect anytime:**
- In Claude Code: `/confighub:why GREETING` (every change, prompt, and agent rationale).
- In Terminal: `cub repo status APP` or `cub agent why GREETING` (who changed, why, and current status).

Next steps: [Your first hour](../../examples/walkthroughs/story-13-first-hour.md) · [`cub mini` tour](../../examples/walkthroughs/tool-cub-mini.md) · [Add Postgres/Redis/S3](../from-plugin-to-confighub.md#a-service-the-app-needs) · [Live secrets agents can't read](../from-plugin-to-confighub.md#a-secret-for-live-that-no-agent-can-read) · [Move to a shared team hub](../from-plugin-to-confighub.md#step-3-your-organizations-confighub) · [Going back / recovery](going-back.md) · [Glossary](../README.md#words).

---

<details>
<summary><strong>Under the hood: what the agent runs during Step 2</strong></summary>

1. Writes the app and `.env` (shared), `.env.staging`, and `.env.production`.
2. Uses your signed-in **Cloud Hub** (`hub.confighub.com` or self-hosted Helm—universal across macOS, Linux, sandboxes, and `c3agent` pods) if already authenticated, or runs `cub local start` (which delegates to official `confighub/cub-server`'s `cub server local up`, optional offline mode on Apple Silicon Macs) if no hub is running.
3. Runs `cub repo adopt`, creating `APP-base`, `APP-staging`, and `APP-live` plus baseline `pattern-web` rules (such as rejecting secret-shaped values in plain settings; separate from optional [starters](../starters.md)).
4. Runs `cub agent require-approval APP --variant live --agent APP-agent --try preview`, creating the preview slot and scoping the folder's agent key.
5. Prints the exact `cub variant approve --change-order APP-base/adopt` command for your terminal. Until you approve, `cub secret pull`, `pull-key`, and `deploy-from-hub` refuse production delivery.
</details>

<details>
<summary><strong>Troubleshooting (<code>cub: command not found</code>, restarts, secrets, Linux)</strong></summary>

- **`cub: command not found`:** In Zero Hub (plugin-only), use the 6 Claude slash commands (`/confighub:why`, `/confighub:changes`, `/confighub:help`, `/confighub:inventory`, `/confighub:staging`, `/confighub:to-hub`). To run `cub ...` commands in your terminal, install the real `cub` CLI (`curl -fsSL https://hub.confighub.com/cub/install.sh | sh` — see [docs.confighub.com](https://docs.confighub.com)) or answer `y` when prompted `Install ConfigHub open source tools? [y/N]`.
- **Hub stopped after reboot:** Type `/confighub:staging` in Claude Code in the app folder (or ask the agent to start the hub); all data and pending orders persist.
- **Agent wrote a bash setup script or asked for login:** Confirm the plugin is active with `claude plugin list`, start a fresh session, and include `"using ConfigHub"` in your prompt.
- **`reads no settings adopt can find`:** Ask the agent to move configurable values into `.env` (or rename custom env files like `api.env` to `.env`).
- **Missing value in `live`:** Shared `.env` values reach `live` only after `cub variant approve --change-order APP-base/adopt` (check `cub changeorder list`).
- **Passwords / tokens skipped:** Use `cub secret set APP KEY --variant live --change-desc "WHY"` in your own terminal.
- **Alpine Linux:** Requires glibc; Alpine (`musl`) is unsupported ([install details](../install-mini.md)).
</details>
