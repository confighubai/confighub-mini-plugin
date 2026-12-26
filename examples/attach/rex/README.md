# ConfigHub + Rex (60-Second Runnable Example)

Drop-in recipe for running parallel coding agents in [Rex](https://github.com/rex-terminal) with native **OSC 7501** hold badges, mobile alerts, and one shared ConfigHub Space across panes.

Human guide: https://confighub.github.io/helm-expt/ai-agents/brief/with/rex.html  
Agent runbook: https://confighub.github.io/helm-expt/ai-agents/brief/with/rex.md

## 1. Install `cub` (Zero Hub · MIT · <7 MB)
```bash
curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
# or Claude Code marketplace:
# claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install cub@confighub
```

## 2. Optional `~/.config/rex/init.lua`
Copy [`init.lua`](init.lua) into `~/.config/rex/init.lua` to forward ConfigHub OSC 7501 `state=blocked` holds directly to mobile push notifications.

## 3. Trigger a safe 1-line OSC 7501 test & launch 3 parallel panes
```bash
# Preview (or apply without --dry-run) Rex starter locks in Zero Hub:
cub agent starter rex --dry-run

# Verify a live OSC 7501 badge/alert right inside Rex (touches 0 repo files):
printf '\033]7501;state=blocked:kind=permission:app=confighub:id=confighub-hold:msg=%s\033\\' "$(printf 'DB_MAX_CONNS locked at 50' | base64 | tr -d '\n')"
sleep 3
printf '\033]7501;state=clear:app=confighub:id=confighub-hold\033\\'

# Spin up 3 real sibling Git worktrees in /tmp for 3 Rex panes (or play the Rex story live):
cub agent story 3-agents --setup-only   # or: cub agent story rex

# Ready for shared approvals across laptops or phone (Cloud Hub)?
# cub auth login && cub agent push --cloud --yes && cub variant approve --web
```
