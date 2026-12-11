# Signed Agent Evidence (`cosign` / `SPIFFE`) & Policy-Gated OCI Promotions

Keep a tamper-evident cryptographic trail of every configuration edit your coding agents make — verified offline with standard Sigstore `cosign` or `SPIFFE` workload identities — and graduate to policy-gated promotions and pull-only Flux OCI delivery with zero production credentials in CI.

## Quick start

You need **ConfigHub Agentic Tools** (MIT, `v0.99.63`) and `git` for Step 1 (works 100% offline; optional `cosign` for independent verification). Steps 2–3 connect to **Cloud Hub** (or a local prototype hub) with Flux.

| Goal | By hand | Ask your agent |
| --- | --- | --- |
| Verify signed agent record offline | `CUB_MINI_RECORD_IN_REPO=1` then `cub agent changes --verify` + `cosign verify-blob-attestation` | "Record a config edit with in-repo signing, verify it with `cosign`, and prove tamper detection fails closed." |
| Sign with SPIFFE workload identity | Set `CUB_MINI_SIGNING_CERT`, `CUB_MINI_SIGNING_KEY`, `CUB_MINI_TRUST_BUNDLE` | "Configure SPIFFE SVID paths for this unattended agent and verify against the trust bundle." |
| Gate promotions with policy | `cub changeworkflow get`, `cub changeorder list`, `cub variant approve --change-order` | "Show why this ChangeOrder is waiting for production and who can approve it." |
| Deliver over pull-only OCI | `cub bundle build` + `cub bundle inspect` + Flux registry-only pull token | "Build and inspect a SHA-256 OCI bundle and confirm Flux pulls without hub write credentials." |

## Human

### What you need

- **Step 1 (Zero Hub, offline):** **ConfigHub Agentic Tools** (`brew install confighub/tap/confighub-plugin` or `claude plugin install confighub@confighub`), `git`, and optionally `cosign`.
- **Step 2 (Optional SPIFFE):** SPIRE 1.15.5+ with `spiffe-helper` writing PEM SVID files.
- **Steps 3–4 (Hub + Flux):** ConfigHub Cloud Hub (`cub auth login`) and a Flux cluster using `starter-kustomize-flux.md`.

### Steps

1. **Verify hash-chained `in-toto` / `DSSE` records offline with `cosign`:**

   ```bash
   # Verify signed turns locally (fails CI if tampered)
   cub agent changes --verify

   # Verify independently using Sigstore cosign (zero ConfigHub binary required)
   cub agent changes --signing-key > key.pem
   cosign verify-blob-attestation \
     --key key.pem \
     --type https://confighub.com/agent-changes/record/v1 \
     --signature .cub-mini/changes/SESSION.record.intoto.json \
     --insecure-ignore-tlog \
     .cub-mini/changes/SESSION.record
   ```

   Edit any line in `.cub-mini/changes/SESSION.record` and re-run `cub agent changes --verify`: it exits non-zero naming the exact tampered turn.

2. **Sign unattended cluster agents with SPIFFE workload identities:**

   ```bash
   export CUB_MINI_SIGNING_CERT=/run/spire/svid.pem
   export CUB_MINI_SIGNING_KEY=/run/spire/key.pem
   export CUB_MINI_TRUST_BUNDLE=/run/spire/bundle.pem
   cub agent changes --verify
   ```

   When SPIRE withdraws or expires the agent's certificate, subsequent edits fail verification rather than falling back to the host key.

3. **Move promotion checks out of CI scripts into declarative `ChangeWorkflow` policy:**

   ```bash
   cub changeworkflow get --space workflows shop-live-approval
   cub changeorder list --space shop-base
   cub variant approve --change-order shop-base/change-42
   ```

   CI only creates a `ChangeOrder` (holding zero production deploy credentials). Conditions are re-evaluated fresh on every promotion attempt, returning explicit waiting reasons (`NotReleased`, `Unhealthy`, `AttestationsMissing`).

4. **Pack digest-pinned OCI bundles & pull with Flux:**

   ```bash
   cub bundle build config/ --out dist/shop.oci
   cub bundle inspect dist/shop.oci
   flux get sources oci,kustomizations -A
   ```

   Flux reconciles Releases using a registry-only pull token that cannot call the ConfigHub write API. Deployed Units cannot be deleted until a Release empties and removes them.

### Current trust boundaries

- Local agent config records are signed as `in-toto` / `DSSE` envelopes today; hub `Release` manifests and human `Approval` Attestations are verified centrally on the hub (signing them as OCI referrers for cluster-side verification is on the roadmap).
- Built-in health gates check sync/health at promotion time; automated soak-time metrics gates and a separate `Attest` permission are future additions.

### Undo it

Remove `key.pem`, `dist/shop.oci`, and (in a scratch repo) `.cub-mini/changes/`. Set `CUB_MINI_SIGN=0` to disable local signing during experiments. On a hub, roll back any Release with `cub variant revert`.

## Agent

- Never modify or prune `.cub-mini/changes/` or `signatures.jsonl` during cleanup tasks.
- Never request production deploy credentials in CI; propose a `ChangeOrder` and report the waiting reason and approver.
- Treat any `cub bundle build` syntax or secret-scan error as fail-closed.

## Testing

> In a scratch git repo with `CUB_MINI_RECORD_IN_REPO=1`, make one config edit, confirm `cub agent changes --verify` and `cosign verify-blob-attestation` pass, alter one byte in `SESSION.record`, and confirm `--verify` exits non-zero naming the tampered turn.
