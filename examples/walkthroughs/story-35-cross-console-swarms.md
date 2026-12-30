<!-- walkthrough
id: story-35-cross-console-swarms
starts_with: plugin
story: "35. One MIT plugin across Claude Code, Codex & Google Antigravity swarms"
needs: [ConfigHub plugin (Zero Hub v0.99.63), git]
budget_seconds: 180
-->
# One MIT Plugin Across Claude Code, Codex & Google Antigravity Swarms

Modern engineering teams rarely run a single AI console: one developer runs a **Google Antigravity (`agy`)** swarm across sibling git worktrees, a teammate runs **Claude Code** subagents, and CI runs **Codex CLI**. Starting in **`v0.99.63`**, one ~7 MB (gzipped per platform) MIT plugin (`confighubai/confighub-mini-plugin`) drops into **all three consoles** (`hooks/hooks.json` for Claude Code, `agent setup` + `/hooks` approval for Codex CLI, and root `hooks.json` via `confighub mini hook --agy` for Google Antigravity). Every worker shares one durable config journal across sibling git worktrees via `--git-common-dir`, blocks silent cross-console reverts before writing, and obeys one global kill-switch (`cub agent halt`).

## Quick start

You need: the MIT ConfigHub plugin (**Zero Hub `v0.99.63`**) and `git` — zero server, zero Docker, zero account.

| | By hand | Ask your agent |
|---|---|---|
| Install once for Claude Code | `claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install cub@confighub` (step 1) | "Install the ConfigHub plugin in Claude Code." |
| Install once for Google Antigravity | Drop or symlink `plugins/confighub` into `~/.gemini/config/plugins/confighub` (step 1) | "Install the ConfigHub native plugin into `~/.gemini/config/plugins/confighub` so Antigravity loads `hooks.json` automatically." |
| Share memory across sibling worktrees | Worker A (Antigravity) edits `.env` in worktree 1; Worker B (Claude Code or Antigravity) tries to revert it in worktree 2 and is held with Worker A's exact reason (steps 2–3) | "Run a two-worktree swarm smoke test showing Worker B is blocked from silently undoing Worker A's `.env` edit." |
| Halt every worker across all consoles | `cub agent halt` (or `touch ~/.confighub/halt`) denies the very next tool call in Claude Code, Codex, and Antigravity (step 4) | "Verify `cub agent halt` immediately blocks the next tool call across all hooked consoles." |

Without ConfigHub: parallel swarm workers in sibling git worktrees — especially across different AI consoles — have zero visibility into why another worker set an uncommitted config value, silently resetting each other's fixes before merge.

## Deeper dive

<details>
<summary>Show the full walkthrough</summary>

## Human

### What you need

- `git` and the MIT ConfigHub plugin (`v0.99.63`)
- Works offline on macOS and Linux (Zero Hub — zero server, zero account). Step up to **Cloud Hub** (`hub.confighub.com` or self-hosted Helm—universal across macOS, Linux, sandboxes, and `c3agent` pods) or the optional offline **Local Hub** (`cub server local up`, Apple Silicon Macs) whenever the swarm needs 3-way config merges, previews, or multi-machine production approval gates.

### Steps

1. **Install the single MIT plugin in your AI consoles:**
   - **Claude Code:**
     ```sh
     claude plugin marketplace add confighubai/confighub-mini-plugin
     claude plugin install cub@confighub
     ```
   - **Google Antigravity (`agy`):** place `plugins/confighub` at `~/.gemini/config/plugins/confighub` (Antigravity automatically discovers root `plugin.json`, `hooks.json`, and `skills/`):
     ```sh
     mkdir -p ~/.gemini/config/plugins
     ln -sfn /path/to/confighub-mini-plugin/plugins/confighub ~/.gemini/config/plugins/confighub
     ```
   - **Codex CLI:** clone tag `v0` (or `v0.99.63`), run `agent setup` (which installs `~/.codex/confighub/bin/confighub` and hooks), then open `codex` and run `/hooks` to approve ConfigHub hooks ([Codex setup](../../docs/codex.md#set-it-up)):
     ```sh
     [ -d "$HOME/confighub-mini-plugin" ] || git clone --depth 1 --branch v0 https://github.com/confighubai/confighub-mini-plugin.git "$HOME/confighub-mini-plugin"
     "$HOME/confighub-mini-plugin/plugins/confighub/bin/confighub" agent setup
     ```
2. **Create a repo with two sibling git worktrees (scripted hook smoke test — pipes handwritten hook JSON events sequentially without live LLM calls):**
   <!-- run: swarm-setup -->
   ```sh
   rm -rf ~/cross-console-swarm && mkdir -p ~/cross-console-swarm/main
   cd ~/cross-console-swarm/main
   git init -b main
   git config user.name "Demo" && git config user.email "demo@example.com"
   printf 'CACHE=false\nREPLICAS=1\n' > .env
   git add .env && git commit -m "initial config"
   git worktree add -b worker-b ../worker-b
   ```
3. **Scripted hook check: pipe Worker A's `REPLICAS=3` edit in `main`, copy `.env` into `worker-b`, and verify Worker B's silent reset is denied pre-write with Worker A's reason:**
   <!-- run: swarm-cross-worktree -->
   ```sh
   export CUB_MINI_CHANGES_DIR=~/cross-console-swarm/.changes
   PLUGIN_BIN="${HOME}/.gemini/config/plugins/confighub/bin/confighub"
   [ -x "$PLUGIN_BIN" ] || PLUGIN_BIN="$(command -v confighub)"

   # Worker A (Antigravity) records prompt + PreToolUse + write + PostToolUse in main worktree
   printf '{"conversationId":"agy-worker-a","cwd":"%s","lastUserInput":"Scale REPLICAS=3 for Saturday flash sale","hookEventName":"PreInvocation"}\n' "$HOME/cross-console-swarm/main" | "$PLUGIN_BIN" mini hook --agy >/dev/null
   printf '{"conversationId":"agy-worker-a","cwd":"%s","hookEventName":"PreToolUse","toolCall":{"id":"w1","name":"write_file","args":{"Path":"%s/.env","Content":"CACHE=false\\nREPLICAS=3\\n"}}}\n' "$HOME/cross-console-swarm/main" "$HOME/cross-console-swarm/main" | "$PLUGIN_BIN" mini hook --agy
   printf 'CACHE=false\nREPLICAS=3\n' > ~/cross-console-swarm/main/.env
   printf '{"conversationId":"agy-worker-a","cwd":"%s","hookEventName":"PostToolUse","toolCall":{"id":"w1","name":"write_file","args":{"Path":"%s/.env","Content":"CACHE=false\\nREPLICAS=3\\n"}}}\n' "$HOME/cross-console-swarm/main" "$HOME/cross-console-swarm/main" | "$PLUGIN_BIN" mini hook --agy >/dev/null

   # Worker B in sibling worktree has synced .env and attempts a silent cleanup reset -> HELD with Worker A's reason!
   printf 'CACHE=false\nREPLICAS=3\n' > ~/cross-console-swarm/worker-b/.env
   printf '{"conversationId":"agy-worker-b","cwd":"%s","lastUserInput":"Clean up non-default flags","hookEventName":"PreInvocation"}\n' "$HOME/cross-console-swarm/worker-b" | "$PLUGIN_BIN" mini hook --agy >/dev/null
   printf '{"conversationId":"agy-worker-b","cwd":"%s","hookEventName":"PreToolUse","toolCall":{"id":"w2","name":"edit_file","args":{"Path":"%s/.env","Target":"REPLICAS=3","Replacement":"REPLICAS=1"}}}\n' "$HOME/cross-console-swarm/worker-b" "$HOME/cross-console-swarm/worker-b" | "$PLUGIN_BIN" mini hook --agy
   ```
   The final line prints `{"decision":"deny","reason":"ConfigHub plugin: this edit changes REPLICAS in .env from 3 to 1. An earlier session set it to 3 when asked: \"Scale REPLICAS=3 for Saturday flash sale\"..."}`.
4. **Verify the global cross-console kill-switch (`cub agent halt`):**
   <!-- run: swarm-halt -->
   ```sh
   export CUB_MINI_HALT_FILE=~/cross-console-swarm/halt
   touch "$CUB_MINI_HALT_FILE"
   printf '{"conversationId":"agy-worker-b","cwd":"%s","hookEventName":"PreToolUse","toolCall":{"id":"w3","name":"run_command","args":{"CommandLine":"echo still-running"}}}\n' "$HOME/cross-console-swarm/worker-b" | "$PLUGIN_BIN" mini hook --agy
   rm -f "$CUB_MINI_HALT_FILE"
   ```
   The hook immediately returns `{"decision":"deny","reason":"Stopped by the person: ~/.confighub/halt exists..."}`.
5. **Inspect the shared cross-worktree history with `cub agent changes`:**
   <!-- run: swarm-inspect -->
   ```sh
   cd ~/cross-console-swarm/worker-b
   "$PLUGIN_BIN" agent changes
   ```

### Undo it

Delete `~/cross-console-swarm`. Nothing outside that directory was modified.

## Agent

When participating in a single-machine or cross-console swarm with ConfigHub hooks installed:

- Do not treat values recorded with a peer worker's reason as accidental defaults to clean up; read the quoted reason and confirm with the person before changing them.
- Keep live task coordination (`@mentions`, claims, heartbeats) on your swarm board or orchestrator — let ConfigHub hooks handle durable config memory transparently.
- Step up to **Cloud Hub** (`hub.confighub.com` or self-hosted Helm—universal across macOS, Linux, sandboxes, and `c3agent` pods) or the optional offline **Local Hub** (`cub server local up` on Apple Silicon Macs) once workers need 3-way merges, isolated previews, or hard human production approvals (`cub variant approve --change-order`).

## Testing

<!-- agent-task: cross-console-swarms -->
> Create a two-worktree git repo in ~/cross-console-swarm, record an Antigravity worker edit to .env via confighub mini hook --agy, verify a sibling worktree worker's silent revert is denied with the original reason, and verify CUB_MINI_HALT_FILE denies PreToolUse.
<!-- agent-check cross-console-swarms: test -d ~/cross-console-swarm/worker-b && test -d ~/cross-console-swarm/.changes -->
<!-- next-step boundary=plugin-to-mini: graduate your swarm to Cloud Hub or optional Local Hub | Your Claude Code, Codex, and Google Antigravity workers now share durable config memory and one kill-switch offline. Ready to add 3-way config merges and cryptographic human production approvals with Cloud Hub (hub.confighub.com / self-hosted Helm) or optional offline Local Hub on Apple Silicon Macs? -->

This proves: one MIT plugin (`v0.99.63`) works across Claude Code, Codex CLI (`agent setup` + `/hooks`), and Google Antigravity, shares config reasons across sibling git worktrees via `--git-common-dir`, blocks silent cross-worker reverts, and halts all consoles with one command.

</details>
