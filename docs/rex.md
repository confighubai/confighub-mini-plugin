# ConfigHub + Rex: 3 Demos Covering All 7 Handoff Steps

Run parallel Claude Code, Codex CLI, or Google Antigravity panes in **Rex** — starting with **Plugin (Zero Hub mode)** (no hub, no sign-in, no `cub` install) and stepping up seamlessly to full **ConfigHub Cloud Hub** for teams and remote agents.

Live playable videos + timing diagrams for all three demos: **https://confighub.github.io/helm-expt/ai-agents/docs/rex.html** · Full 7-step table: [Cross-Agent Context Handoff Scorecard](context-handoff-scorecard.md).

## Demo 1 — Separate Worktrees, Zero Git Conflict *(Plugin — Zero Hub mode · Steps 1, 3, 4, 5)*

1. **Step 1 (Zero context bloat):** Pane 2 edits `checkout/retry_test.go` — the ConfigHub hook stays 100% silent (0 extra tokens, no `HANDOFF.md` loaded).
2. **Step 3 (Intent & rejected choices):** Pane 1 in `wt/flash-sale` tests `RATE_LIMIT=1000` in `.gitignore`d `.env` (hits upstream 429) and chooses `600`. Later, Codex in a separate worktree (`wt/billing-pr`) gets an innocent everyday prompt (*"Add `STRIPE_WEBHOOK_SECRET` for billing PR"*), rebuilds `.env` from `.env.example`, and tries writing `RATE_LIMIT=100` — blocked in **19 ms**, quoting both why `600` was chosen and why `1000` was rejected.
3. **Step 4 (Deterministic cross-harness rules):** The same Go `PreToolUse` hook blocks `fly secrets set ... -a checkout-prod` and emits **OSC 7501** to Rex.
4. **Step 5 (No wrapper lock-in):** Native Claude Code, Codex CLI, and Antigravity inside Rex — one 7 MB MIT binary underneath all three.

## Demo 2 — Mid-Flight Quota Rollover *(Plugin — Zero Hub mode → Cloud Hub · Steps 2, 4, 5)*

1. **Step 2 (Zero `handoff.md` decay):** Claude sets `DB_HOST=localhost:5432` & `RATE_LIMIT=600` (exact verbatim prompt saved in 18 ms), then hits quota mid-flight with no commit and no handoff file.
2. **Steps 2 & 4:** Codex opens cold on the **same folder** and tries resetting `.env` — blocked in **19 ms** (`HELD · OSC 7501`) with Claude's verbatim quote, then updates only `STRIPE_TIMEOUT=30s`.
3. **Step 5:** Antigravity stays synced on the same 7 MB binary and `~/.confighub/agent-changes` ledger.
4. **One-step upgrade:** When ready for prod, `confighub repo adopt && cub local push` installs real `cub` + `server` plugin, auto-carries Claude's "why", and opens `ChangeOrder co-43` in `hub.confighub.com`.

## Demo 3 — Concurrent Releases, Team Sharing & Remote Agents *(Full ConfigHub Cloud Hub · Steps 6 & 7)*

1. **Step 6 (`ChangeSet` sequentializing & `403` RBAC):** Your Mac opens `ChangeSet cs-18` raising `replicas: 2 → 4` + `memory: 1Gi`. A remote CI sandbox tries an incompatible `512Mi` tweak (zero Git conflict — different field!) and tries self-approving prod — Cloud Hub holds it behind `cs-18` and returns **`HTTP 403 Forbidden`** (`ServiceAccount` `proposer != approver`).
2. **Step 7 (Local-to-cloud seam):** Bob on another laptop runs `cub unit blame checkout-api` and immediately sees live state, `cs-18`, and your `"Friday sale"` reason without accessing your laptop disk or pasting `.env` in Slack.
3. **One-tap Web GUI approval:** Alice approves `ChangeOrder co-44` on phone or desktop — shipping Release v16 cleanly across all three machines.

## Install Plugin (Zero Hub mode) — one command

```sh
claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
```

Works automatically in Rex, Ghostty, Kitty, and Zellij (`v0.99.59`) — zero extra setup, zero servers required locally.

---

## Now read more

### Mobile approvals (Android Chrome / iPhone) & Hub commands

<details>
<summary>Show Android/iOS browser approvals, terminal inbox, scoped launcher, and cub local push</summary>

- **Android & iPhone browser approvals:** Open [`hub.confighub.com`](https://hub.confighub.com) (or `cub server local open`) in Android Chrome, iOS Safari, or desktop — no mobile app required. Rex's own mobile companion app is currently iOS/iPadOS only.
- **Terminal approval:** Run `cub changeorder list` to see pending ChangeOrders, then `cub variant approve --change-order` (or `--tui` / `--gui` / `--web`).
- **One-command scoped agent launch:** `cub agent run claude --agent bot` (or `cub agent run codex --agent bot`).
- **One-command Local → Cloud promotion:** `cub local push` copies your Local Hub apps to `hub.confighub.com` and links both hubs automatically.

</details>

### Optional Rex keybindings (`~/.config/rex/init.lua`)

<details>
<summary>Show 40-line Rex Lua snippet for ChangeOrder picker, config history, and global halt</summary>

Bind ChangeOrder triage (`Cmd+Shift+C`), config history (`Cmd+Shift+W`), and global emergency halt across all panes (`Cmd+Shift+X`):

```lua
local rex = require("rex")

local function run_in_pane(cmd)
  local pane = rex.pane.current()
  if pane then pane:send_text(cmd .. "\n") end
end

local function pick_changeorder()
  local raw = rex.exec({ "cub", "changeorder", "list", "-o", "json" })
  local orders = rex.json.decode(raw or "[]") or {}
  local items = {}
  for _, co in ipairs(orders) do
    local ref = (co.space and (co.space .. "/" .. co.slug)) or co.slug or co.id
    table.insert(items, { label = ref .. "  " .. (co.description or ""), value = co })
  end
  if #items == 0 then return rex.ui.notify("ConfigHub: no pending ChangeOrders") end
  rex.ui.pick({ title = "Pending ChangeOrders", items = items }, function(sel)
    if not sel then return end
    local co = sel.value
    local ref = (co.space and (co.space .. "/" .. co.slug)) or co.slug
    rex.ui.pick({
      title = "Action for " .. ref,
      items = {
        { label = "Approve  (cub variant approve --change-order " .. ref .. ")", value = "approve" },
        { label = "Reject   (cub variant approve --change-order " .. ref .. " --reject)", value = "reject" },
        { label = "Open Local Hub Web GUI  (cub server local open)", value = "gui" },
      },
    }, function(act)
      if not act then return end
      if act.value == "approve" then
        run_in_pane("cub variant approve --change-order " .. ref)
      elseif act.value == "gui" then
        run_in_pane("cub server local open")
      else
        run_in_pane('cub variant approve --change-order ' .. ref .. ' --reject --note "Rejected in Rex"')
      end
    end)
  end)
end

rex.key.bind("cmd+shift+c", pick_changeorder)
rex.key.bind("cmd+shift+w", function() run_in_pane("cub agent changes && confighub agent why") end)
rex.key.bind("cmd+shift+x", function()
  rex.exec({ "sh", "-c", "confighub agent halt 2>/dev/null || touch ~/.confighub/halt" })
  rex.ui.notify("ConfigHub: halted all hooked agents (~/.confighub/halt)")
end)
```

To resume halted agents from any pane: `rm -f ~/.confighub/halt`.

</details>

### How the alert signal works (OSC 7501)

<details>
<summary>Show OSC 7501 wire format and opt-out switch</summary>

Whenever a `PreToolUse` hold fires, ConfigHub writes a standard **OSC 7501** status sequence directly to `/dev/tty` (never `stdout` or `stderr`, credential-scrubbed, capped at 120 characters). Headless CI without a TTY is a silent no-op, and `CUB_MINI_OSC7501=0` turns it off.

- **Blocked:** `\x1b]7501;state=blocked:kind=permission:app=confighub:id=confighub-hold:msg=<base64>\x1b\\`
- **Cleared (on next prompt):** `\x1b]7501;state=clear:app=confighub:id=confighub-hold\x1b\\`

Full schema and open wire formats: [Open Agent Config Intent Record & OSC 7501 Spec](intent-record-spec.md).

</details>
