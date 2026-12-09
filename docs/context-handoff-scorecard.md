# Solving Cross-Agent Context Handoff: From Plugin (Zero Hub mode) to Full ConfigHub

*Companion to David Aronchick's December 2026 snapshot, [How Developers Share Context Across AI Coding Agents](https://gist.github.com/aronchick/f9faa98337b6af567d070fdafaf58e1f).*

Please see below a table of how we solve David's challenges, in order of complexity — starting with just **Plugin (Zero Hub mode)** (no hub, no sign-in, no `cub` install) and stepping up seamlessly to full **ConfigHub** (Local Hub / Cloud Hub) when teams, remote agents, or production approval gates enter the picture.

Every row below links directly to a **16-second playable Rex demo + timing flow** built around real, non-contrived workflows (no unmerged-branch Kubernetes deploys):

- **Demo 1 (Steps 1, 3, 4, 5 — Plugin (Zero Hub mode)):** [Separate worktrees, zero Git merge conflict](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-1-separate-worktrees)
- **Demo 2 (Steps 2, 4, 5 — Plugin (Zero Hub mode) → Cloud Hub):** [Mid-flight quota rollover across Claude → Codex → Antigravity](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-2-quota-rollover)
- **Demo 3 (Steps 6 & 7 — Full ConfigHub Cloud Hub):** [Concurrent agent `ChangeSet` sequentializing, `403` RBAC & remote agents](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-3-team-cloud-hub)

*Scope note: Git stays the home for source code, PRs, and architecture docs. ConfigHub handles configuration, runtime state, operational intent, and deployment boundaries.*

---

## How Each Challenge Is Solved (Simplest → Full ConfigHub)

| Step | Challenge (from David's Dec 2026 snapshot) | Solved Starting At | How We Solve It | Live 16s Demo |
|---|---|---|---|---|
| **1** | **Context bloat & prompt-cache waste** — loading large handoff files burns tokens and breaks caches | **Plugin (Zero Hub mode)** | Zero upfront prompt bloat. Hooks stay completely silent on normal code edits (`retry_test.go` = 0 extra tokens) and only inject the specific prior reason when an agent touches a conflicting config file or key (~20 ms). | [Demo 1](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-1-separate-worktrees) |
| **2** | **Telephone-game (`handover.md`) decay** — chained prose summaries distort context across sessions | **Plugin (Zero Hub mode)** | Records exact key/value diffs plus the original verbatim human prompt (`asked`, `chose`, `weighed`) in `~/.confighub/agent-changes` — never rewritten prose summaries, even when Claude hits quota mid-flight. | [Demo 2](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-2-quota-rollover) |
| **3** | **Code-only amnesia on intent & experiments** — raw files show *what* changed, not *why* or what was tried | **Plugin (Zero Hub mode)** | Preserves both what was chosen (`RATE_LIMIT=600`) and what was rejected (`1000 → upstream 429`) alongside failed host/MCP commands — and auto-carries that history into `Units` and `ChangeOrders` on upgrade. | [Demo 1](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-1-separate-worktrees) |
| **4** | **Silent cross-harness rule drift** — `AGENTS.md` is obeyed differently by Claude, Codex, and Antigravity | **Plugin (Zero Hub mode)** | Enforced deterministically in Go `PreToolUse` hooks (~20 ms) rather than prose instructions — blocking `.env.example` clobbers and direct `fly secrets set` prod pushes identically across Claude Code, Codex CLI, and Antigravity. | [Demo 1](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-1-separate-worktrees) · [Demo 2](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-2-quota-rollover) |
| **5** | **Wrapper obsolescence ("harness squeeze")** — standalone multi-agent GUIs get absorbed by first-party harnesses | **Plugin (Zero Hub mode)** | Never competes with Claude, Codex, or Antigravity as a meta-GUI. Runs invisibly underneath whichever first-party harness wins, backed by an open MIT JSONL + OSC 7501 spec. | [Demo 1](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-1-separate-worktrees) · [Demo 2](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-2-quota-rollover) |
| **6** | **Team limits, concurrent releases, & production governance** — local vaults don't sequentialize releases or enforce who can ship | **Local Hub / Cloud Hub** | `ChangeSet` sequentializes concurrent agent changes (even when Git sees zero merge conflict across different fields), server RBAC enforces `proposer != approver` (`HTTP 403` on agent self-approval), and production ships via one-tap Web GUI `ChangeOrder` approval. | [Demo 3](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-3-team-cloud-hub) |
| **7** | **The local-to-cloud seam** — hosted agents (CI sandboxes, Grok) and teammates can't read your laptop disk | **Cloud Hub** | `confighub repo adopt` auto-carries local config history into a Hub, and `cub local push` promotes it to `hub.confighub.com` so local CLI agents, remote sandboxes, and teammates query one live control plane (`cub unit blame`). | [Demo 3](https://confighub.github.io/helm-expt/ai-agents/docs/rex.html#demo-3-team-cloud-hub) |

---

## The Takeaway

1. **Start immediately with Plugin (Zero Hub mode):** One 7 MB MIT plugin solves Steps 1–5 on day one — handling cross-worktree `.env` clobbers, rejected-choice recall, direct prod holds, and **Claude Code → Codex CLI → Antigravity** quota rollovers in ~20 ms, with no `handoff.md`, no context bloat, and no `cub` or sign-in required.
2. **Upgrade in one step when you need teams, concurrent release locks, or remote agents:** When you hit Steps **6** or **7**, the plugin prompts `Install ConfigHub open source tools? [y/N]`, installs real `cub` + `server` plugin, auto-carries your local config "why" during `cub repo adopt`, and promotes straight into `hub.confighub.com` via `cub local push`.
3. **Keep code in Git:** Git owns source code and PRs; ConfigHub owns configuration, operational intent, and deployment boundaries.

---

## See It & Try It

- **Install Plugin (Zero Hub mode):**
  ```sh
  claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
  ```
- **Watch all 3 Rex demos + timing flows:** [ConfigHub + Rex](rex.md) · https://confighub.github.io/helm-expt/ai-agents/docs/rex.html
- **Open MIT wire & record format:** [Open Agent Config Intent Record & OSC 7501 Spec](intent-record-spec.md)
