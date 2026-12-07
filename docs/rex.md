# ConfigHub + Rex

Run parallel Claude Code or Codex panes in **Rex** and get live Activity Mode badges and alerts whenever ConfigHub pauses a conflicting config edit or production deploy.

Works out of the box in `v0.99.53+` (and in Ghostty, Kitty, and Zellij) — no extra daemon, no accounts, and nothing to configure.

![ConfigHub + Rex 20-second demo: checkout-api flash-sale collision caught in 19 ms, OSC 7501 alert, and ConfigHub Web GUI approval](assets/rex-live-catch.svg)

> **On Android or iPhone?** Interactive ChangeOrder approvals work in **any mobile browser** (Chrome on Android, Safari on iOS) at [`hub.confighub.com`](https://hub.confighub.com) — no mobile app required. Rex's native mobile client is currently iOS/iPadOS only; desktop OSC 7501 badges work on macOS and Linux (Rex, Ghostty, Kitty, Zellij).

## 20-Second Real-World Example: Black Friday `checkout-api` Collision

Four parallel agents are working on `checkout-api` across four Rex panes (or four git worktrees):

1. **Pane 1 scales checkout for the sale (0–4s).** You tell Claude Code:
   `"Scale checkout-api from 2 to 4 replicas for Friday's flash sale. Propose prod."`
   Staging updates to 4 replicas immediately, `ChangeOrder co-42` opens for production, and ConfigHub records the reason plus the session's automatic return address (`CONFIGHUB_AGENT=claude-macbook-550e8400`).
2. **Pane 4 collides from a stale worktree (4–11s).** While you are focused on Pane 2 (unit tests) or away from your laptop, Pane 4 is asked:
   `"Add STRIPE_WEBHOOK_TIMEOUT=30s and deploy checkout-api."`
   Its stale worktree still says `replicas: 2`. Applying it would silently cut checkout capacity in half right before the sale. ConfigHub's `PreToolUse` hook stops the deploy in **19 ms** before anything runs, quotes Pane 1's flash-sale reason verbatim, and signals Rex via OSC 7501.
3. **Alert + interactive Web GUI diff (11–16s).** Rex lights up Pane 4 in **Activity Mode** (`Activity: 1 blocked`) and alerts your paired device:
   ```text
   ConfigHub: held revert of checkout-api replicas (4 → 2)
   ```
   Open [`hub.confighub.com`](https://hub.confighub.com) (in Android Chrome, iOS Safari, or desktop — or run `cub server local open`) to inspect `ChangeOrder co-42`: exact diff (`replicas: 2 → 4`), task (`"Friday flash sale traffic spike"`), and return address (`claude-macbook-550e8400`).
4. **Self-correct & approve (16–20s).** Pane 4 reads Pane 1's reason and updates *only* `STRIPE_WEBHOOK_TIMEOUT=30s`, keeping `replicas: 4` intact. On the next prompt, ConfigHub clears the Rex badge automatically — and one tap on **Approve** in the ConfigHub Web GUI rolls `checkout-prod` cleanly to 4 replicas.

## Setup (one command)

Install the ConfigHub plugin — Rex alerts turn on automatically:

```sh
claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
```

When you connect a Cloud Hub or Local Hub for production approvals:
- **Approve interactively in the browser (Android, iOS, desktop):** Open [`hub.confighub.com`](https://hub.confighub.com) (Cloud Hub) or run `cub server local open` (Local Hub).
- **Or check from your terminal:** Run `cub inbox list` to see every pending ChangeOrder waiting on you or your Groups, then `cub variant approve --change-order`.
- **Launch scoped agents in one command:** `cub agent run claude --agent bot` (or `cub agent run codex --agent bot`).

---

## Now read more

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
