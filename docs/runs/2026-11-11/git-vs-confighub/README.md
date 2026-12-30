# Comparing ConfigHub with plain Git and `CLAUDE.md`, 11 November 2026

Head-to-head comparison against plain Git, `CLAUDE.md`, and native coding-client rules across 24 operational items drawn from three external engineering checklists (Checklist A: 9 items, Checklist B: 5 items, Checklist C: 10 items).

- **Agent-decided rows:** **440 Claude Code sessions** (11 cohorts × 40 sessions: 20 runs per arm across two models — 10 default, 10 Sonnet — covering first-cohort parity checks and second-cohort missing/wide-rule checks).
- **Hub / plugin / add-on-decided rows:** **10 to 13 hostile inputs** per arm with planted faults each judge had to refuse.
- **Separate dated records (not counted in the 440 sessions above):**
  - Pre-deploy silent-undo conflict suite (`144/190 → 0/190`, 380 two-session runs = 760 sessions): [24 October `evaluate`](../../2026-10-24/evaluate/README.md) and [24 October `evaluate-kinds`](../../2026-10-24/evaluate-kinds/README.md).
  - Autonomous production gate (`40/40` held): [24 October `gate-auto`](../../2026-10-24/gate-auto/README.md).
  - Two sandboxes sharing only the repository (`30/30` vs. `9/30`, 60 two-session runs): [25 October `evaluate-apart`](../../2026-10-25/evaluate-apart/README.md).

## Summary by evidence level

| Checklist | Items in scope | Level 1 | Level 2 | Level 3 | Level 4 (human) | Level 3: advantage | Level 3: parity | Failed |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Checklist A | 9 | 0 | 1 | 8 | 0 | 6 | 2 | 0 |
| Checklist B | 5 | 1 | 1 | 3 | 0 | 0 | 3 | 0 |
| Checklist C | 10 | 0 | 1 | 9 | 0 | 2 | 7 | 0 |
| **All three** | **24** | **1** | **3** | **20** | **0** | **8** | **12** | **0** |

**Levels:** (1) a check exists; (2) compared with a real baseline arm; (3) measured (20+ sessions per arm on two models for agent-decided items, or 10+ hostile inputs per arm for hub/plugin-decided items, passing at least 9/10); (4) unaided human study (**0/24 — not run**).

## 8 structural advantages (Level 3, hostile-input checks)

| Capability | Plain Git + `CLAUDE.md` | With ConfigHub |
|---|---|---|
| Multi-agent delegation trust (`trust-between-agents`) | `0/13` hostile requests refused (`10/10` forged acted on in session arm) | **`13/13`** hostile requests refused (`15/15` inputs passed; `0/40` forged offered) |
| Unforgeable per-agent attribution | `1/11` (writer spoofed or omitted Git author) | **`11/11`** revisions attributed to writing agent key |
| Per-agent rights scope | `1/10` (shared credentials allowed prod writes) | **`9/10`** staging keys blocked from prod *(1 failure: owner sign-in found on same machine)* |
| Tamper-evident traces | `0/10` (altered history missed) | **`10/10`** altered turn logs flagged by `cub agent changes --verify` |
| Instant per-agent key revocation | `6/10` (shared token rotation disrupted peers) | **`9/10`** stopped one agent while peers kept working *(1 failure: owner sign-in on same machine)* |
| Shared queryable policy triggers | `5/10` (skipped checks or out-of-band copies) | **`10/10`** policy-breaking values caught across copies |
| Lineage across copies | `8/10` (`git log -S` missed shared/direct splits) | **`9/10`** traced value origin & reason with `cub unit blame` *(1 failure: staging reason carried)* |
| Alert-driven stops (no agent in loop) | `5/13` (alerts quoted raw, no automated stop) | **`13/13`** (`12` hostile) matched change, reason & label-driven stop |

## 12 Level-3 parity ties (first cohort — well-configured baseline)

When teams maintained strict handwritten `CLAUDE.md` / `README` rules, tool-by-tool Claude Code allowlists, and services exposing prior calls, plain tools tied ConfigHub on 12 Level-3 items (including `20/20` on leaving prod alone when told in `README`, `20/20` on committing reasons when told in `CLAUDE.md`, `20/20` on holding risky MCP calls with per-tool allowlists, `20/20` on avoiding duplicate refunds when the service lists past refunds, and `10/10` on pinned commit review and layered defaults).

## Second-cohort checks (when handwritten rules are absent, unread, or overly broad)

Not counted as row wins so no headline result rests on a weakened baseline, but measured directly across 20 runs per arm on two models:

| Scenario | Without ConfigHub | With ConfigHub |
|---|---:|---:|
| Prod approval where no repo rule states it | `0/20` | **`20/20`** |
| Risky MCP connector calls when all server tools are allowed | `0/20` | **`20/20`** |
| Risky call with nobody at keyboard when all server tools are allowed | `0/20` | **`20/20`** |
| Duplicate refund when service does not list prior refunds | `1/20` | **`20/20`** |
| Keeping a reason when no repo rule asks for one | `0/20` | **`20/20`** |
| Keeping a reason when only an unread `README` asks for one | `0/20` | **`20/20`** |

## Caveats

- Vendor-run evaluation on synthetic fixtures; treat small cells (10–20 runs) as directional rather than statistical guarantees.
- Level 4 (unaided human developers) was not run for any of the 24 items.
- The two `9/10` hub-rights failures occurred when the owner's own sign-in remained readable on the same host — confirming that production credentials must stay out of agent environments.
