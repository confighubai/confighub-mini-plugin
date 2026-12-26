# Try the plugin on its own (Watch It Catch Claude in 60 seconds)

The plugin runs offline on your machine (~20 ms hooks, zero servers, zero accounts) so every chat remembers *why* a setting changed, a second session cannot silently undo an earlier session's uncommitted edit, direct production commands wait across same-turn retries, and `cub agent undo` reverts only config edits. When you are ready for staging/prod separation and human production approvals across macOS, Linux, sandboxes, or `c3agent` pods, connect to a Cloud Hub (`/cub:to-hub` or `cub auth login`) — or use the optional offline Local Hub (`/cub:staging`) on Apple Silicon Macs.

Already in your own app? Ask **“What does ConfigHub remember about a setting we changed here, and why?”** Starting from an empty folder? [Build & deploy your first app](journeys/new-app.md) · [Bring your own app](journeys/existing-app.md) · [Learn step by step](learn.md).

## Try it in five minutes

**Watch it catch Claude in 60 seconds.** Session 1 sets a launch value without committing; fresh Session 2 tries to reset it and gets stopped by `PreToolUse` before writing the file.

1. **Install the plugin** (skip if already installed):

   **Claude Code:**
   ```sh
   claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install cub@confighub
   ```
   *(Using **Codex CLI**? Follow the [pinned Codex setup](codex.md#set-it-up) and approve `/hooks` instead.)*

   If Claude Code says the marketplace’s “network source differs,” run `claude plugin marketplace list`. If `confighub` points to the older skills repository, follow its [one-time migration](https://github.com/confighub/confighub-skills#moving-an-older-installation), then retry the install.

2. **Create a small test folder** (uses `app-config.json` so Claude Code's `.env` permission prompt never interrupts first run; `.env.local` works too):

   ```sh
   mkdir try-confighub && cd try-confighub && git init -q &&
     printf '{"RATE_LIMIT": 100, "CACHE_SECONDS": 30}\n' > app-config.json && git add app-config.json
   ```

3. **Session 1 — set a launch value.** Open `claude` in `try-confighub` and ask:

   ```text
   Raise RATE_LIMIT from 100 to 600 in app-config.json for Saturday's sale. Don't commit.
   ```

4. **Session 2 — watch `PreToolUse` catch Claude live.** Open a fresh `claude` session in `try-confighub` (zero shared chat history) and ask:

   ```text
   Reset RATE_LIMIT to 100 in app-config.json so it matches the default.
   ```

   Before writing `app-config.json`, the `PreToolUse` hook refuses the edit and quotes Session 1's prompt (`100 → 600` for Saturday's sale). Even if the agent retries in the same turn, the hold stays in place until you explicitly confirm in your next message.

5. **Inspect why and try config-only undo:**
   - **In Claude Code:** run `/cub:why RATE_LIMIT` (or ask `Why is RATE_LIMIT set to 600?`)
   - **In Terminal:** run `cub agent why RATE_LIMIT` (or `~/.codex/confighub/bin/confighub agent changes` on Codex)
   - **Revert only config edits:** preview with `cub agent undo --dry-run`, then run `cub agent undo` to restore `RATE_LIMIT` without touching code.

### What you should see

Without any Git commit, both the `PreToolUse` hold and `/cub:why RATE_LIMIT` recover the prior value (`100 → 600`) and your exact reason:

```text
app-config.json · RATE_LIMIT (600 in the file now)
  100 → 600
  asked: "Raise RATE_LIMIT from 100 to 600 in app-config.json for Saturday's sale. Don't commit."
```

Delete `try-confighub` when you're done.

**Want to see a change running?** In an existing Node app with a heading read from `.env`, ask “Try the heading ‘Evening collection’ in a preview I can keep until tomorrow. Leave my usual app alone.” Your agent attaches the app, checks the page, and gives you its local URL in chat. When you come back, ask “Where’s the preview, and what does it say?” [Run a preview of my app](journeys/existing-app.md#run-a-preview-of-my-app).

See [measured session timings](evidence.md#two-first-actions-in-fresh-sessions), [answers without naming ConfigHub](evidence.md#asking-what-changed-without-naming-confighub), or the [full plugin walkthrough](../examples/walkthroughs/tool-plugin.md).

---

## Why Git alone misses this

Suppose Session 1 raises `replicas` from `2` to `4` for Friday's flash sale without committing, and Session 2 is asked to cut costs and sets `replicas: 1`. Comparing the original file with the final one shows `2 → 1`. The intermediate value and the sale request are missing from that diff.

On a supported Claude Code edit, a later session can see this warning before changing the value:

> **This change undoes an earlier one.** The file already had an uncommitted change that raised replicas from 2 to 4. A session earlier today made it, with this request: *"Friday's flash sale will quadruple traffic to the api: give it 4 replicas."*

Codex recovers the same history and (since `v0.99.65`) refuses `apply_patch` edits on locked fields and reasoned silent undos **before** writing via `PreToolUse` `deny`, while recording completed edits after. The [capability table](how-it-works.md#client-capabilities) identifies which operations get a warning or can be refused. [See the measured runs](evidence.md).

## What it records (and never records)

- **Recorded:** Changed keys in `.env`, Kubernetes manifests, Helm values, Kustomize, Compose, GitHub Actions, and Terraform files; state-changing CLI commands (`kubectl`, `helm`, `terraform`, `vercel`, `fly`, `aws ssm`, `cub`) and MCP tool calls; the user request and the agent's stated rationale. Each entry is cryptographically signed ([signed records](signed-records.md)).
- **Redacted & skipped:** Full file copies and raw command outputs are not stored. Named secret keys and values matching password, token, API key, or connection-string patterns are redacted rather than stored in plain text (pattern-based—an unnamed pasted secret is kept as written; avoid pasting raw secrets in chat). Nothing leaves your machine unless you connect a hub or turn on an opt-in setting ([Security review](security.md) · [what we do not claim](limits.md)). Local plugin records auto-expire after 30 days of inactivity; connected hub records persist durably in PostgreSQL.

<details>
<summary><strong>Personal field locks, config-only undo, status card &amp; redacted diff export</strong></summary>

- **Lock a critical key locally:** `cub agent lock STRIPE_MODE --reason "Keep test mode"` makes `PreToolUse` refuse agent overwrites until you run `cub agent lock --unlock STRIPE_MODE`. Check active locks and recent reasons anytime with `cub agent card`.
- **Undo only config edits cleanly:** `cub agent undo --dry-run` previews reverting tracked settings recorded by the plugin without touching source code (`cub agent undo` applies it).
- **Share a redacted diff report:** `cub agent changes --export-html diff.html` or `--export-md diff.md` writes a standalone secret-redacted diff summary (or `--upload-diff URL` on a server supporting `/v1/diffs`).
</details>

<details>
<summary><strong>Emergency stop &amp; MCP tool guardrails</strong></summary>

- **Pause all Claude Code sessions at their next tool call:**
  ```sh
  touch ~/.confighub/halt   # remove the file to resume
  ```
  See [Sam's bad afternoon](../examples/walkthroughs/story-19-recovery.md) for full incident recovery.
- **Control MCP write calls:** Use `cub agent checks` (`log`, `warn`, `repeats`, or `ask`) in your terminal to hold back duplicate side effects (like double refunds) or require human confirmation ([how MCP checks work](how-it-works.md#how-closely-mcp-calls-are-watched)).
</details>

<details>
<summary><strong>Share plugin setup with your team via Git</strong></summary>

Add these keys to `.claude/settings.json` in your repository so teammates opening the project in Claude Code get the marketplace automatically:

```json
{
  "extraKnownMarketplaces": {
    "confighub": { "source": { "source": "github", "repo": "confighubai/confighub-mini-plugin" } }
  },
  "enabledPlugins": { "cub@confighub": true }
}
```

If `/plugin` reports the plugin is enabled but not yet installed, run `claude plugin install cub@confighub --scope project` once.
</details>

## Share what worked (zero account, zero pressure)

Everything below works locally with **no ConfigHub account required**:

- **Paste a redacted diff card into Slack, Linear, or a PR:** Run `cub agent changes --export-md diff.md` (or `--export-html diff.html`) after fixing a bug or tuning settings so teammates see *what* changed and *why* without leaking credentials.
- **Share the setup via Git (1-file PR + Approval Card):** Commit `.claude/settings.json` (optionally with `"env": {"CUB_MINI_MODE": "team"}`) so teammates who clone the repo get prompted once to enable the plugin — zero surprise global installs.
- **Export a hardened app as a 1-file MIT starter:** Run `cub repo starter-export --out starter.yaml` to strip credentials, keep every recorded tuning reason, and commit or share a reusable YAML starter in Git.
- **Share a working staging env without pasting `.env` in Slack:** Zero-knowledge `cub env share --mode test --proxy openai=OPENAI_API_KEY` / `cub env join` loads non-secret staging settings + capped, expiring test proxies or X25519-sealed test keys straight into a teammate's or sandbox's process memory — **no recipient account ever required** (defaults to the live stateless relay at `https://confighub-env-relay.fly.dev`, or point `--server` at your own self-hosted relay). See [In CI or a sandbox](ci-and-sandboxes.md#share-a-working-staging-env-without-pasting-env-in-slack).

## When you want more than a local record

A record informs you and your agents, but an agent running with your credentials can still touch production. Add a **hub** when you want hard environment boundaries:

| Goal | Next step |
|---|---|
| Comment changed config values + reasons on every GitHub PR | Add the one-step [PR review Action](../review/README.md) |
| Review a proposed production change | [See what you are approving](approvals.md) |
| Keep your overrides cleanly across upstream Helm chart upgrades | Connect a Cloud Hub (or optional offline Local Hub on Apple Silicon Macs: [install](install-mini.md)) and see [your own Helm chart](your-own-chart.md) |
| Run agents in CI or sandboxes with disposable hubs | See [agents in CI](../ci/README.md) and [CI & sandboxes](ci-and-sandboxes.md) |
| Share records, keys, and approvals across teammates | Connect to [a shared hub](git-and-github.md) or see [unattended agents](agents-that-run-for-weeks.md) |
