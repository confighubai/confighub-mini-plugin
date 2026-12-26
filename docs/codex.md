# Using ConfigHub in Codex CLI & Codex Desktop

Codex runs hooks configured in `~/.codex/hooks.json` plus a `cub` skill in `~/.codex/skills/cub/SKILL.md`. One command installs the verified `<7 MB` MIT `cub` binary at `~/.local/bin/cub`, wires Codex hooks + `SKILL.md`, and runs a 2-second offline hold self-test.

## Set it up

1. **Install `cub` and wire Codex hooks:**

   ```sh
   curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh
   export PATH="$HOME/.local/bin:$PATH"
   ```

2. **Approve hooks once in Codex CLI:** open `codex`, run `/hooks`, review and approve the ConfigHub hooks, then start a **fresh `codex` session** in your project folder. *(Note: Codex uses plain English + the installed `cub` skill + `cub agent ...` CLI commands; `/cub:*` slash commands are Claude Code-only.)*

**What to try first (60 seconds, zero repo risk):**
- **Play a live multi-agent story in `/tmp`:** `cub agent story 3-agents` (synthetic sample app) or `cub agent story 3-agents --from-repo .` (secret-free `/tmp` rehearsal copy of your own repo).
- **Or stay in your own app:** Lock a key (`cub agent lock DB_MAX_CONNS --reason "RDS cap"`), then ask Codex in a fresh chat to change it — watch the `apply_patch` `PreToolUse` hold stop the write before it lands.
- **Promote to Cloud Hub (or optional Mac Local Hub):** `cub agent push` (progressively downloads full `cub` if not installed yet).

<details>
<summary><strong>Alternative install via pinned Git tag (no <code>curl | sh</code>), updating, or removing</strong></summary>

- **Pinned Git tag (`v0`):**
  ```sh
  [ -d "$HOME/confighub-mini-plugin" ] || git clone --depth 1 --branch v0 https://github.com/confighubai/confighub-mini-plugin.git "$HOME/confighub-mini-plugin" &&
    "$HOME/confighub-mini-plugin/plugins/confighub/bin/confighub" agent setup
  ```
- **Update:** Re-run `install.sh` (or `git -C "$HOME/confighub-mini-plugin" fetch origin refs/tags/v0 && git -C "$HOME/confighub-mini-plugin" switch --detach FETCH_HEAD && cub agent setup`), then approve any changed hooks in `/hooks`.
- **Uninstall hooks (keeps local history & unrelated settings):**
  ```sh
  cub agent setup --remove
  ```
</details>

---

## Try a change and start a second app

**You** choose what to share and decide separately about production. **Your agent** checks the preview, makes the greeting a shared staging setting at your request, and verifies the second app’s response.

If you just want a preview of an existing Node app, ask for a change you can keep. Say yes to the local setup offer. Codex checks the running page and gives you the address in this chat. A fresh chat in the same folder can find it again.

1. **Attach or create your first app** in an ordinary `codex` session:
   - Empty Git folder: `Build me a small web app using ConfigHub.`
   - Existing Node app: `Attach ConfigHub to this app so I can try a preview.`
2. **Try a change in preview:** Ask `Try a warmer greeting in preview.` The agent runs `cub agent preview` on `http://127.0.0.1:...` while keeping `.env`, `staging`, and `live` unchanged.
3. **Promote when ready:** Ask `Make that the shared greeting and put it in staging.` When you want production to take it, run the printed `cub variant approve --change-order` command in your own terminal.
4. **Launch in a session-scoped Space or sandbox (zero global `~/.codex` edits):**
   ```sh
   cub agent codex --space shop-staging --in nono --with vercel
   ```

See [normal app workflow behavior](agent-workflow.md) and the [client capability matrix](how-it-works.md#client-capabilities) for details on what Codex hooks record vs. refuse.

## Read the record

Inspect what Codex sessions changed and why from any terminal inside your project folder:

```sh
cub agent card
cub agent changes --card
cub agent why SETTING_NAME
```

For `.env`, YAML, TOML, and JSON/JSONC files, this compares before/after values and shows the prompt behind each edit — even before any Git commit.
