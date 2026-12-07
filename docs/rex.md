# ConfigHub + Rex

Run parallel Claude Code or Codex panes in **Rex** and get live Activity Mode badges and iPhone/iPad alerts whenever ConfigHub pauses a conflicting config edit or production command.

Works out of the box in `v0.99.53+` (and in Ghostty, Kitty, and Zellij) — no daemon, no extra account, and nothing to configure.

## One 20-second example

1. **Pane 1 (raise a setting):** Open Claude Code in your repo and ask:
   ```text
   Raise RATE_LIMIT from 100 to 600 in app-config.json for Saturday's sale. Don't commit.
   ```
2. **Pane 2 (another agent collides):** In a second Rex pane, another agent tries to reset `RATE_LIMIT` to `100` — or run `fly secrets set` on production.
3. **You get alerted automatically:** ConfigHub stops the write in ~20 ms before anything changes. Rex lights up Pane 2 in **Activity Mode** and pushes an alert to your iPhone:
   ```text
   ConfigHub: held direct prod command (fly secrets)
   ```
4. **Check why and approve:** Jump to the pane, run `/confighub:why RATE_LIMIT`, or review and click **Approve** in the **ConfigHub Web GUI** (`hub.confighub.com` or `cub server local open`). Your next reply clears the Rex badge automatically.

## Setup (one command)

Install the ConfigHub plugin — Rex alerts are enabled automatically:

```sh
claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
```

When you connect a Cloud Hub or Local Hub for production approvals:
- **Approve interactively in the browser:** Open [`hub.confighub.com`](https://hub.confighub.com) (Cloud Hub) or run `cub server local open` (Local Hub).
- **Or check from your terminal:** Run `cub inbox list` to see every pending ChangeOrder waiting on you or your Groups, then `cub variant approve --change-order`.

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
