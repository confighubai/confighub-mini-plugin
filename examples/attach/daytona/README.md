# ConfigHub + Daytona (Ephemeral Sandboxes, Durable Spaces)

- **Sandbox** (Daytona container, Coder workspace, `nono`, Git worktree) = **disposable compute** that disappears when you delete the sandbox.
- **Space** (ConfigHub) = **durable operational memory** attached to that sandbox — your `.env`, `pyproject.toml`, `config.toml`, `wrangler.jsonc`, `config.yaml`, decision reasons (`why`), and field locks — that survives fresh chats, worktrees, and container teardown.

Walkthroughs: [`examples/walkthroughs/starter-daytona.md`](../../walkthroughs/starter-daytona.md) · [`examples/walkthroughs/tool-nono-daytona.md`](../../walkthroughs/tool-nono-daytona.md)

## Files
- [`.env.example`](.env.example) — standard `DAYTONA_*` + `CONFIGHUB_SPACE` starter defaults
- [`bootstrap-sandbox.sh`](bootstrap-sandbox.sh) — installs the pinned, SHA-256-verified `confighub` binary inside any Linux Daytona sandbox, wires Claude/Codex/Antigravity hooks, and attaches `CONFIGHUB_SPACE`
- [`run-safe.sh`](run-safe.sh) — wraps local rehearsals or `daytona exec <SANDBOX>` with `env exec --mode test --capture` (refuses live keys pre-boot and captures scrubbed config diffs before teardown)

## 1. Install in one line (`cub` one-command install or existing `cub`)
```sh
curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
```
Or if you already have `cub`:
```sh
cub plugin install confighubai/confighub-mini-plugin && cub agent setup
```

## 2. 10-second local rehearsal (no Daytona account needed)
```sh
cd examples/attach/daytona
cp .env.example .env
./run-safe.sh --space shop-staging -- echo "sandbox booted in safe test mode"
```
Try putting a live key (`STRIPE_KEY=sk_live_...`) into `.env` and re-running `./run-safe.sh` — ConfigHub refuses the run before the sandbox boots.

## 3. Attach a live Daytona sandbox to a durable Space
Bootstrap the sandbox once (inside the Daytona container):
```sh
./bootstrap-sandbox.sh --space shop-staging
```
Run commands safely from your laptop into that Daytona sandbox with live-key refusal and pre-teardown diff capture:
```sh
./run-safe.sh --space shop-staging --sandbox dev-box -- npm test
```
Or preview your staging settings directly inside a running Daytona sandbox (`cub agent preview --staging --daytona dev-box`).

## 4. Launch directly from your laptop (`--in daytona:SANDBOX`) or promote to Hub
Start Claude Code or Codex attached directly to Space `shop-staging` (zero edits to `~/.claude` or `~/.codex`; live keys refused automatically):
```sh
cub agent claude --space shop-staging --in daytona:dev-box
cub agent sandbox daytona:dev-box --space shop-staging -- npm test
```
Every `.env`, TOML, YAML, and JSON/JSONC decision or lock made inside that session becomes durable in Space `shop-staging`. When you're ready to share across ephemeral Daytona sandboxes or teammates, graduate the Space and its locks to Local or Cloud Hub in one command:
```sh
cub agent push --space shop-staging           # interactive Local/Cloud Hub bridge (or --local / --cloud --yes)
```
