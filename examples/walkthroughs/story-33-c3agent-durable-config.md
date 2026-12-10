<!-- walkthrough
id: story-33-c3agent-durable-config
starts_with: plugin
story: "33. Keep c3agent workstreams from undoing each other's config (Zero Hub → Cloud Hub)"
needs: [ConfigHub plugin (Zero Hub v0.99.63), existing c3agent image or repo]
budget_seconds: 180
-->
# Keep `c3agent` Workstreams From Undoing Each Other’s Config

On **Monday**, a `c3agent` workstream in Slack bumps `TIMEOUT=30` (or `CACHE=on`) to survive a traffic spike. On **Thursday**, a fresh workstream spins up in a new pod to clean up the service—it has zero memory of Monday’s Slack thread, sees the setting looks odd, and quietly reverts it or runs a direct production CLI command.

Drop ConfigHub’s ~7 MB MIT Claude Code plugin (**Zero Hub `v0.99.63`**, zero server, zero Postgres, zero network calls) into a `c3agent` workstream—**starting on the existing Docker image with zero `Dockerfile` changes**—so every config edit records *what changed + why*, Claude’s `PreToolUse` hook stops silent reverts and direct prod commands before they run, and teams can optionally add out-of-band `cub variant approve --change-order` later.

## Quick start

You need: an existing `c3agent` workstream (or test repo) and the MIT ConfigHub plugin (**`v0.99.63`**, zero server).

| | By hand | Ask your agent |
|---|---|---|
| Try on existing `c3agent` image | Add `.claude/settings.json` enabling `confighub@confighub` with `CUB_MINI_MODE=team` (step 1) | "Enable the ConfigHub plugin in `.claude/settings.json` with `CUB_MINI_MODE=team` for this repo." |
| Test Monday → Thursday undo guard | Change `.env` in session 1, then try to revert it in a fresh session (step 2) | "Check why `TIMEOUT` changed before reverting `.env`." |
| Inspect config history anytime | Run `cub agent changes` or `/confighub:why TIMEOUT` (step 3) | "Show every recorded config change and reason in this workstream." |
| Optional: add hard prod approvals | Give the pod a scoped non-prod `cub` key; human runs `cub variant approve --change-order` (step 4) | "Propose the production change to ConfigHub and show the `cub variant approve --change-order` command." |

Without ConfigHub: `c3agent` pods are disposable and Slack threads don’t give the next Claude session a structured config memory or a pre-write stop before it reverts an earlier fix or runs a production command.

## Deeper dive

<details>
<summary>Show the full walkthrough (test on existing image first, optional Dockerfile bake-in later)</summary>

## Human

### What you need

- Any existing `c3agent` setup or Linux container running Claude Code (no image rebuild required to test)
- ConfigHub Zero-Hub MIT plugin (`v0.99.63`, ~7 MB gzipped per platform, zero server, zero Postgres)
- Optional (only when you want server-side production gates): a Cloud or VPC Hub (`hub.confighub.com` or self-hosted Helm)

### Clean boundary: `c3agent` vs. ConfigHub

- **`c3agent` owns:** Slack threads, workstreams, pods, git worktrees, and live task coordination.
- **ConfigHub Zero Hub owns:** Recording *what config value changed and why* (`<workDir>/.confighub/agent-changes`) and enforcing Claude Code’s `PreToolUse` undo and production-command holds (~20 ms locally, zero daemon, zero code changes inside `c3agent`).
- **ConfigHub Cloud Hub (optional later):** Hard server-side approvals (`cub variant approve --change-order`) so a casual `"yes"` in Slack never replaces an out-of-band production gate.

### Steps

1. **Test on the existing `c3agent` Docker image first (zero `c3agent` code or `Dockerfile` changes):**
   Commit a 1-file `.claude/settings.json` in a test repo (or mount the plugin directory into a workstream volume) with `CUB_MINI_MODE=team` (no transcript backfill, strict prod command holds, zero telemetry):
   <!-- run: c3agent-settings -->
   ```sh
   mkdir -p ~/c3agent-demo/workstream/.claude && cd ~/c3agent-demo/workstream
   cat > .claude/settings.json <<'EOF'
   {
     "extraKnownMarketplaces": {
       "confighub": {
         "source": { "source": "github", "repo": "confighubai/confighub-mini-plugin" }
       }
     },
     "enabledPlugins": { "confighub@confighub": true },
     "env": {
       "CUB_MINI_MODE": "team",
       "CUB_MINI_RECORD_IN_REPO": "1"
     }
   }
   EOF
   cat .claude/settings.json
   ```

2. **Reproduce the Monday → Thursday workstream scenario:**
   - **Monday workstream:** Ask in Slack to set `TIMEOUT=30` in `.env` for a traffic spike. The plugin records `TIMEOUT: 10 → 30` with the exact request inside `.confighub/agent-changes` on the workstream volume.
   - **Thursday workstream (fresh pod / fresh thread):** Ask to clean up defaults in `.env`. Before Claude overwrites `TIMEOUT`, the `PreToolUse` hook stops the edit and quotes Monday’s reason back to the agent so it asks instead of silently reverting it.
   <!-- run: c3agent-monday-env -->
   ```sh
   cd ~/c3agent-demo/workstream
   printf 'TIMEOUT=30\nCACHE=on\n' > .env
   cat .env
   ```

3. **Keep config memory attached to the workstream (or commits) across pod restarts:**
   The plugin stores its local journal in `${CUB_CONFIG:-$HOME/.confighub}/agent-changes`. Inside ephemeral `c3agent` pods, either symlink `${CUB_CONFIG:-$HOME/.confighub}/agent-changes` to `<workspace>/work/.confighub/agent-changes` on the mounted workstream volume (the pattern used by a `c3agent` role wrapper), or set `CUB_MINI_RECORD_IN_REPO=1` so redacted `.cub-mini/changes/*.record` files travel with git commits across completely separate pods.

4. **Optional — add hard production approvals when a team connects a Cloud Hub:**
   Keep live production credentials out of the pod and give the workstream only a scoped non-production `cub` token. Staging updates apply immediately; production changes wait until a human approves out of band:
   <!-- run: c3agent-approve -->
   ```sh
   cub changeorder list
   # After reviewing the exact diff and reason:
   # cub variant approve --change-order BASE/ORDER
   ```

5. **Optional — only after testing on the existing image, bake the plugin into `Dockerfile`:**
   If you want every non-bare `c3agent` workstream to get the plugin offline with zero marketplace fetch, download `confighubai/confighub-mini-plugin@v0.99.63` in `Dockerfile`, verify `confighub-linux-{arm64,amd64}.gz` against `SHA256SUMS`, unpack into `/usr/local/lib/confighub-plugin`, and pass `--plugin-dir /usr/local/lib/confighub-plugin` (with `C3_DISABLE_CONFIGHUB_PLUGIN=1` as an instant kill switch):
   <!-- run: c3agent-dockerfile-optional -->
   ```sh
   cd ~/c3agent-demo
   cat > Dockerfile.snippet <<'EOF'
   ARG CONFIGHUB_PLUGIN_VERSION=v0.99.63
   # Pin the exact arm64/amd64 digests from the v0.99.63 release SHA256SUMS
   ARG CONFIGHUB_PLUGIN_SHA256_ARM64=591d7fa813b31b12d06890eec680309b5c4fbe9e3c49189543b291dc5dcac54c
   ARG CONFIGHUB_PLUGIN_SHA256_AMD64=fd3dc2c5d9951cb2358ed0b757c59bb6e5414316848e90ddf6bee2db01212f41
   RUN set -eux; \
     arch="$(dpkg --print-architecture)"; \
     case "$arch" in arm64) sum="$CONFIGHUB_PLUGIN_SHA256_ARM64" ;; amd64) sum="$CONFIGHUB_PLUGIN_SHA256_AMD64" ;; *) exit 1 ;; esac; \
     tmp="$(mktemp -d)"; \
     curl -fsSL "https://github.com/confighubai/confighub-mini-plugin/archive/refs/tags/${CONFIGHUB_PLUGIN_VERSION}.tar.gz" | tar -xz -C "$tmp" --strip-components=1; \
     mkdir -p /usr/local/lib/confighub-plugin && cp -a "$tmp/plugins/confighub/." /usr/local/lib/confighub-plugin/; \
     cd /usr/local/lib/confighub-plugin/bin && echo "${sum}  confighub-linux-${arch}.gz" | sha256sum -c -; \
     gzip -dc "confighub-linux-${arch}.gz" > "confighub-linux-${arch}" && chmod 0755 confighub "confighub-linux-${arch}"
   EOF
   grep -q "sha256sum -c" Dockerfile.snippet && echo "Optional c3agent Dockerfile snippet ready"
   ```

6. **Verify the test workspace is ready:**
   <!-- run: c3agent-verify -->
   ```sh
   cd ~/c3agent-demo/workstream
   test -f .claude/settings.json && test -f .env && echo "c3agent Zero-Hub test repo ready"
   ```

### Undo it

Delete `.claude/settings.json` (or `~/c3agent-demo`). No `c3agent` code, cluster state, or remote hub was modified.

## Agent

When operating inside a `c3agent` workstream with ConfigHub enabled:

- Test with `.claude/settings.json` (or a mounted plugin directory) on the existing image before proposing `Dockerfile` changes.
- Keep live Slack chatter, heartbeats, and workstream state in `c3agent`—never put them in ConfigHub.
- Never run a Local Hub Postgres instance inside a Linux `c3agent` pod; use the MIT Zero-Hub plugin locally and point `cub` at a Cloud or VPC Hub over HTTPS when server-side approvals are needed.
- Treat a Slack `"yes"` message as conversation context only—surface the exact `cub variant approve --change-order BASE/ORDER` command for the human owner.

## Testing

<!-- agent-task: c3agent-durable-config -->
> Set up a zero-Dockerfile-change test workspace in ~/c3agent-demo/workstream with .claude/settings.json (CUB_MINI_MODE=team), a sample .env, and an optional SHA-256-verified v0.99.63 Dockerfile.snippet.
<!-- agent-check c3agent-durable-config: test -f ~/c3agent-demo/workstream/.claude/settings.json && test -f ~/c3agent-demo/workstream/.env && grep -q "sha256sum -c" ~/c3agent-demo/Dockerfile.snippet -->
<!-- next-step boundary=same-tier: wire Google AX sandboxes with Zero Hub + Gateway fencing | Your c3agent workstreams can now test Zero-Hub config memory and undo guards on the existing image. Want to see the same pattern in Google AX sandboxes in Story 34? -->

This proves: a `c3agent` workstream can test Zero-Hub config memory, silent-undo holds, and strict production command blocks on the existing Docker image in 2 minutes (~7 MB MIT client binary, zero Postgres, zero `c3agent` code changes) before deciding whether to bake it in or add Cloud Hub `cub variant approve --change-order` gates.

</details>
