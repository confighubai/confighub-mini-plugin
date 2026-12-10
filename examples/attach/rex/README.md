# ConfigHub + Rex (30-Second Runnable Example)

Drop-in recipe for running parallel coding agents in [Rex](https://github.com/rex-terminal) with native **OSC 7501** hold badges and mobile alerts.

Human guide: https://confighub.github.io/helm-expt/ai-agents/brief/with/rex.html  
Agent runbook: https://confighub.github.io/helm-expt/ai-agents/brief/with/rex.md

## 1. Install plugin (Plugin — Zero Hub mode)
```bash
claude plugin marketplace add confighubai/confighub-mini-plugin
claude plugin install confighub@confighub
```

## 2. Optional `~/.config/rex/init.lua`
See [`init.lua`](init.lua) in this folder to forward ConfigHub OSC 7501 `state=blocked` holds directly to mobile push notifications.

## 3. Verify
```bash
cub agent status --json
```
