<!-- walkthrough
id: story-30-yaml-configmap
starts_with: both
story: "30. Beyond .env: structured YAML (AppConfig/YAML) linked into a Kubernetes ConfigMap"
needs: [ConfigHub plugin or local/shared hub, a Go or Node service reading /etc/app/app.yaml]
budget_seconds: 180
-->
# Beyond `.env`: structured YAML (`AppConfig/YAML`) linked into a Kubernetes `ConfigMap`

Most teams default to flat `KEY=VALUE` environment variables out of Heroku habit. Once an app has real structure—like an internal phone-line router mapping Twilio numbers, business hours, voicemail greetings, and Slack channels—flat env vars turn unreadable. Here Claude builds a Go service configured via a structured `AppConfig/YAML` Unit that ConfigHub links into a Kubernetes `ConfigMap` mounted at `/etc/phoneline/phoneline.yaml`, hardened with Pod Security Standards (PSS), with an explicit choice between **rolling updates** (safe default for `replicas > 1`) and **opt-in hot reload** (for `replicas = 1` or dynamic rules).

## Quick start

You need: the ConfigHub plugin (and a local or shared hub for `AppConfig/YAML` → `ConfigMap` Unit links). Uses [`starters/yaml-configmap.yaml`](../../starters/yaml-configmap.yaml).

| | By hand | Ask your agent |
|---|---|---|
| Structure config as YAML | Keep structured routes in `phoneline.yaml` and link it into a `ConfigMap` mounted at `/etc/phoneline/phoneline.yaml` (step 1) | "Configure this service via a structured YAML file mounted at /etc/phoneline/phoneline.yaml rather than flat env vars." |
| Choose rollout lane | Keep ConfigMap hash on the Deployment for `replicas > 1` (rolling update), or opt into validated hot-reload + `/healthz` revision for `replicas = 1` (step 3) | "Use ConfigMap-hash rolling updates by default; only enable in-place hot reload if we validate YAML before swapping and expose confighub_revision on /healthz." |
| Address PSS & policy warnings | Remediate PSS securityContext warnings, and annotate deliberate choices like `replicas=1` with a reason (step 4) | "Fix the Pod Security Standards warnings, and record an explicit intent annotation explaining why this webhook bot intentionally runs replicas=1." |
| Resolve new image SHA | GitHub Actions pushes image only; RegistryBot updates the image SHA into ConfigHub without semver tag ceremony (step 5) | "Have GitHub Actions build and push the image only; let ConfigHub resolve the new image SHA into the Deployment for review." |

Without ConfigHub: structured config gets crammed into dozens of fragile flat env vars, or a mounted ConfigMap is mutated in place across all replicas simultaneously with zero rollout control and no record of which revision each pod loaded.

## Deeper dive

The rest of this page shows the exact `AppConfig/YAML` → `ConfigMap` link pattern, rolling updates vs. hot reload trade-offs, intentional policy exception annotations, the no-ceremony image SHA flow, and verification checks.

<details>
<summary>Show the full walkthrough</summary>

## Human

### What you need

A service reading `/etc/phoneline/phoneline.yaml`, the ConfigHub plugin, and a local or shared ConfigHub hub (`cub` CLI).

### Steps

1. Write structured application settings as YAML (`AppConfig/YAML`) instead of flat `KEY=VALUE` env vars:
   <!-- run: yaml-config -->
   ```sh
   mkdir -p ~/phoneline-demo/k8s
   cat > ~/phoneline-demo/phoneline.yaml <<'EOF'
   greeting: "Thanks for calling ConfigHub."
   routes:
     - number: "+15550100"
       slack_channel: "#support-voicemail"
       business_hours: "Mon-Fri 09:00-17:00 UTC"
   EOF
   ```
2. Mount the linked `ConfigMap` as a read-only filesystem volume at `/etc/phoneline/phoneline.yaml` inside a PSS-hardened `Deployment` (`runAsNonRoot: true`, `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true`, `capabilities.drop: [ALL]`):
   <!-- run: k8s-manifest -->
   ```sh
   cat > ~/phoneline-demo/k8s/deployment.yaml <<'EOF'
   apiVersion: apps/v1
   kind: Deployment
   metadata:
     name: phoneline
     annotations:
       confighub.com/policy-intent-replicas: "Single webhook receiver; Twilio retries on restart"
   spec:
     replicas: 1
     selector:
       matchLabels: { app: phoneline }
     template:
       metadata:
         labels: { app: phoneline }
       spec:
         securityContext: { runAsNonRoot: true }
         containers:
           - name: phoneline
             image: ghcr.io/confighubai/phoneline@sha256:example
             securityContext:
               allowPrivilegeEscalation: false
               readOnlyRootFilesystem: true
               capabilities: { drop: [ALL] }
             volumeMounts:
               - name: config
                 mountPath: /etc/phoneline
                 readOnly: true
         volumes:
           - name: config
             configMap: { name: phoneline-config }
   EOF
   ```
3. Choose the delivery lane deliberately:
   - **Safe default (`replicas > 1` or crash-capable settings):** Upload with **`cub mini upload --roll-on-configmap`** so ConfigHub keeps its `hash.confighub.com/<configmap>` annotation on the pod template and Kubernetes performs a **controlled rolling update** behind readiness probes (stopping after pod 1 fails instead of crashing every replica simultaneously) with Kubernetes-level revision visibility.
   - **Opt-in hot reload (`replicas = 1` or pure dynamic routing rules):** Use default `cub mini upload` (which deliberately omits the pod-template ConfigMap hash) only when the app validates YAML before swapping in memory and exposes the loaded revision on `/healthz`.
   - **Where this goes next — Immutable OCI Config Bundles (Kubernetes 1.36+ `volumes[].image`):** Even with `ConfigMap` hashes, mutating a `ConfigMap` in place in etcd means any autoscaled or rescheduled pod immediately boots with the new config, and etcd caps `ConfigMap`s at 1 MiB. When an app follows the **New 12-Factor** contract (loads structured config from `/etc/<app>/`, emits defaults via `--print-default-config`, and runs side-effect-free `--validate-config`), the exact same binary scales unchanged from a local file → a Kubernetes `ConfigMap` → a **digest-pinned ConfigHub OCI Config Bundle mounted directly by kubelet via Kubernetes 1.36+ Image Volumes (`volumes[].image`)** — true immutability across rollouts, multi-file bundles (such as Grafana dashboards alongside app YAML), and native PodSpec revision visibility.
   <!-- run: verify-files -->
   ```sh
   test -f ~/phoneline-demo/phoneline.yaml && test -f ~/phoneline-demo/k8s/deployment.yaml
   ```
4. Store `phoneline.yaml` as an `AppConfig/YAML` Unit linked to the `ConfigMap` Unit in the same variant, fix PSS trigger warnings, and record intentional exceptions (such as `replicas: 1`) with an explicit intent annotation and `--change-desc` reason:
   <!-- run: check-intent -->
   ```sh
   grep -q "confighub.com/policy-intent-replicas" ~/phoneline-demo/k8s/deployment.yaml
   ```
5. Keep CI dead simple (the no-ceremony hybrid flow): GitHub Actions builds and pushes the container image only (zero semver tag ceremony and zero GitOps YAML commit loops); RegistryBot picks up the new SHA and ConfigHub auto-resolves it into the `Deployment` Unit ready for staging or owner-approved production release.
   <!-- run: verify-pss -->
   ```sh
   grep -q "readOnlyRootFilesystem: true" ~/phoneline-demo/k8s/deployment.yaml
   ```

### Undo it

Delete `~/phoneline-demo`. No cluster or external service is modified by the local demo files.

## Agent

When building or configuring an app with nested or structured settings:

- **Follow the New 12-Factor app contract:** prefer `AppConfig/YAML` mounted at `/etc/<app>/<app>.yaml` over flat `.env` keys, expose `--print-default-config` (schema/defaults) and side-effect-free `--validate-config`, so the same binary scales unchanged from local files → `ConfigMap` mounts → Kubernetes 1.36+ immutable OCI Image Volumes (`volumes[].image`).
- **Default to ConfigMap-hash rolling updates (`cub mini upload --roll-on-configmap`)** whenever `replicas > 1` or a bad config could crash pods; only omit `--roll-on-configmap` for opt-in hot reload when the app validates YAML before swapping and reports its loaded revision on `/healthz`.
- **Remediate PSS and policy warnings cleanly:** fix security context issues directly, and for deliberate choices like `replicas=1`, ask the person and add an explicit intent annotation + `--change-desc` reason instead of ignoring the warning.

## Testing

<!-- agent-task: yaml-configmap -->
> Configure a PSS-hardened service reading structured YAML from /etc/phoneline/phoneline.yaml with an explicit intent annotation explaining why replicas=1 is deliberate.
<!-- agent-check yaml-configmap: test -f ~/phoneline-demo/phoneline.yaml && grep -q "readOnlyRootFilesystem: true" ~/phoneline-demo/k8s/deployment.yaml && grep -q "policy-intent-replicas" ~/phoneline-demo/k8s/deployment.yaml -->
<!-- next-step boundary=same-tier: share this setup with a teammate | Your structured YAML config and PSS-hardened manifest are ready. Want to export non-secret defaults as a 1-file MIT starter or share staging with a teammate via Story 29? -->

This proves: structured `AppConfig/YAML` linked into a Kubernetes `ConfigMap` mounted at `/etc/<app>/<app>.yaml` cleanly scales past flat `.env` files while keeping rolling-update safety (`replicas > 1`) vs. opt-in hot-reload (`replicas = 1`), PSS hardening, and explicit policy-intent annotations clear for both humans and coding agents.

</details>
