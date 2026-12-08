# Solving Cross-Agent Context Handoff: From Plugin (Zero Hub mode) to Full ConfigHub

*Companion to David Aronchick's December 2026 snapshot, [How Developers Share Context Across AI Coding Agents](https://gist.github.com/aronchick/f9faa98337b6af567d070fdafaf58e1f).*

Please see below a table of how we solve David's challenges, in order of complexity — starting with just **Plugin (Zero Hub mode)** (no hub, no sign-in, no `cub` install) and stepping up seamlessly to full **ConfigHub** (Local Hub / Cloud Hub) when teams, remote agents, or production approval gates enter the picture.

*Scope note: Git stays the home for source code, PRs, and architecture docs. ConfigHub handles configuration, runtime state, operational intent, and deployment boundaries.*

---

## How Each Challenge Is Solved (Simplest → Full ConfigHub)

| Complexity | Challenge (from David's Dec 2026 snapshot) | Solved Starting At | How We Solve It |
|---|---|---|---|
| **1. Zero setup** | **Context bloat & prompt-cache waste** — loading large handoff files burns tokens and breaks caches | **Plugin (Zero Hub mode)** | Zero upfront prompt bloat. Hooks stay completely silent until an agent touches a conflicting config file or key, then inject only the specific prior reason (~20 ms). |
| **2. Zero setup** | **Telephone-game (`handover.md`) decay** — chained prose summaries distort context across sessions | **Plugin (Zero Hub mode)** | Records exact key/value diffs plus the original verbatim human prompt (`asked`, `chose`, `weighed`) in `~/.confighub/agent-changes` — never rewritten prose summaries. |
| **3. Zero setup** | **Code-only amnesia on intent & experiments** — raw files show *what* changed, not *why* or what was tried | **Plugin (Zero Hub mode)** | Preserves why each setting exists, rejected alternatives (`chose`/`weighed`), and failed host/MCP commands right alongside the config change (and carries that history into `Units` and `ChangeOrders` on upgrade). |
| **4. Zero setup** | **Silent cross-harness rule drift** — `AGENTS.md` is obeyed differently by Claude, Codex, and Antigravity | **Plugin (Zero Hub mode)** | Enforced deterministically in Go `PreToolUse` hooks (~20 ms) rather than prose instructions. One 7 MB MIT binary runs underneath Claude Code, Codex CLI, and Antigravity. |
| **5. Zero setup** | **Wrapper obsolescence ("harness squeeze")** — standalone multi-agent GUIs get absorbed by first-party harnesses | **Plugin (Zero Hub mode)** | Never competes with Claude, Codex, or Antigravity as a meta-GUI. Sits invisibly underneath whichever harness wins, backed by an open MIT JSONL + OSC 7501 spec. |
| **6. Team & prod** | **Stale notes, team limits, & production governance** — local vaults don't scale across teams or enforce who can ship | **Local Hub / Cloud Hub** | **Plugin (Zero Hub mode)** removes staleness and noise locally; upgrading to ConfigHub shares live config and rationale across the whole team, enforces server-side `proposer != approver` (`ServiceAccount` `403`), and puts production behind one-tap Web GUI `ChangeOrder` approvals. |
| **7. Multi-machine & hosted** | **The local-to-cloud seam** — hosted agents (Grok, CI, remote sandboxes) and teammates can't read your laptop disk | **Cloud Hub** | `confighub repo adopt` auto-carries local config history into a Hub, and `cub local push` promotes it straight to `hub.confighub.com` so local CLI agents, remote sandboxes, and teammates share one live control plane. |

---

## The Takeaway

1. **Start immediately with Plugin (Zero Hub mode):** One 7 MB MIT plugin solves 5 of the 7 challenges on day one — handling single-laptop **Claude Code → Codex CLI → Antigravity** quota rollovers and parallel worktree conflicts in ~20 ms, with no `handoff.md`, no context bloat, and no `cub` or sign-in required.
2. **Upgrade in one step when you need teams, remote agents, or hard prod gates:** When you hit challenges **#6** or **#7**, the plugin offers `Install ConfigHub open source tools? [y/N]`, installs real `cub` + `cub-server`, auto-carries your local config "why" during `cub repo adopt`, and promotes straight into `hub.confighub.com` via `cub local push`.
3. **Keep code in Git:** Git owns source code and PRs; ConfigHub owns configuration, operational intent, and deployment boundaries.

---

## See It & Try It

- **Install Plugin (Zero Hub mode):**
  ```sh
  claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
  ```
- **20-second demos (parallel worktrees + Claude → Codex → Antigravity quota rollover):** [ConfigHub + Rex](rex.md) (live videos: https://confighub.github.io/helm-expt/ai-agents/docs/rex.html)
- **Open MIT wire & record format:** [Open Agent Config Intent Record & OSC 7501 Spec](intent-record-spec.md)
