# ConfigHub + nono Sandbox (30-Second Runnable Example)

Pairs `nono` (OS kernel filesystem/network confinement) with ConfigHub (refuses live keys at boot, brokers capped test API keys via `--proxy`, and captures scrubbed config diffs before `nono` teardown).

Human guide: https://confighub.github.io/helm-expt/ai-agents/brief/with/nono.html  
Agent runbook: https://confighub.github.io/helm-expt/ai-agents/brief/with/nono.md

## Files
- `.env.example` — standard `NONO_*` starter defaults (`starters/nono.yaml`)
- `run-safe.sh` — wraps `nono run` with `cub env exec --mode test --capture`

## Try it (native `cub agent` or script)
```bash
# One-line Free OSS Agents Tier launch inside nono with automatic live-key refusal
cub agent connect vercel stripe
cub agent claude --in nono
cub agent sandbox nono -- echo "sandbox booted in safe test mode"

# Or via the standalone wrapper script
cd examples/attach/nono
cp .env.example .env
./run-safe.sh -- echo "sandbox booted in safe test mode"
```
