# Beyond Pipelines: Signed Agent Evidence (`cosign` / `SPIFFE`), Policy-Gated Promotions & Pull-Only Flux OCI

When AI agents multiply apps, environments, and configuration changes, imperative CI pipelines break down: coordination logic balloons and CI jobs end up holding broad production deploy credentials. Instead, a declarative lifecycle policy should govern first deploy, updates, and removal — backed by durable, verifiable evidence and pull-only cluster reconciliation.

This walkthrough demonstrates **what runs today** across **ConfigHub Agentic Tools** (offline `in-toto` + `DSSE` signatures verifiable with Sigstore `cosign` and `SPIFFE/SPIRE` workload identities, plus deterministic `cub bundle` OCI layouts) and **ConfigHub Hub** (`ChangeWorkflow` policy gates, immutable `Attestation` records, registry-only Flux pull tokens, and tracked removal) — and clearly names the **exact four gaps** where trust-at-the-edge goes further next.

## Quick start

You need: **ConfigHub Agentic Tools** (MIT, `v0.99.63`) and `git` for Step 1 (zero hub, zero account, optional `cosign` for third-party verification). Steps 2–3 connect to **Cloud Hub** (or a laptop **Local Hub** for prototyping) with Flux.

| Goal | By hand | Ask your agent |
| --- | --- | --- |
| Verify signed agent record offline | `CUB_MINI_RECORD_IN_REPO=1` then `cub agent changes --verify` + `cosign verify-blob-attestation` | "Record a config edit with in-repo signing, verify it with `cosign`, and prove tamper detection fails closed." |
| Sign with SPIFFE workload identity | Set `CUB_MINI_SIGNING_CERT`, `CUB_MINI_SIGNING_KEY`, `CUB_MINI_TRUST_BUNDLE` from `spiffe-helper` | "Configure SPIFFE SVID paths for this unattended agent and run `--verify` against the trust bundle." |
| Enforce lifecycle policy without CI prod creds | `cub changeworkflow get`, `cub changeorder list`, `cub variant approve --change-order` | "Show why this ChangeOrder is waiting for production and who can unblock it." |
| Deliver over pull-only OCI & track removal | `cub bundle build` + `cub bundle inspect` + Flux registry-only pull token | "Pack and inspect a SHA-256 OCI bundle and confirm Flux reconciles without hub write credentials." |

## Where *Beyond Pipelines* goes further (honest boundary)

In Ilya Dmitrichenko's *"Beyond Pipelines"* model, each environment verifies a full chain of signatures itself without trusting a central controller. Today, ConfigHub evaluates promotion gates on the hub and our plugin signs *local agent intent records* — not yet hub Releases or human Approval Attestations. Running a Local Hub uses the same upstream `cub-server` trust model, so it is a fast local testbed rather than a fix for these four gaps:

| Capability | What runs today | Open roadmap gap (next) |
| --- | --- | --- |
| **Environment checks signed evidence itself** | Plugin emits `in-toto` + `DSSE` + `SPIFFE` records checked by `cosign`; `cub bundle` builds SHA-256 OCI layouts. | Reuse that DSSE signing in `cub-server` to sign `Release` manifests & `Attestation`s and attach them as **OCI referrers** that Flux / Kyverno verify before apply. |
| **Observation / soak-time gates** | Built-in health checks current sync/health at gate time; custom Attestations can be posted via API. | In-cluster observer bot posting automatic `Health` Attestations after soak criteria (e.g., 3 days without crash & 1,000 requests). |
| **Separate signal vs. approval rights** | Workflow conditions can name allowed approvers. | Dedicated `Attest` permission separate from `Approve` so signal-reporting bots can never approve releases. |
| **Self-rollback, image digests & fleet removal** | 1-step human revert (`cub variant revert`); Unit delete blocked until Release removes it. | Cluster-side autonomous rollback, binding test Attestations to container image digests, and multi-env removal `ChangeOrder` confirmed by every cluster. |

## Human

### What you need

- **Step 1 (Zero Hub, offline):** **ConfigHub Agentic Tools** (`brew install confighub/tap/confighub-plugin` or `claude plugin install confighub@confighub`), `git`, and optionally Sigstore `cosign`.
- **Step 2 (Optional SPIFFE):** SPIRE 1.15.5+ and `spiffe-helper` writing SVID PEM files into the agent container.
- **Steps 3–4 (Hub + Flux):** ConfigHub Cloud Hub (`cub auth login`) or local prototype hub, plus a Flux cluster using `starter-kustomize-flux.md`.

### Steps

1. **Record a config change and verify its offline `in-toto` / `DSSE` signature with `cosign`:**

   ```bash
   # Verify all hash-chained signatures locally (fails CI if tampered)
   cub agent changes --verify

   # Verify with zero ConfigHub binary using standard Sigstore cosign
   cub agent changes --signing-key > key.pem
   cosign verify-blob-attestation \
     --key key.pem \
     --type https://confighub.com/agent-changes/record/v1 \
     --signature .cub-mini/changes/SESSION.record.intoto.json \
     --insecure-ignore-tlog \
     .cub-mini/changes/SESSION.record
   ```

   Expected output:

   ```text
   ok   session 255c6769: 1 turn signed, unchanged since (key e6ce0a1eb16e)
   Verified OK
   ```

   Edit a single number in `.cub-mini/changes/SESSION.record` and re-run `cub agent changes --verify`: it fails closed with `NOT` naming the exact tampered session, file, and turn.

2. **Sign unattended cluster agents with their own SPIFFE workload identity:**

   ```bash
   export CUB_MINI_SIGNING_CERT=/run/spire/svid.pem
   export CUB_MINI_SIGNING_KEY=/run/spire/key.pem
   export CUB_MINI_TRUST_BUNDLE=/run/spire/bundle.pem
   cub agent changes --verify
   ```

   Expected output:

   ```text
   ok   session night-1: 1 turn signed, unchanged since, by spiffe://example.org/ns/agents/sa/nightly-tuner
   ```

   When the platform team withdraws the SPIRE registration and the SVID expires, subsequent changes fail verification with `the workload identity expired` — never silently falling back to the machine key.

3. **Move promotion logic out of CI pipelines into declarative `ChangeWorkflow` policy:**

   ```bash
   cub changeworkflow get --space workflows shop-live-approval
   cub changeorder list --space shop-base
   cub variant approve --change-order shop-base/change-42
   ```

   Any refused promotion prints an explicit reason code (`NotReleased`, `Unhealthy`, `AttestationsMissing`) naming why it is waiting and who can unblock it. Approved `Attestation`s are write-once and tied to exact configuration revision hashes.

4. **Pack deterministic OCI bundles & reconcile pull-only with Flux (plus tracked removal):**

   ```bash
   cub bundle build config/ --out dist/shop.oci
   cub bundle inspect dist/shop.oci
   flux get sources oci,kustomizations -A
   ```

   Flux pulls digest-pinned Releases using a **registry-only token** that cannot touch the ConfigHub write API. When retiring an app, a deployed Unit cannot be deleted until a later Release empties and removes it from the cluster, preserving full history.

### Undo it

Remove `key.pem`, `dist/shop.oci`, and (if testing in a scratch repo) `.cub-mini/changes/`. To disable local signing temporarily during local experiments, set `CUB_MINI_SIGN=0`. On a hub, roll back any Release in one step with `cub variant revert`.

## Agent

When operating inside a repo or cluster using signed records and policy-gated promotions:

- Never edit or prune `.cub-mini/changes/` or `signatures.jsonl` during "cleanup" tasks — tampering immediately fails `cub agent changes --verify` and PR review checks.
- Never ask for production deploy credentials in CI; propose a `ChangeOrder` and report the waiting reason and required approver back to the user.
- When building config bundles with `cub bundle build`, treat any secret-scan or validation error as fail-closed and never bypass it.

## Testing

> In a scratch git repo with `CUB_MINI_RECORD_IN_REPO=1`, make one config edit, verify `cub agent changes --verify` and `cosign verify-blob-attestation` both pass, mutate one character in `SESSION.record`, and confirm `--verify` exits non-zero naming the tampered turn.

This proves: local agent records are cryptographically tamper-evident in standard Sigstore `in-toto`/`DSSE` format without trusting a hub, providing the exact signing primitive needed next for signed hub `Release` and `Attestation` OCI referrers.
