# ConfigHub + Rex

Run parallel Claude Code or Codex panes in **Rex** — when one agent tries to undo another's config, ConfigHub stops it in ~20 ms, flags the pane, and lets you approve production from your phone or desktop.

![ConfigHub + Rex 20-second demo: checkout-api flash-sale collision caught in 19 ms, OSC 7501 alert, and ConfigHub Web GUI approval](assets/rex-live-catch.svg)

## What happens (20 seconds)

1. **Pane 1** scales `checkout-api` from `2 → 4` replicas for Friday's flash sale and opens prod `ChangeOrder co-42`.
2. **Pane 4** adds `STRIPE_WEBHOOK_TIMEOUT=30s` from a stale worktree (`replicas: 2`) — blocked in **19 ms** before anything deploys.
3. **Rex** flags Pane 4 (`Activity: 1 blocked`) and alerts your phone; **ConfigHub Web GUI** shows the exact `2 → 4` diff.
4. **Pane 4** keeps `replicas: 4` and updates only the timeout; one tap approves prod.

## Install (one command)

```sh
claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
```

Works automatically in Rex, Ghostty, Kitty, and Zellij (`v0.99.53+`) — zero extra setup, zero servers required locally.

---

## Now read more

### Mobile approvals (Android Chrome / iPhone) & Hub commands

<details>
<summary>Show Android/iOS browser approvals, terminal inbox, and scoped launcher</summary>

- **Android & iPhone browser approvals:** Open [`hub.confighub.com`](https://hub.confighub.com) (or `cub server local open`) in Android Chrome, iOS Safari, or desktop — no mobile app required. Rex's own mobile companion app is currently iOS/iPadOS only.
- **Terminal inbox:** Run `cub inbox list` to see pending ChangeOrders waiting on you or your Groups, then `cub variant approve --change-order`.
- **One-command scoped agent launch:** `cub agent run claude --agent bot` (or `cub agent run codex --agent bot`).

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
