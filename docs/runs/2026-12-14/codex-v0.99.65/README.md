# Distributed Binary Verification — Codex `apply_patch` Pre-Write Holds (`v0.99.65`)

- **Date:** 14 December 2026 (09:46–09:48 UTC)
- **Release tested:** [`v0.99.65`](https://github.com/confighubai/confighub-mini-plugin/releases/tag/v0.99.65)
- **Artifact:** `confighub-darwin-arm64.gz` downloaded directly from the public GitHub Release
- **SHA-256:** `35cc286208cf32b7327de9ee14d52c1cf5f2e5e08474dc0ebf6936e094a94281` (verified against `SHA256SUMS`: `OK`)
- **Binary version:** `confighub-plugin v0.99.65`
- **Host environment:** macOS (Apple Silicon), `codex-cli 0.163.0` installed, isolated temporary `HOME` and scratch git repository (`app-config.json`)

## Scope & Method

This check exercises the downloaded `v0.99.65` binary directly through its Codex hook entrypoint (`confighub mini hook --codex`, matching the `apply_patch` `tool_input.command` schema documented in `internal/journal/codex_test.go`) and its `agent setup` / `agent setup --remove` commands. It verifies the shipped binary's deterministic pre-write refusal behavior, file integrity on refusal, confirmation behavior in default vs. `ask` checks modes, and non-destructive hook removal.

## Results (8 / 8 Passed)

| # | Case | Observed result | File unchanged on refusal? |
|---|---|---|---|
| 0 | Record Session 1 change (`LATE_ORDER_HOURS`: `24 → 48`, reason: Monday carrier scans lag) | Recorded in `~/.confighub/agent-changes`; `confighub agent changes` displayed `app-config.json (JSON) LATE_ORDER_HOURS 24 → 48` and the exact prompt | N/A (allowed write) |
| 1 | Fresh Session 2 reversal (`apply_patch` `48 → 24`) | `PreToolUse` returned `permissionDecision: "deny"`, quoting Session 1's reason (`"Monday carrier scans lag"`) | Yes (identical SHA-256) |
| 1b | Same-turn retry (`u3` in same `turn_id`) | Stayed `permissionDecision: "deny"` | Yes |
| 2 | Locked field (`confighub agent lock MAX_RETRIES --reason "Pinned by ops..."`, then `apply_patch` `3 → 1`) | `PreToolUse` returned `permissionDecision: "deny"` citing the lock and unlock command | Yes (identical SHA-256) |
| 3 | Harmless unlocked edit (`WEBHOOK_NAME`: `support-v1 → support-v2`) | Allowed (empty hook response) | N/A |
| 4 | Explicit confirmation in a new prompt (`turn_id: t2`, default checks level) | Released (empty hook response) | N/A |
| 5 | Strict `ask` level (`confighub agent checks ask`, fresh Session 4, both `t1` and confirmed `t2`) | Returned `permissionDecision: "deny"` on **both** turns (`"Codex cannot show this hook's approval prompt. Run the action yourself, or choose another checks level from your terminal."`) | Yes |
| 6 | Non-destructive removal (`confighub agent setup` then `confighub agent setup --remove`) | Removed ConfigHub hooks from `~/.codex/hooks.json` and binary copy; preserved unrelated `~/.codex/config.json` (`{"model":"gpt-5.5-codex","custom_user_setting":true}`) and kept `~/.confighub/agent-changes` intact | N/A |

## Known Boundaries

- Local hooks depend on the client invoking them (`codex` requires approving `/hooks` once) and are not a server-side access boundary.
- The patch reader (`internal/journal/patch.go`) skips unreadable files and unmatched patch hunks.
- For server-side production gates, pair with Cloud Hub (`hub.confighub.com` or self-hosted Helm) or optional Local Hub (`confighub/cub-server`).
