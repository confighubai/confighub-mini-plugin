# Cross-Agent Context Handoff: What Plugin (Zero Hub mode) Solves — and Where the Hub Takes Over

*Response to David Aronchick's December 2026 snapshot, [How Developers Share Context Across AI Coding Agents](https://gist.github.com/aronchick/f9faa98337b6af567d070fdafaf58e1f).*

## Bottom Line

**Plugin (Zero Hub mode)** does **not** solve all seven cross-agent failure modes — and that boundary is intentional.

- **Code** belongs in Git (source, PRs, ADRs, research logs).
- **Single-machine config & runtime handoffs** (Claude Code → Codex CLI → Google Antigravity, quota rollovers, parallel worktrees) are solved out of the box by **Plugin (Zero Hub mode)** with zero servers, zero accounts, and no `cub` install.
- **Team sharing, remote/hosted agents, and server-enforced production gates** are the exact point where **Plugin (Zero Hub mode)** upgrades cleanly into **Local Hub** (`cub-server local`) or **Cloud Hub** (`hub.confighub.com`).

---

## Honest Scorecard Against the 7 Observed Failure Modes

| # | Failure Mode (from the Dec 2026 snapshot) | Plugin (Zero Hub mode) | When Local / Cloud Hub Takes Over |
|---|---|---|---|
| **1** | **Telephone-game (`handover.md`) decay** — chained prose summaries distort context across sessions | **Solved (for config).** Records exact key/value diffs plus the original verbatim human prompt (`asked`, `chose`, `weighed`) in `~/.confighub/agent-changes` — never rewritten prose summaries. | Stores every change as an immutable `Revision` with `ChangeDescription` across environments and machines. |
| **2** | **Stale notes, team limits, & memory noise** — auto-memory tools (`mem0`, static Obsidian vaults) bloat or fail across teams | **Half solved.** Eliminates staleness and noise locally (records only actual config changes on disk, never full chat dumps). **Cannot share live state across teammates** from one laptop's disk. | **Required for teams.** Cloud Hub shares config and rationale across every engineer, enforces human-gated promotion (`ChangeOrder`), and keeps live state in sync. |
| **3** | **Silent cross-harness rule drift** — `AGENTS.md` + symlinks are still ignored differently by Claude, Codex, and Antigravity | **Solved (for config).** Enforced deterministically in Go `PreToolUse` hooks (~20 ms) rather than prose instructions. One 7 MB binary sits underneath Claude Code, Codex CLI, and Antigravity. | **Required for cryptographic auth.** Hub enforces `proposer != approver` server-side via `ServiceAccount` (`403` on agent self-approval) plus org-wide guardrails (`Triggers`). |
| **4** | **Context bloat & prompt-cache waste** — loading large handoff files burns tokens and breaks prompt caches | **Solved.** Zero upfront prompt bloat — hooks stay silent until an agent actually touches a conflicting config file or key, then inject only the specific prior reason. | Same selective lookup via `cub unit blame`, `cub unit path`, and scoped hooks (no bulk YAML dumps). |
| **5** | **The local-to-cloud seam** — local CLI agents can share disk, while hosted agents (Grok, CI, remote sandboxes) cannot | **Not solved.** Plugin (Zero Hub mode) lives strictly on local disk (`~/.confighub/agent-changes` and sibling worktrees). Remote agents and teammates cannot read your laptop filesystem. | **Primary upgrade trigger.** `confighub repo adopt` auto-carries local history into a Hub, and `cub local push` promotes it to `hub.confighub.com` so local and remote agents share one live control plane. |
| **6** | **Code-only amnesia on intent & experiments** — raw code shows *what* shipped, not *why* or what was tried | **Solved (for config).** Preserves why each setting changed, rejected alternatives (`chose`/`weighed`), and failed host/MCP commands. *(General code ADRs and ML research notebooks still belong in Git.)* | Binds operational rationale directly to the live `Space`, `Unit`, and `ChangeOrder` it governs from dev through staging to production. |
| **7** | **Wrapper obsolescence ("harness squeeze")** — standalone multi-agent GUIs lose ground as first-party harnesses improve | **Solved.** Does not compete with Claude Code, Codex, or Antigravity as a meta-GUI. Runs invisibly underneath whichever first-party harness wins, backed by an open MIT JSONL + OSC 7501 spec. | Same architectural split: durable config system of record underneath any agent harness, terminal, or CI pipeline. |

---

## The Takeaway

1. **Start with zero friction in Plugin (Zero Hub mode):** One 7 MB MIT plugin handles single-laptop **Claude Code → Codex CLI → Antigravity** quota rollovers and parallel worktree conflicts in ~20 ms — with no `handoff.md`, no context bloat, deterministic enforcement across harnesses, and no `cub` or account required up front.
2. **Upgrade only when you hit the honest local boundary:** The moment you hit failure mode **#2** (teammates + hard `ServiceAccount` production approval gates) or **#5** (remote/hosted agents across the local-to-cloud seam), the plugin prompts `Install ConfigHub open source tools? [y/N]`, installs real `cub` + `cub-server`, auto-carries your local config "why" during `cub repo adopt`, and promotes straight into `hub.confighub.com` via `cub local push`.
3. **Keep code in Git:** Don't force architecture docs, refactoring notes, or research spreadsheets into a config tool. Git owns code; ConfigHub owns configuration, operational intent, and deployment boundaries.

---

## See It & Try It

- **Install Plugin (Zero Hub mode):**
  ```sh
  claude plugin marketplace add confighubai/confighub-mini-plugin && claude plugin install confighub@confighub
  ```
- **20-second demos (parallel worktrees + Claude → Codex → Antigravity quota rollover):** [ConfigHub + Rex](rex.md) (live videos: https://confighub.github.io/helm-expt/ai-agents/docs/rex.html)
- **Open MIT wire & record format:** [Open Agent Config Intent Record & OSC 7501 Spec](intent-record-spec.md)
