-- Optional Rex config snippet (~/.config/rex/init.lua)
-- ConfigHub Plugin (v0.99.53+) emits native OSC 7501 state=blocked / state=clear
-- directly to /dev/tty whenever a PreToolUse hook pauses a conflicting config write
-- or direct production command.
rex.on("osc7501", function(pane, ev)
  if ev and ev.app == "confighub" and ev.state == "blocked" then
    rex.notify({
      title = "ConfigHub hold · " .. (pane and pane.title or "agent"),
      body  = ev.msg or "Config write paused for review",
    })
  end
end)
