# Durable Config & Agent Swarms

**Short answer:** ConfigHub is **not** a live swarm message board or task-coordination bus. It **is** the durable configuration, intent, and approval floor underneath any swarm.

A swarm board coordinates *work in flight* (task briefs, `@mentions`, wakeups, heartbeats, claims, code collaboration). ConfigHub governs *what the system is supposed to be* (settings, per-value reasons, environment variants, 3-way merges, and human production approvals).

```text
EPHEMERAL (come and go)                        DURABLE (ConfigHub)
───────────────────────────────────────────    ──────────────────────────────────────────
Swarm workers / worktrees / chats / sandboxes ─▶ Zero Hub (hooks) ─▶ Local Hub ─▶ Cloud Hub
                                                 ├── settings + exact reason ("why")
                                                 ├── cross-worktree memory & undo guard
                                                 ├── shared defaults -> staging / live
                                                 └── cryptographic human approval gate
```

## Clean split: Swarm Board vs. ConfigHub

### What teams try first, and where each falls short

| Approach | What it does well | Where it falls short for multi-agent config |
|---|---|---|
| **Git worktrees & agent boards** (`Conductor`, `Claude Squad`, `c3agent`) | Isolates code branches cleanly per agent. | Leaves uncommitted settings, git-ignored `.env` files, and live staging/prod state outside Git — causing silent cross-worktree reverts (`144/190` in conflict runs without hooks). |
| **Shared logs or markdown notes** (`HANDOFF.md`, Obsidian, `MEMORY.md`) | Zero setup to start sharing context. | Pollutes every context window, decays across chained handoffs, drifts across teams, and cannot enforce diffs, schemas, or deploy gates. |
| **Copying `.env` files across machines** | Fast for one developer on one laptop. | Breaks across disposable sandboxes and remote hosts, loses *why* values changed, and risks live keys on ephemeral disks. |
| **Secrets managers** (`1Password`, `Infisical`, `Doppler`, `Vault`) | Best-in-class credential storage and brokering. Keep using yours. | Built for secret delivery, not operational config intent, cross-agent diffs, or human deployment approvals. |
| **ConfigHub** | Single structured, relational source of truth across agents and machines. | Works beside Git worktrees and your vault: agents read/write config with reasons, staging syncs fast, production waits for human approval in the Web GUI or `cub changeorder list` / `cub variant approve`. |

### Swarm board vs. ConfigHub ownership

| Concern | Swarm board / orchestrator | ConfigHub |
|---|---|---|
| Briefs, `@mentions`, wakeups, heartbeats, worker status | **Owner** | No |
| Task queues, leases, retries, sub-task handoffs | **Owner** | No |
| Intermediate reasoning & source-code collaboration | **Owner** (+ Git) | No |
| Durable config/infra state & per-value `"why"` | Reads from hub | **Owner** |
| Parallel config merge & same-field conflict refusal | Surfaces/triggers | **Owner** |
| Scoped worker keys, policy triggers, human prod approval | Enforced around workers | **Owner** |
| Swarm roster, prompt, model, and limit configuration | Consumes approved rev | **Owner** |

Why not put swarm chatter in ConfigHub?
1. **Store what explains, not everything:** high-frequency chat and heartbeat streams bury the small set of decisions that explain why a setting has its value.
2. **Keep the core small:** swarm boards need push wakeups, leases, and threaded chat; ConfigHub primitives (`Space`, `Unit`, `Revision`, `ChangeOrder`, `Trigger`, OCI Bundles) are built for structured configuration and approval gates.
3. **Speed, token cost, and prompt-injection surface:** running durable config transparently *around* workers via hooks avoids turning a shared config store into a peer-to-peer prompt-injection bus.

## Swarm topologies: 1 machine vs. sandboxes vs. multi-machine fleets

ConfigHub is model- and runtime-agnostic. Plain Gemini / Antigravity, Claude Code agent teams, Codex parallel worktrees, Daytona sandboxes, `c3agent`, and `google/ax` all use the exact same three-stage progression:

| Swarm setup | Examples | Stage that fits | What works transparently |
|---|---|---|---|
| **1 machine (shared disk & git worktrees)** | Antigravity / Gemini swarms, Claude Code subagents & teams, Codex parallel worktrees | **Zero Hub** (`v0.99.46+`) → **Local Hub** (`cub-server`, Apple Silicon Mac) | Zero Hub hooks share `~/.confighub/agent-changes` across sibling git worktrees via `--git-common-dir` and watermark peer edits per file so workers see each other's uncommitted config changes and reasons before commit (~20 ms/hook). Step up to Local Hub for 3-way merge, previews, and scoped keys. |
| **1 laptop + disposable sandboxes** | Local agent spawning Daytona, Unikraft, Docker, or `nono` sandboxes that vanish on exit | **Zero Hub** (`cub env exec --capture`) → **Local Hub** or **Cloud Hub** | `cub env exec --mode test --capture` keeps live credentials out of the sandbox and saves the winning config diff + rationale before teardown. |
| **2+ machines, cloud sandboxes, or CI fleets** | Remote Daytona workspaces, GitHub Actions matrix agents, `c3agent` pods, `google/ax` Substrate actors, Temporal workers | **Cloud Hub** (`confighub.com` or self-hosted Helm + OIDC) | Local disk (`~/.confighub`) and loopback `127.0.0.1` Local Hub stop at one machine. Cloud Hub gives every remote worker its own scoped key, shared desired state, human prod approvals (`cub variant approve --change-order`), and immutable OCI Config Bundles. |

## What works transparently at Zero Hub (`v0.99.48+`, macOS & Linux)

One ~7 MB MIT plugin (`confighubai/confighub-mini-plugin`) drops natively into **all three leading AI consoles** — **Claude Code** (`hooks/hooks.json`), **Codex CLI** (`hooks/codex-hooks.json`), and **Google Antigravity** (`hooks.json`, `confighub mini hook --agy`) — with zero servers and zero prompt changes:

- **Cross-worktree & cross-console file memory (`--git-common-dir`):** when Worker A (e.g., an Antigravity or Claude Code worker) edits `.env` or `k8s/app.yaml` in worktree 1 (uncommitted), Worker B reading that file in worktree 2 automatically receives Worker A's edit and quoted reason — even if the two workers run on different consoles on the same machine.
- **Watermarked mid-session peer updates:** `giveHistory` tracks the latest-seen timestamp per file per session, staying silent on repeat reads unless a peer worker wrote a newer config change.
- **Pre-edit undo protection, field locks & global halt:** `askBeforeUndo` holds silent reverts of peer workers' reasoned edits once in `PreToolUse` (across Claude Code and Google Antigravity, including across sibling worktrees); `cub agent lock KEY` locks fields across all workers; `cub agent halt` / `touch ~/.confighub/halt` stops every hooked Claude Code, Codex, and Antigravity worker immediately.
- **Git-carried reasons (opt-in):** `CUB_MINI_RECORD_IN_REPO=1` commits signed `.cub-mini/changes/<session>.record` entries so reasons travel across branches and machines even before adopting a hub.

### Drop-in install across AI consoles

- **Claude Code:**
  ```bash
  claude plugin marketplace add confighubai/confighub-mini-plugin
  claude plugin install confighub@confighub
  ```
- **Google Antigravity (`agy`):** place `plugins/confighub` from the release tarball (or symlink your local checkout) into `~/.gemini/config/plugins/confighub`:
  ```bash
  mkdir -p ~/.gemini/config/plugins
  ln -s /path/to/confighub-mini-plugin/plugins/confighub ~/.gemini/config/plugins/confighub
  ```
- **Codex CLI:** enabled automatically via `plugins/confighub/plugin.json` (`com.openai.hooks`).

## When to step up from Zero Hub → Local Hub → Cloud Hub

Keep Zero Hub transparent as long as workers share one machine and only need shared config memory and advisory guardrails. Graduate when the swarm hits one of these triggers:

| Trigger | Why Zero Hub stops here | Next stage |
|---|---|---|
| Parallel workers editing the same app's settings | Warns on undo; no 3-way config merge or isolated preview/staging/live copies | **Local Hub** (`cub server local up`, Apple Silicon Mac) or **Cloud Hub** |
| Hard production approval gate | Local hooks are advisory when workers share OS credentials | **Local Hub** or **Cloud Hub** with per-worker scoped keys + `cub variant approve --change-order` |
| Workers across containers, Daytona Cloud, CI, or multiple hosts | `~/.confighub/agent-changes` is local disk only | **Cloud Hub** (`confighub.com` or self-hosted Helm) |
| Org-wide policy triggers & immutable fleet delivery | Local `--validate-config` only; no org triggers or OCI release lifecycle | **Cloud Hub** + `cub bundle` OCI Config Bundles |

## Pairing with agent runtimes (`c3agent`, `google/ax`, orchestrators)

Agent platforms sit at three distinct layers rather than competing as one tool:

1. **Compute & swarm steering:** `google/ax` (K8s/Substrate actors, suspend/resume/fork, task steering), Temporal, or a local harness.
2. **Team dispatch, threads, roles, & session handoff:** `c3agent` (Slack channels, role-bound workstreams, terminal takeover) or a swarm message board.
3. **Durable config, per-value intent, & production gates:** **ConfigHub** — embed the MIT Zero Hub plugin (`darwin`/`linux`, ~7 MB) inside workspaces/pods for passive config memory, and point `cub` at a **Cloud Hub** (or **Local Hub** on Apple Silicon Macs) with per-worker scoped keys for `ChangeOrder` production approvals.

## Related docs

- [Why durable config](why-durable-config.md)
- [How the Claude plugin works](how-it-works.md)
- [Approvals](approvals.md)
- [Agents that run for weeks](agents-that-run-for-weeks.md)
- [Install the Local Hub (`cub-server`)](install-mini.md)
- [CI and sandboxes](ci-and-sandboxes.md)
