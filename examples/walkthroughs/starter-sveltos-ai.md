# AI for Sveltos fleets: opt-in AI setup pairing Sveltos with ConfigHub

**Sveltos** delivers and repairs add-ons across Kubernetes cluster fleets (`ClusterProfile`, `Profile`, `SveltosCluster`). **ConfigHub** (`cub sveltos` + ConfigHub plugin) adds offline fleet planning, rendered object schema checks, staged promotion (`staging` → `prod-eu` → `prod-us`), change reasons, and human approval before production clusters receive a release.

Unlike vendor-neutral CNCF tools where bundling is off the table, Sveltos already has a live [`confighub/sveltos-confighub`](https://github.com/confighub/sveltos-confighub) integration and a single maintainer team—making an **explicit, opt-in AI setup** (such as `sveltosctl ai setup`) or a **co-launched Sveltos community plugin** realistic today.

**1-Screen Claude Code Card** — Paste into Claude Code after running the opt-in setup: *"Run `cub sveltos plan` on `my-fleet.yaml` for staging and prod, check the rendered manifests with `cub config check`, and summarize any exclusions before touching a cluster."*

```text
╭─ ConfigHub × Sveltos · fleet ──────────────────────────────────╮
│ ├── Plan        ✓ 3 bases (ingress-nginx, kyverno, policies)   │
│ ├── Check       ✓ 91 objects schema-valid (cub config check)   │
│ ├── staging-eu  ✓ synced via Sveltos · rev 14                  │
│ └── prod-eu/us  ⏳ waiting for you   kyverno replicas: 2 → 4   │
│                 └── your gate: review onboard/apply.sh or      │
│                     approve stage promotion in ConfigHub       │
╰────────────────────────────────────────────────────────────────╯
```

## Ready-to-run partner kit

Everything in this walkthrough lives in [`examples/gitops-ai/sveltos/`](../gitops-ai/sveltos/README.md):

- [`sveltos-ai-setup.sh`](../gitops-ai/sveltos/sveltos-ai-setup.sh) — working opt-in prototype for `sveltosctl ai setup` (supports `--dry-run`, `--client claude|codex|both`, `--install-plugins`, and `--undo`)
- [`.claude/settings.json`](../gitops-ai/sveltos/.claude/settings.json) — project-scoped ConfigHub plugin declaration
- [`AGENTS.md`](../gitops-ai/sveltos/AGENTS.md) — fleet rules separating Sveltos (`sveltosctl`) from ConfigHub (`cub sveltos`)
- [`skills/sveltos-with-confighub/SKILL.md`](../gitops-ai/sveltos/skills/sveltos-with-confighub/SKILL.md) — reusable agent skill for Sveltos + ConfigHub

## Human

### Step 1 — Preview the opt-in AI setup (`--dry-run` first)

Run the prototype against your Sveltos fleet repository without changing anything first:

```sh
./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --dir /path/to/your-fleet-repo --client claude --dry-run
```

Then apply it (project-scoped only; never silently edits `~/.claude/`):

```sh
./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --dir /path/to/your-fleet-repo --client claude
```

Pass `--client codex` or `--client both` for Codex CLI, and add `--install-plugins` if you also want the script to run `claude plugin install confighub@confighub --scope project` and `cub plugin install confighub/sveltos-confighub@v0.15.0`.

### Step 2 — Export your fleet read-only and plan offline (zero cluster mutation)

Confirm your management cluster context, export your profiles and clusters (excluding Secrets), and let your AI run the offline plan:

```sh
kubectl config current-context
kubectl get clusterprofiles,sveltosclusters -A -o yaml > my-fleet.yaml
cub sveltos plan my-fleet.yaml --stage-label env --stages staging,prod
```

If a profile references policy ConfigMaps in `policyRefs`, export those ConfigMaps as separate YAML files (never Secrets) and pass them after `my-fleet.yaml`.

### Step 3 — Generate onboarding files and validate schemas before touching a cluster

```sh
cub sveltos apply my-fleet.yaml --stage-label env --stages staging,prod --out onboard
for base in onboard/*/; do
  name=$(basename "$base")
  cub config check "onboard/$name/$name.yaml"
done
```

Review `onboard/apply.sh` (and `onboard/handover.sh` for live profiles) yourself before running them on a disposable management cluster first. See the full [Bring your Sveltos fleet into ConfigHub](https://confighub.github.io/helm-expt/site/bring-sveltos-into-confighub.html) guide for staged rollout, `cub sveltos status --watch`, and recovery order.

### Undo it

Remove all project-scoped AI files cleanly in one command:

```sh
./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --undo --dir /path/to/your-fleet-repo
```

No cluster profiles, Sveltos controllers, or global agent settings are touched.

## Agent

When working inside a Sveltos fleet repo with [`AGENTS.md`](../gitops-ai/sveltos/AGENTS.md) and `sveltos-with-confighub`:

- **Start offline and read-only:** verify `kubectl config current-context`, run `sveltosctl show addons` / `cub sveltos plan`, and validate rendered files with `cub config check`.
- **Explain exclusions and Helm hooks clearly:** never pass `--include-hooks` without explicit human review.
- **Leave every live cluster step to the human operator:** never run `bash onboard/apply.sh`, `bash onboard/handover.sh`, `kubectl apply` on live `ClusterProfile`s, `cub variant approve`, or production `cub release publish` yourself.
- **Never export or print Secrets** or `sveltos-delivery` gateway tokens.

## For Sveltos maintainers

This kit is built to be tested directly with Sveltos users and adapted in either of two ways:

1. **An explicit `sveltosctl ai setup` subcommand:** embeds the exact same opt-in, project-scoped file writer with `--dry-run` and `--undo` so installing `sveltosctl` never surprises non-AI users, while AI users get Sveltos + ConfigHub working together in one command.
2. **A co-launched Sveltos edition of the ConfigHub plugin:** pairs `sveltos-with-confighub` with `cub sveltos` (`confighub/sveltos-confighub`) and leads with read-only offline `cub sveltos plan` + `cub config check` before any live cluster handover.
