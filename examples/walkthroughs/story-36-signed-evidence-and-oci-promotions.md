<!-- walkthrough
id: story-36-signed-evidence-and-oci-promotions
starts_with: both
story: "36. Verify a signed agent record before promotion"
needs: [ConfigHub plugin, git]
budget_seconds: 180
-->
# Signed Agent Evidence (`cosign` / `SPIFFE`) & Policy-Gated OCI Promotions

Keep a tamper-evident cryptographic trail of every configuration edit your coding agents make — verified offline with standard Sigstore `cosign` or `SPIFFE` workload identities — and graduate to policy-gated promotions and pull-only Flux OCI delivery with zero production credentials in CI.

## Quick start

You need: **ConfigHub Agentic Tools** (MIT, `v0.99.63`) and `git` for Step 1 (works 100% offline; optional `cosign` for independent verification). The promotion and delivery steps connect to **Cloud Hub** (or a local prototype hub) with Flux.

| | By hand | Ask your agent |
| --- | --- | --- |
| Verify signed agent record offline | `CUB_MINI_RECORD_IN_REPO=1` then `cub agent changes --verify` + `cosign verify-blob-attestation` | "Record a config edit with in-repo signing, verify it with `cosign`, and prove tamper detection fails closed." |
| Sign with SPIFFE workload identity | Set `CUB_MINI_SIGNING_CERT`, `CUB_MINI_SIGNING_KEY`, `CUB_MINI_TRUST_BUNDLE` | "Configure SPIFFE SVID paths for this unattended agent and verify against the trust bundle." |
| Gate promotions with policy | `cub changeworkflow get`, `cub changeorder list`, `cub variant approve --change-order` | "Show why this ChangeOrder is waiting for production and who can approve it." |
| Deliver over pull-only OCI | `cub bundle build` + `cub bundle inspect` + Flux registry-only pull token | "Build and inspect a SHA-256 OCI bundle and confirm Flux pulls without hub write credentials." |

Without ConfigHub: the reviewer needs another source for the setting, the request and a signed record they can check.

## Deeper dive

Start with a signed record of one settings change in a disposable repo. The later steps show where workload identity, owner approval and a Flux pull fit when you connect a hub.

## Human

### What you need

- **Steps 1–2 (Zero Hub, offline):** **ConfigHub Agentic Tools** (`brew install confighub/tap/confighub-plugin` or `claude plugin install confighub@confighub`), `git`, and optionally `cosign`.
- **Step 3 (Optional SPIFFE):** SPIRE 1.15.5+ with `spiffe-helper` writing PEM SVID files.
- **Steps 4–5 (Hub + Flux):** ConfigHub Cloud Hub (`cub auth login`) and a Flux cluster using `starter-kustomize-flux.md`.

### Steps

1. **Record one change in a scratch repository.** Start your agent from that folder with `CUB_MINI_RECORD_IN_REPO=1` and ask it to change one non-secret setting. Finish the turn. Check that `.cub-mini/changes/` holds a `.record` file.

2. **Verify hash-chained `in-toto` / `DSSE` records offline with `cosign`:**

   <!-- run: verify-record -->
   ```sh
   report=$(cub agent changes --verify) || exit 1
   printf '%s\n' "$report"
   printf '%s\n' "$report" | grep -Eq '^[[:space:]]*ok[[:space:]].*signed, unchanged since'
   ```

   With cosign installed, substitute your record’s session ID for `SESSION`:

   ```sh
   # Verify independently using Sigstore cosign (zero ConfigHub binary required)
   cub agent changes --signing-key > key.pem
   cosign verify-blob-attestation \
     --key key.pem \
     --type https://confighub.com/agent-changes/record/v1 \
     --signature .cub-mini/changes/SESSION.record.intoto.json \
     --insecure-ignore-tlog \
     .cub-mini/changes/SESSION.record
   ```

   In a disposable copy of the repo, alter one byte of the signed record and re-run `cub agent changes --verify`: it exits non-zero naming the exact tampered turn.

3. **Sign unattended cluster agents with SPIFFE workload identities:**

   ```bash
   export CUB_MINI_SIGNING_CERT=/run/spire/svid.pem
   export CUB_MINI_SIGNING_KEY=/run/spire/key.pem
   export CUB_MINI_TRUST_BUNDLE=/run/spire/bundle.pem
   cub agent changes --verify
   ```

   When SPIRE withdraws or expires the agent's certificate, subsequent edits fail verification rather than falling back to the host key.

4. **Move promotion checks out of CI scripts into declarative `ChangeWorkflow` policy:**

   ```bash
   cub changeworkflow get --space workflows shop-live-approval
   cub changeorder list --space shop-base
   cub variant approve --change-order shop-base/change-42
   ```

   CI only creates a `ChangeOrder` (holding zero production deploy credentials). Conditions are re-evaluated fresh on every promotion attempt, returning explicit waiting reasons (`NotReleased`, `Unhealthy`, `AttestationsMissing`).

5. **Pack digest-pinned OCI bundles & pull with Flux:**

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

<!-- agent-task: verify-record -->
> In a scratch git repo with `CUB_MINI_RECORD_IN_REPO=1`, make one config edit, confirm `cub agent changes --verify` and `cosign verify-blob-attestation` pass, alter one byte in `SESSION.record`, and confirm `--verify` exits non-zero naming the tampered turn.
<!-- agent-check verify-record: report=$(cub agent changes --verify) && printf '%s\n' "$report" | grep -Eq '^[[:space:]]*ok[[:space:]].*signed, unchanged since' -->

This proves: the offline check requires a signed, unchanged record. Repeat verification on the original after trying tampering in its disposable copy. Checking a local signature does not verify an approval in the hub or a running Flux deployment.
