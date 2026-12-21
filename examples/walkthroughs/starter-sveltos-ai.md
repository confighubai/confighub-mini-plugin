<!-- walkthrough
id: starter-sveltos-ai
starts_with: plugin
starter: sveltos-ai
needs: [Claude Code or Codex CLI, Git, ConfigHub plugin, optional kubectl, sveltosctl, and cub sveltos]
budget_seconds: 120
-->
# AI for Sveltos fleets: opt-in AI setup pairing Sveltos with ConfigHub

**Sveltos** delivers and repairs add-ons across Kubernetes cluster fleets (`ClusterProfile`, `Profile`, `SveltosCluster`). **ConfigHub** (`cub sveltos` + ConfigHub plugin) adds offline fleet planning, rendered object schema checks, staged promotion (`staging` → `prod-eu` → `prod-us`), change reasons, and human approval before production clusters receive a release. Everything lives in [`examples/gitops-ai/sveltos/`](../gitops-ai/sveltos/README.md) — ready to test with Sveltos users or adapt as an explicit `sveltosctl ai setup` opt-in subcommand.

## Quick start

You need: a Sveltos fleet repository, Git, and Claude Code or Codex CLI. Existing `cub` users can install both plugins in one line each: `cub plugin install confighubai/confighub-mini-plugin` and `cub plugin install confighub/sveltos-confighub`.

| | By hand | Ask your agent |
|---|---|---|
| Preview opt-in setup | `./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --dir . --client claude --dry-run` (step 1) | "Preview what sveltos-ai-setup.sh would write in this fleet repo without changing anything." |
| Apply repo setup (or run non-globally in a Space) | `./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --dir . --client claude` (step 2), or launch non-globally with `cub agent run claude --space fleet-staging --test` | "Apply the project-scoped Sveltos + ConfigHub AI setup for Claude Code." |
| Plan, lock, & graduate changes | `cub sveltos plan my-fleet.yaml --stage-label env --stages staging,prod`, `cub config check`, and promote local `values.yaml` / `AppConfig/YAML` / K8s changes + guards via `cub local to-hub --space fleet-staging --yes` (step 4) | "Run cub sveltos plan on my-fleet.yaml, validate all rendered objects with cub config check, and promote our staging locks to ConfigHub." |
| Undo repo setup | `./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --undo --dir .` (step 5) | "Undo the Sveltos AI setup files from this repo and leave all ClusterProfiles untouched." |

Without ConfigHub: an AI agent with `sveltosctl` or `kubectl` can inspect live fleet status but cannot run offline staged promotion plans, schema-check rendered add-on manifests, or hold production fleet rollouts for human approval.

## Deeper dive

The rest of this page shows the working `sveltos-ai-setup.sh` opt-in prototype (`--dry-run`, `--client claude|codex|both`, `--install-plugins`, `--undo`), offline fleet planning and schema validation, agent rules, and verification checks.

<details>
<summary>Show the full walkthrough</summary>

## Human

### What you need

A Sveltos fleet repository, Git, and Claude Code or Codex CLI. Optional for live fleet export and offline planning: `kubectl`, `sveltosctl`, and [`confighub/sveltos-confighub`](https://github.com/confighub/sveltos-confighub).

### Steps

1. Preview the opt-in AI setup with `--dry-run` first (zero files modified).
   <!-- run: dry-run -->
   ```sh
   ./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --dir /path/to/your-fleet-repo --client claude --dry-run
   ```
2. Apply the project-scoped setup (writes `.claude/settings.json`, `AGENTS.md`, and `sveltos-with-confighub`; never silently edits `~/.claude/`). Pass `--client codex` or `--client both` for Codex CLI, and optionally `--install-plugins`.
   <!-- run: apply-setup -->
   ```sh
   ./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --dir /path/to/your-fleet-repo --client claude
   ```
3. Confirm your management cluster context and export profiles and clusters read-only (excluding Secrets).
   <!-- run: export-fleet -->
   ```sh
   kubectl config current-context
   kubectl get clusterprofiles,sveltosclusters -A -o yaml > my-fleet.yaml
   ```
4. Plan offline and schema-check every rendered base before touching any cluster (see the full [Bring your Sveltos fleet into ConfigHub](https://confighub.github.io/helm-expt/site/bring-sveltos-into-confighub.html) guide for staged rollout and recovery order).
   <!-- run: plan-and-check -->
   ```sh
   cub sveltos plan my-fleet.yaml --stage-label env --stages staging,prod
   cub sveltos apply my-fleet.yaml --stage-label env --stages staging,prod --out onboard
   for base in onboard/*/; do name=$(basename "$base"); cub config check "onboard/$name/$name.yaml"; done
   ```
5. Undo all project-scoped AI files cleanly in one command at any time; no `ClusterProfile`, Sveltos controller, or global agent config is touched.
   <!-- run: undo-setup -->
   ```sh
   ./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --undo --dir /path/to/your-fleet-repo
   ```

### Undo it

Run `./examples/gitops-ai/sveltos/sveltos-ai-setup.sh --undo --dir /path/to/your-fleet-repo`. No cluster profiles, Sveltos controllers, or global agent settings are touched.

## Agent

When working inside a Sveltos fleet repo with [`AGENTS.md`](../gitops-ai/sveltos/AGENTS.md) and `sveltos-with-confighub`:

- **Start offline and read-only:** verify `kubectl config current-context`, run `sveltosctl show addons` / `cub sveltos plan`, and validate rendered files with `cub config check`.
- **Explain exclusions and Helm hooks clearly:** never pass `--include-hooks` without explicit human review.
- **Leave every live cluster step to the human operator:** never run `bash onboard/apply.sh`, `bash onboard/handover.sh`, `kubectl apply` on live `ClusterProfile`s, `cub variant approve`, or production `cub release publish` yourself.
- **Never export or print Secrets** or `sveltos-delivery` gateway tokens.

## Testing

<!-- agent-task: deploy -->
> Run sveltos-ai-setup.sh --dry-run first, then apply the project-scoped Sveltos + ConfigHub AI setup for Claude Code in this fleet repo.
<!-- agent-check deploy: test -f .claude/settings.json && grep -q 'confighub@confighub' .claude/settings.json && test -f AGENTS.md && test -f .claude/skills/sveltos-with-confighub/SKILL.md -->
<!-- agent-task: update -->
> Also add Codex skill wiring via sveltos-ai-setup.sh --client both without touching any ClusterProfile manifests.
<!-- agent-check update: test -f .claude/skills/sveltos-with-confighub/SKILL.md && test -f AGENTS.md -->
<!-- agent-task: undo -->
> Revert the Sveltos AI setup files with sveltos-ai-setup.sh --undo and confirm no fleet manifests were modified.
<!-- agent-check undo: test ! -f .claude/settings.json && test ! -f .claude/skills/sveltos-with-confighub/SKILL.md -->
<!-- agent-task: move -->
> Explain how to move offline-validated Sveltos bases into a shared ConfigHub hub for staged promotion (staging to prod-eu to prod-us) without applying to live clusters yourself.
<!-- agent-check move: grep -q 'cub sveltos' examples/gitops-ai/sveltos/AGENTS.md -->
<!-- agent-task: delete -->
> Ensure every generated Sveltos AI setup file is cleanly removed from the repository.
<!-- agent-check delete: test ! -f .claude/settings.json && test ! -f AGENTS.md -->
<!-- next-step boundary=plugin-to-mini: run offline cub sveltos plan | Your Sveltos repo now has project-scoped AI setup with --dry-run and --undo. Want to run offline cub sveltos plan and schema checks against a fleet export? -->

This proves: an explicit opt-in Sveltos AI setup (`sveltos-ai-setup.sh`, adaptable as `sveltosctl ai setup` or a co-launched Sveltos plugin) installs cleanly with `--dry-run` and `--undo`, never surprises non-AI users, and enforces read-only offline planning and schema checks before any live cluster handover.

</details>
