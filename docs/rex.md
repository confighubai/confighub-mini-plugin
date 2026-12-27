# ConfigHub + Rex: 3 Demos Covering All 7 Handoff Steps

Run parallel Claude Code, Codex CLI, or Google Antigravity panes in **Rex** — starting with **Plugin (Zero Hub mode)** (single `<7 MB` MIT `cub` binary, no hub, no sign-in) and stepping up seamlessly to full **ConfigHub Cloud Hub** for teams and remote agents.

Live playable videos + timing diagrams for all three demos: **https://confighub.github.io/helm-expt/ai-agents/brief/with/rex.html** · Full 7-step table: [Cross-Agent Context Handoff Scorecard](context-handoff-scorecard.md).

## Demo 1 — Separate Worktrees, Zero Git Conflict *(Plugin — Zero Hub mode · Steps 1, 3, 4, 5)*

1. **Step 1 (Zero context bloat):** Pane 2 edits `checkout/retry_test.go` — the ConfigHub hook stays 100% silent (0 extra tokens, no `HANDOFF.md` loaded).
2. **Step 3 (Intent & rejected choices):** Pane 1 in `wt/flash-sale` tests `RATE_LIMIT=1000` in `.gitignore`d `.env` (hits upstream 429) and chooses `600`. Later, Codex in a separate worktree (`wt/billing-pr`) gets an innocent everyday prompt (*"Add `STRIPE_WEBHOOK_SECRET` for billing PR"*), rebuilds `.env` from `.env.example`, and tries writing `RATE_LIMIT=100` — blocked in **19 ms**, quoting both why `600` was chosen and why `1000` was rejected.
3. **Step 4 (Deterministic cross-harness rules):** The same Go `PreToolUse` hook blocks `fly secrets set ... -a checkout-prod` and emits **OSC 7501** to Rex.
4. **Step 5 (No wrapper lock-in):** Native Claude Code, Codex CLI, and Antigravity inside Rex — one 7 MB MIT binary underneath all three.

## Demo 2 — Mid-Flight Quota Rollover *(Plugin — Zero Hub mode → Cloud Hub · Steps 2, 4, 5)*

1. **Step 2 (Zero `handoff.md` decay):** Claude sets `DB_HOST=localhost:5432` & `RATE_LIMIT=600` (exact verbatim prompt saved in 18 ms), then hits quota mid-flight with no commit and no handoff file.
2. **Steps 2 & 4:** Codex opens cold on the **same folder** and tries resetting `.env` — blocked in **19 ms** (`HELD · OSC 7501`) with Claude's verbatim quote, then updates only `STRIPE_TIMEOUT=30s`.
3. **Step 5:** Antigravity stays synced on the same 7 MB binary and `~/.confighub/agent-changes` ledger.
4. **One-step upgrade:** When ready for prod, `cub auth login && cub agent push --cloud` graduates your local Space and locks into `hub.confighub.com`, auto-carrying Claude's "why", and opens `ChangeOrder co-43`.

## Demo 3 — Concurrent Releases, Team Sharing & Remote Agents *(Full ConfigHub Cloud Hub · Steps 6 & 7)*

1. **Step 6 (`ChangeSet` sequentializing & `403` RBAC):** Your Mac opens `ChangeSet cs-18` raising `replicas: 2 → 4` + `memory: 1Gi`. A remote CI sandbox tries an incompatible `512Mi` tweak (zero Git conflict — different field!) and tries self-approving prod — Cloud Hub holds it behind `cs-18` and returns **`HTTP 403 Forbidden`** (`ServiceAccount` `proposer != approver`).
2. **Step 7 (Local-to-cloud seam):** Bob on another laptop runs `cub unit blame checkout-api` and immediately sees live state, `cs-18`, and your `"Friday sale"` reason without accessing your laptop disk or pasting `.env` in Slack.
3. **One-tap Web GUI approval:** Alice approves `ChangeOrder co-44` on phone or desktop — shipping Release v16 cleanly across all three machines.

## Install `cub` (Zero Hub · MIT · <7 MB) — one command

```sh
curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh
# or Claude Code marketplace:
# claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install cub@confighub
```

Works automatically in Rex, Ghostty, Kitty, and Zellij (`v0.99.104`) — zero extra setup, zero servers required locally. Seed Rex defaults & locks with `cub agent starter rex --dry-run`, play the interactive Rex story (`cub agent story rex`), or launch 3 parallel Rex worktree panes in `/tmp` with `cub agent story 3-agents --setup-only`.

**60-second safe OSC 7501 alert test inside Rex (touches 0 repo files):**
```sh
printf '\033]7501;state=blocked:kind=permission:app=confighub:id=confighub-hold:msg=%s\033\\' "$(printf 'DB_MAX_CONNS locked at 50' | base64 | tr -d '\n')"
sleep 3
printf '\033]7501;state=clear:app=confighub:id=confighub-hold\033\\'
```

---

## Now read more

### Mobile approvals (Android Chrome / iPhone) & Hub commands

<details>
<summary>Show Android/iOS browser approvals, terminal inbox, scoped launcher, and cub local push</summary>

- **Android & iPhone browser approvals:** Open [`hub.confighub.com`](https://hub.confighub.com) (or `cub server local open`) in Android Chrome, iOS Safari, or desktop — no mobile app required. Rex's own mobile companion app is currently iOS/iPadOS only.
- **Terminal approval:** Run `cub changeorder list` to see pending ChangeOrders, then `cub variant approve --change-order` (or `--tui` / `--gui` / `--web`).
- **One-command scoped agent launch:** `cub agent claude --space shop-staging` (or `cub agent codex --space shop-staging`).
- **One-command Local → Cloud promotion:** `cub agent push --cloud` promotes your Space operational memory and locks to `hub.confighub.com`.

</details>

### Optional Rex OSC 7501 & keybinding snippet (`~/.config/rex/init.lua`)

<details>
<summary>Show Rex Lua snippet for OSC 7501 notifications, ChangeOrder triage, config history, and global halt</summary>

See [`examples/attach/rex/init.lua`](../examples/attach/rex/init.lua) for the minimal OSC 7501 listener (`rex.on("osc7501", ...)`). To forward blocked holds to notifications and bind quick `cub` helpers:

```lua
-- Listen for ConfigHub OSC 7501 state=blocked / state=clear holds:
rex.on("osc7501", function(pane, ev)
  if ev and ev.app == "confighub" and ev.state == "blocked" then
    rex.notify({
      title = "ConfigHub hold · " .. ((pane and pane.title) or "agent"),
      body  = ev.msg or "Config write paused for review",
    })
  end
end)

-- Optional quick helpers (terminal pane commands):
--   cub changeorder list                                  # inspect pending prod ChangeOrders
--   cub variant approve --change-order BASE/ORDER --tui   # interactive terminal approval
--   cub agent changes --card && cub agent why <KEY>       # recall recent changes & reasons
--   cub agent halt                                        # stop every hooked agent at next tool call
--   cub agent resume                                      # resume all hooked agents
```

To resume halted agents from any pane: `cub agent resume` (or `rm -f ~/.confighub/halt`).

</details>

### How the alert signal works (OSC 7501)

<details>
<summary>Show OSC 7501 wire format and opt-out switch</summary>

Whenever a `PreToolUse` hold fires, ConfigHub writes a standard **OSC 7501** status sequence directly to `/dev/tty` (never `stdout` or `stderr`, credential-scrubbed, capped at 120 characters). Headless CI without a TTY is a silent no-op, and `CUB_MINI_OSC7501=0` turns it off.

- **Blocked:** `\x1b]7501;state=blocked:kind=permission:app=confighub:id=confighub-hold:msg=<base64>\x1b\\`
- **Cleared (on next prompt):** `\x1b]7501;state=clear:app=confighub:id=confighub-hold\x1b\\`

Full schema and open wire formats: [Open Agent Config Intent Record & OSC 7501 Spec](intent-record-spec.md).

</details>
