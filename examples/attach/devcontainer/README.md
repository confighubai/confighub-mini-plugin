# ConfigHub + Dev Containers (GitHub Codespaces, DevPod, VS Code, Cursor)

- **Sandbox** (Codespace, DevPod container, VS Code / Cursor Dev Container) = **disposable compute** that resets on container rebuild.
- **Space** (ConfigHub) = **durable context** attached to that workspace — your `.env`, `pyproject.toml`, `config.toml`, `wrangler.jsonc`, `AppConfig/YAML`, decision reasons (`why`), and field locks — that survives rebuilds, fresh chats, and parallel containers.

How it works: https://confighub.github.io/helm-expt/ai-agents/how-it-works.html

## Files
- [`devcontainer.json`](devcontainer.json) — drop-in `.devcontainer/devcontainer.json` for GitHub Codespaces, DevPod, VS Code, and Cursor
- [`devcontainer-feature.json`](devcontainer-feature.json) — standard Dev Container Feature metadata (`version` and `space` options)
- [`install.sh`](install.sh) — installs the pinned, SHA-256-verified `confighub` binary (`v0.99.83`, MIT, ~7 MB) on Linux (`amd64`/`arm64`)

## 1. Drop into any repository (2 lines)
Copy [`devcontainer.json`](devcontainer.json) to `.devcontainer/devcontainer.json` (or add `install.sh` + `confighub agent setup --client all` to your existing `postCreateCommand`). Set `CONFIGHUB_SPACE` in `remoteEnv` to the Space name for your app or staging environment (e.g. `shop-staging`).

When any teammate opens the repo in **GitHub Codespaces**, **DevPod**, **VS Code**, or **Cursor**, the container boots with:
- Verified `confighub` binary on `PATH`
- Pre-write hooks wired for Claude Code, Codex CLI, and Antigravity (`confighub agent test` verified)
- `CONFIGHUB_SPACE` attached automatically

## 2. Work inside the container (Zero Hub offline or Hub-backed)
Inside the container, hooks and `CONFIGHUB_SPACE` are already wired — just run `claude` or `codex`, or use `cub agent` directly:
```sh
# Connect stacks durably to this Space (optional; repo files/.env keys auto-detected)
cub agent connect vercel stripe

# Launch Claude or Codex non-globally inside the Space (zero edits to ~/.claude or ~/.codex)
cub agent claude --space shop-staging --test

# Lock a critical setting across sessions and sibling worktrees
cub agent lock DB_MAX_CONNS --space shop-staging --reason "RDS db.t3.medium ceiling"
cub agent card --space shop-staging
```
*(Standalone container without `cub` CLI? Run `confighub local shim` once to enable `cub ...`, or prefix commands with `confighub`.)*

## 3. Graduate local Space decisions & locks to a shared Hub
When a container is about to recycle—or when multiple Codespaces / teammates need the same durable Space—promote `.env`, `.toml`, `AppConfig/YAML`, `.json`/`.jsonc`, `.ini`, and server-enforced guards in one command:
```sh
cub plugin install confighubai/confighub-mini-plugin   # if cub v0.11+ is installed
cub agent push --cloud --space shop-staging --apply-guards --guard-space shop-staging --guard-unit deploy-config --yes
```
