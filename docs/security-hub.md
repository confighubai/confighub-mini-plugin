# For a security review: the ConfigHub hub (local and self-hosted)

This page is for a platform or security team reviewing the ConfigHub hub itself — either the Local Hub (`confighub/cub-server`) on a developer's laptop or a self-hosted ConfigHub hub in your own Kubernetes cluster. For what the Claude Code plugin does on a developer's computer with no hub, see [For a security review: what the Claude plugin does](security.md).

A **hub** is a ConfigHub server and PostgreSQL database that stores your apps' settings, the reason for each value, and an immutable record of who approved each change.

## Network surface

- **Local Hub (`confighub/cub-server`):** Apple Silicon Macs only, [Evaluation License](https://github.com/confighub/cub-server/blob/main/EVALUATION-LICENSE.txt) (free for local development and evaluation; not for production hosting; full terms shown on install). The ConfigHub server, Web UI, and bundled PostgreSQL listen on loopback (`127.0.0.1`) only, stored in `~/.confighub/local` (**~125 MB download; ~490 MB on disk after first start including download cache**). Nothing listens on external network interfaces, no Docker daemon is required, and no account or outbound cloud connection is needed once downloaded. Linux and Intel Mac users use **Cloud Hub** (`cub auth login`) or a local `kind` cluster.
- **Self-hosted hub in Kubernetes:**
  - **Install:** Packaged [Helm chart (`charts/confighub-hub/`)](../charts/confighub-hub/README.md) ([install, upgrade, and backup guide](self-hosted-helm.md)).
  - **Runtime:** Non-root container behind your Ingress/TLS with a `PersistentVolumeClaim` for PostgreSQL.
  - **Human sign-in:** Corporate OIDC/SAML SSO via `cub auth login --server https://...` (Dex, Okta, Entra ID; tested end to end with `helm install` + `helm upgrade` in `kind` + Dex).
  - **CI auth:** Scoped service account keys restricted to the target Space; `cub repo record-pr --from-github` pulls verified `APPROVED` reviewers directly from the GitHub API.

## What is stored in PostgreSQL

- **Configuration copies and revisions:** Non-secret settings (`base`, `staging`, `live`), mutation ownership (which values belong to an app vs. a shared starter), and the reason recorded for each change.
- **Immutable attestations:** Server-timestamped records tied to the authenticated user or service account, including:
  - `Approval` attestations recording who approved a change order and revision.
  - `PullRequestReview` attestations (`cub repo record-pr`) recording repository, PR number, base and head commits, author, GitHub approvers, changed file/value counts, redacted summary note, and the SHA-256 digest of the redacted review.
  - `AgentRecord` and `ModelUse` attestations (when turned on) recording signed agent session digests and token counts.
- **Data location (Local Hub):** All state for the Local Hub lives under `~/.confighub/local` (PostgreSQL data directory, server logs, PID files, download cache, and `EVALUATION-LICENSE.txt`). Your repository files are not rewritten.

## Credential redaction and boundaries

- **Credentials stay out of the hub by default.** Values whose names or shapes look like credentials (passwords, tokens, API keys, URLs with embedded passwords, Kubernetes `Secret` `data`/`stringData`) are skipped when adopting from files or hosts (`Vercel`, `Fly`, `Heroku`, `Unikraft`), and are redacted before `cub repo record-pr` writes claims or notes.
- **Scoped agent keys & local sandbox boundary:** An agent's service account key can propose changes to `live` and update `staging`, and is refused by the server if it tries to approve `live`, read owner-only secrets, or act outside its Spaces. On a laptop where the agent runs as the same Unix user, this isolation depends on the agent running inside **Claude Code's sandbox** (configured in `.claude/settings.local.json` with deny rules for `~/.confighub/keys`, plus `autoAllowBashIfSandboxed: true` by default — or `autoAllowBashIfSandboxed: false` when `CUB_MINI_MODE=team` or `CUB_MINI_AUTO_ALLOW_BASH=0` is set) or as a separate OS user—outside the sandbox, a same-user process could read `~/.confighub/keys`. Revoking a key stops future requests (existing short-lived sessions expire within 24 hours).
- **Shared-hub author rule:** On a shared hub with a `ChangeWorkflow`, production approval requires an eligible attester who did not write the change—so **agents must run under their own service account** rather than a human's personal sign-in.
- **Host delivery boundaries (person-only):** When delivering approved changes to Vercel, Fly, Heroku, or Unikraft, **both approval (`cub inbox approve BASE/ORDER`) and delivery (`cub repo deliver`) are person steps run in your own terminal**; an agent session cannot approve, deliver, or redirect the target host (and rolling back production is also approval-gated).

## Binaries, upgrades, and backups

- **Verification & source:** The Local Hub is installed exclusively from official [`confighub/cub-server`](https://github.com/confighub/cub-server) (`cub plugin install confighub/cub-server && cub server local up`; [current release](install-mini.md#the-current-release)). The MIT Zero-Hub plugin (`confighubai/confighub-mini-plugin`) ships prebuilt client binaries verified against `SHA256SUMS` before unpacking and never redistributes the server binary.
- **macOS note:** macOS binaries are currently not Apple-notarized (downloaded via `curl`, they run without Gatekeeper prompts).
- **Upgrades (Local Hub):** Run `cub plugin upgrade server && cub server local up --upgrade` to migrate an existing Local Hub's PostgreSQL schema in place, preserving all Spaces, Units, revisions, waiting orders, and attestations.
- **Backups and exit:** Export any app back to plain files with `cub local copy APP --variant live --to-dir DIR`, or hand a GitOps app back to Git with `cub repo back-to-git APP --variant live --repo DIR` without restarting pods.

## Stopping and removing a local hub

- **Stop processes (keep data):** `cub local stop`
- **Remove everything (processes, PostgreSQL data, and local hub state):**

  ```sh
  cub local uninstall --delete-data
  ```

For removing the plugin and its local record as well, see [going back](journeys/going-back.md).
