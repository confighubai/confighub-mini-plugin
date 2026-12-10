# Agent Config Intent Record & Interop Spec (v1)

This page defines the open, MIT-licensed file, JSON, attestation, and terminal-signal formats shipped by `confighub-plugin` (`v0.99.59+`). Any coding-agent harness, sandbox, terminal multiplexer, or CI check can read, verify, or emit these formats with zero ConfigHub server and zero proprietary SDK.

## 1. On-disk session journal (`entries.jsonl` / `.cub-mini/changes/<session>.record`)

Each coding-agent session writes one UTF-8 JSON Lines (`.jsonl`) file per session under `$CUB_MINI_CHANGES_DIR/<project-key>/<session>/entries.jsonl` (default `$HOME/.confighub/agent-changes/<project-key>/<session>/entries.jsonl`), or inside the repository at `.cub-mini/changes/<session>.record` when `CUB_MINI_RECORD_IN_REPO=1`.

One line is one `Entry`:

```json
{
  "at": "2026-12-06T22:10:04Z",
  "what": "change",
  "file": "app-config.json",
  "kind": "json",
  "values": [
    {
      "path": "RATE_LIMIT",
      "old": "100",
      "new": "600",
      "reason": "Raise RATE_LIMIT for Saturday's sale"
    }
  ]
}
```

### `Entry` fields

| Field | Type | Required | Meaning |
|---|---|---|---|
| `at` | RFC 3339 UTC timestamp | yes | When the hook observed the event. |
| `what` | string | yes | Event discriminator: `prompt`, `change`, `command`, `said`, `decision`, `model`, or `usage`. |
| `text` | string | no | Prompt text, assistant summary, or decision note (truncated at 1,500 bytes; credentials scrubbed). |
| `file` | string | no | Repository-relative config file path (`.env`, JSON, YAML, Helm, Terraform, etc.). |
| `kind` | string | no | Detected config format (`env`, `json`, `yaml`, `toml`, `hcl`, `k8s`, etc.). |
| `values` | `Value[]` | no | Structured per-key diff entries for `what: "change"` or config-mutating commands. |
| `whole` | bool | no | `true` when the file changed but could not be parsed into structured key/value paths. |
| `agent` | string | no | Subagent identifier when a delegated subagent made the edit. |
| `outside` | string | no | Best-effort source when an edit occurred outside a hooked agent session. |
| `command` | object | no | Observed CLI invocation for `what: "command"` (with credential arguments scrubbed). |
| `usage` | object | no | Model token/cost usage snapshot when `CUB_MINI_USAGE` is enabled. |
| `revisions` | array | no | Hub revision references when connected to a Cloud or Local Hub. |
| `turn` | string | no | Turn identifier linking cost/usage entries back to a request turn. |

### `Value` fields

| Field | Type | Required | Meaning |
|---|---|---|---|
| `path` | string | yes | Key or structured field path (e.g. `RATE_LIMIT`, `Deployment/api/spec.replicas`). |
| `old` | string | no | Prior value before the edit (omitted when `hidden: true` or newly added). |
| `new` | string | no | New value after the edit (omitted when `hidden: true` or removed). |
| `hidden` | bool | no | `true` for redacted credentials — neither `old` nor `new` is persisted. |
| `reason` | string | no | Explicit reason recorded for this value. |
| `unknown` | bool | no | `true` when a CLI mutated a key whose value came from stdin/file rather than argv. |
| `chose` | string | no | Agent's own summary of what it chose in that turn. |
| `weighed` | string | no | Alternatives the agent considered or set aside in that turn. |

## 2. Tamper-evident attestation (in-toto + DSSE + `cosign`)

By default (`CUB_MINI_SIGN=1`), each entry is chained and signed into `signatures.jsonl` beside the session folder (or `<session>.record.intoto.json` when `CUB_MINI_RECORD_IN_REPO=1`) as a standard **in-toto statement** wrapped in a **DSSE envelope**:

- **Predicate type:** `https://confighub.com/agent-changes/record/v1`
- **Verification without ConfigHub:**
  ```sh
  cub agent changes --signing-key > key.pem
  cosign verify-blob-attestation \
    --key key.pem \
    --type https://confighub.com/agent-changes/record/v1 \
    --signature .cub-mini/changes/SESSION.record.intoto.json \
    --insecure-ignore-tlog \
    .cub-mini/changes/SESSION.record
  ```

See [Signed records](signed-records.md) for verification semantics and CI exit codes.

## 3. CLI JSON envelope (`--json`)

Both `cub agent changes --json` and `cub agent why <KEY> --json` emit a single bounded, deterministic JSON object (`ChangesEnvelope`). When an agent harness environment variable (`CLAUDECODE`, `CLAUDE_CODE_ENTRYPOINT`, `CODEX_CI`, `CODEX_SANDBOX`, or `CONFIGHUB_AGENT_MODE`) is set and `--limit` is omitted, `agentMode` is `true` and results cap at 50 rows with `truncated: true`.

```json
{
  "project": "/work/payments-api",
  "query": "RATE_LIMIT",
  "agentMode": false,
  "limit": 50,
  "total": 1,
  "truncated": false,
  "changes": [
    {
      "file": "app-config.json",
      "key": "RATE_LIMIT",
      "from": "100",
      "to": "600",
      "asked": "Raise RATE_LIMIT from 100 to 600 in app-config.json for Saturday's sale.",
      "session": "sess-1",
      "at": "2026-12-06T22:10:04Z"
    }
  ]
}
```

| Field (`ChangeRecord`) | Type | Meaning |
|---|---|---|
| `file` | string | Relative config file path. |
| `key` | string | Key or structured field path. |
| `from` / `to` | string (optional) | Prior and new values; both omitted when `hidden: true`. |
| `hidden` | bool (optional) | `true` if credential redaction suppressed the values. |
| `asked` | string (optional) | User prompt that initiated the edit. |
| `reason` | string (optional) | Recorded rationale for the key. |
| `session` | string (optional) | Originating session ID. |
| `outside` | string (optional) | Source when changed outside a hooked agent session. |
| `at` | RFC 3339 UTC timestamp | Timestamp of the change. |

## 4. Terminal hold signals (OSC 7501)

Starting in `v0.99.53`, whenever a `PreToolUse` hook denies an edit or production command, the plugin writes one **OSC 7501 Program Status Protocol** escape sequence directly to `/dev/tty` (`O_WRONLY|O_NOCTTY|O_NONBLOCK`, never `stdout` or `stderr`):

- **Hold fired (`PreToolUse` deny):**
  ```text
  ESC ] 7501 ; state=blocked:kind=permission:app=confighub:id=confighub-hold:msg=<base64-std> ESC \
  ```
  `msg` is standard Base64 of a single-line, credential-scrubbed summary capped at 120 Unicode runes (e.g. `ConfigHub: held direct prod command (fly secrets)`).
- **Hold cleared (`UserPromptSubmit`):**
  ```text
  ESC ] 7501 ; state=clear:app=confighub:id=confighub-hold ESC \
  ```
- **Opt-out & safety:** Set `CUB_MINI_OSC7501=0` to disable. Emission is automatically suppressed when `CI=true|1|yes` or when no controlling `/dev/tty` exists.

Any terminal or multiplexer implementing OSC 7501 (Superlogical Rex, Ghostty / `libghostty`, Kitty, Zellij) consumes these signals out of the box — see [Rex + OSC 7501](rex.md).

## 5. Three-layer attribution & automatic return address (`v0.99.59+`)

When an operator sees a change in the ConfigHub Web GUI (`hub.confighub.com` or `cub server local open`) or `cub audit get`, answering *who*, *why*, and *where to resume* requires three distinct layers:

| Layer | Question answered | Mechanism |
|---|---|---|
| **1. Identity & Auth** | Who is allowed to write? | Cryptographic **ServiceAccount** keypair (or human login). Never a self-declared env var. |
| **2. Task & Intent** | What human request or task caused the change? | `--change-desc`, `ChangeOrder`/`ChangeSet`, and local `asked` / `reason` / `chose` / `weighed` fields. |
| **3. Return Address** | Which harness, machine, and session ran it? | `CONFIGHUB_AGENT` (`<harness>-<host>-<short-session-id>`) + `CONFIGHUB_SESSION_ID` (`<full-session-id>`) + cross-harness active-session marker. |

Starting in `v0.99.59`, **all three coding-agent harnesses** (`claude`, `codex`, and `agy`) participate identically:
- **Claude Code:** `SessionStart` writes `CONFIGHUB_AGENT=claude-<host>-<short-id>` and `CONFIGHUB_SESSION_ID` into `$CLAUDE_ENV_FILE` automatically (when not already set by the user), using Go's `os.Hostname()` so macOS sessions work even when shell `$HOSTNAME` is unset.
- **Claude Code, Codex CLI, and Google Antigravity (`agy`):** `SessionStart`, `UserPromptSubmit`, and `PreToolUse` atomically write a fresh `0600` active-session marker at `$CUB_CONFIG/active-session/<project-key>.json` (default `$HOME/.confighub/active-session/<project-key>.json`, 15 s freshness TTL) containing `{agent, harness, host, session_id, cwd, explicit, updated_at}`. An explicit `CONFIGHUB_AGENT` environment variable always wins (`"explicit": true`).
- **Read-only inspection (`cub agent status [--dir DIR] [--json]`):** Prints the resolved agent ID and source, `session_id`, project mode (`Zero Hub mode` or adopted app), scoped profile, ledger path, and marker path with zero network access and zero mutations.

Any `cub` command (`v0.11.31+`) invoked inside a session stamps `User-Agent: cub/v0.11.x (agent: <harness>-<host>-<short-id>)` into `cub revision get`, `cub audit get`, and the ConfigHub Web GUI so an operator can trace a change straight back to the originating machine and session (`claude --resume <CONFIGHUB_SESSION_ID>` or matching Codex/Antigravity folder).

## 6. Relational operational memory vs. flat markdown notes

Generic agent memory layers and flat `HANDOFF.md` / Obsidian vaults tend to fail across teams for two reasons: prose summaries decay across chained handoffs, and unlinked notes go stale while bloating every context window.

ConfigHub takes a narrower, relational approach:
- **Git, PRs, and issues** stay the owner of application source code and code design docs.
- **ConfigHub** stores **operational & configuration memory** — rationales (`reason`), weighed alternatives (`chose` / `weighed`), refused `ChangeOrder` notes, and guardrail intents — **linked directly to the live `Space`, `Component`, `Unit`, and `Field` paths they govern**.
- Because every record is keyed to a real object in the relational graph, hooks and CLI/MCP lookups surface only the memories attached to the exact `Unit` or file an agent is about to edit (graph-scoped progressive disclosure), and human-gated workflows (`cub draft propose`, `cub changeorder list`, `cub variant approve`, ConfigHub Web GUI) promote validated session findings into shared team state.
