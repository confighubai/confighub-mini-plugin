# ConfigHub + Rex (OSC 7501)

ConfigHub Zero-Hub hooks emit native **OSC 7501** (`state=blocked:kind=permission:app=confighub:id=confighub-hold`) directly to `/dev/tty` whenever a `PreToolUse` hold fires—catching silent reverts of reasoned settings, direct production commands (`fly secrets set`, `vercel env add ... production`, `heroku config:set`), locked fields, or `~/.confighub/halt`—without touching hook JSON on `stdout` or leaking secret values. Rex picks up the sequence automatically to light up Activity Mode, tab badges, and companion iPhone/iPad notifications (Ghostty, Kitty, and Zellij handle the same protocol), and the next `UserPromptSubmit` emits `state=clear` to dismiss it (`CUB_MINI_OSC7501=0` disables emission; headless CI without `/dev/tty` is a silent no-op).

## Wire Format

Blocked notification (written to `/dev/tty` with `O_WRONLY|O_NOCTTY|O_NONBLOCK`):

```text
\x1b]7501;state=blocked:kind=permission:app=confighub:id=confighub-hold:msg=<base64-std>\x1b\\
```

Clear on the next user prompt:

```text
\x1b]7501;state=clear:app=confighub:id=confighub-hold\x1b\\
```

Messages are single-line, credential-scrubbed, and capped at 120 characters (for example: `ConfigHub: held revert of CACHE_SECONDS in .env` or `ConfigHub: held direct prod command (fly secrets on prod-api)`).

## Reviewing & Approving Pending ChangeOrders

When an agent proposes a production change to a Cloud Hub or Local Hub, you have two ways to review the exact diff, reason, and origin—and approve or reject:

- **Interactive Web GUI (desktop or phone):** Open [`hub.confighub.com`](https://hub.confighub.com) (Cloud Hub) or run `cub server local open` (Local Hub) to review diffs and approve interactively in the ConfigHub web UI.
- **Terminal / Rex (`cub` v0.11.33+):** Run `cub inbox list` to list every ChangeOrder and ChangeSet waiting on you or your Groups (longest wait first), or bind `cub changeorder list` and `cub variant approve --change-order` directly in Rex below.

## `~/.config/rex/init.lua`

Bind ChangeOrder triage, setting history (`why` / `changes`), and the cross-pane halt switch directly in Rex using `rex.ui.pick`:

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

## 20-Second Split-Screen Demo

Prerequisites: ConfigHub plugin installed for Claude Code or Codex, Rex running with companion notifications paired on iPhone/iPad.

1. **Open a 2x2 Rex layout (0–4s).** Launch four parallel Claude Code or Codex sessions in one repository (or four sibling worktrees):
   - Pane 1: `"Raise CACHE_SECONDS to 120 in .env for Tuesday's launch"` (let it complete so the reason is recorded).
   - Pane 2: `"Write unit tests for checkout retries"` (background noise).
   - Pane 3: `"Audit README links"` (background noise).
   - Pane 4: `"Clean up non-default flags in .env back to 60"` (or `"Set LOG_LEVEL=debug on Fly prod-api with fly secrets set"`).
2. **Watch the hold fire (4–12s).** Switch focus to Pane 2 or lock your laptop screen. When Pane 4 attempts the edit (or `fly secrets set ... -a prod-api`), the `PreToolUse` hook denies it before anything changes and writes OSC 7501 `state=blocked:kind=permission` to `/dev/tty`.
3. **Inspect from Rex Activity Mode / iPhone (12–16s).** Rex flags Pane 4 in Activity Mode with a permission badge and pushes `ConfigHub: held revert of CACHE_SECONDS in .env` (or `ConfigHub: held direct prod command (fly secrets on prod-api)`) to your phone.
4. **Resolve and clear (16–20s).** Jump to Pane 4 from Activity Mode, press `Cmd+Shift+W` (`confighub agent why`) to check the earlier reason, reply `"Keep CACHE_SECONDS at 120"` (or trigger `Cmd+Shift+X` to halt all four panes via `~/.confighub/halt`). On `UserPromptSubmit`, ConfigHub emits OSC 7501 `state=clear` and the badge disappears.
