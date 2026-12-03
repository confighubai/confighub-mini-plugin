<!-- walkthrough
id: story-31-oci-config-bundles
starts_with: plugin
story: "31. New 12-Factor app contract + immutable OCI Config Bundles via Kubernetes 1.36+ Image Volumes"
needs: [ConfigHub plugin (v0.99.40+), a service supporting --config and --validate-config]
budget_seconds: 180
-->
# New 12-Factor & Immutable OCI Config Bundles (Kubernetes 1.36+ Image Volumes)

Mutating a Kubernetes `ConfigMap` in place in etcd is a hidden rollout trap: the moment `ConfigMap` data changes, any autoscaled or restarted pod boots immediately with the new config while existing pods keep running the old one — skewing the fleet with no atomic rollback and capping bundles at etcd's 1 MiB limit. When a service follows the three-rule **New 12-Factor** app contract (`--config /etc/<app>/<app>.yaml`, `--print-default-config`, and side-effect-free `--validate-config`), **`confighub mini bundle build`** validates every file, blocks leaked secrets, and produces a deterministic, digest-pinned OCI Image Layout ready to mount directly via Kubernetes 1.36+ **`volumes[].image`**.

## Quick start

You need: the ConfigHub plugin (`v0.99.40+`) and a service implementing `--config`, `--print-default-config`, and side-effect-free `--validate-config` (20-line Go example below).

| | By hand | Ask your agent |
|---|---|---|
| Scaffold bundle + `.confighub-bundle.yaml` | `confighub mini bundle init --dir config --mount /etc/phoneline --validate-cmd "go run ./main.go --validate-config --config config/phoneline.yaml"` (step 2) | "Scaffold `.confighub-bundle.yaml` for `/etc/phoneline` and wire `--validate-config` so every edit auto-validates." |
| Validate & auto-catch bad config | `confighub mini bundle validate` (step 3) | "Validate the bundle YAML, run `--validate-config`, and block any leaked secrets before building." |
| Build deterministic OCI bundle | `confighub mini bundle build --out dist/phoneline-bundle.oci` · `confighub mini bundle inspect dist/phoneline-bundle.oci` (step 4) | "Build a deterministic OCI Image Layout from `config/` and print its reproducible `sha256:` digest." |
| Emit PSS-hardened K8s 1.36+ `volumes[].image` PodSpec | `confighub mini bundle podspec --app phoneline --ref ghcr.io/acme/phoneline-config@sha256:... --mount /etc/phoneline` (step 5) | "Emit a PSS-hardened Kubernetes 1.36+ `volumes[].image` PodSpec mounting the digest-pinned OCI Config Bundle read-only at `/etc/phoneline`." |

Without ConfigHub: mutating a `ConfigMap` in etcd drifts newly autoscaled or restarted pods ahead of a rollout, invalid config only surfaces in crash-looping containers, and hand-rolling OCI layers breaks determinism and digest pinning.

## Deeper dive

The rest of this page shows a 20-line New 12-Factor Go service, `.confighub-bundle.yaml` `PostToolUse` hook auto-validation, deterministic `confighub mini bundle build` + `inspect`, PSS-hardened Kubernetes 1.36+ `volumes[].image` PodSpec generation, and verification checks.

<details>
<summary>Show the full walkthrough</summary>

## Human

### What you need

The ConfigHub plugin (`v0.99.40+`) and Go 1.22+ (or any binary implementing `--config`, `--print-default-config`, and `--validate-config`). No Kubernetes cluster or registry account is needed to build and inspect the local OCI Image Layout.

### Steps

1. Write a 20-line **New 12-Factor** Go service that reads structured YAML from `--config /etc/phoneline/phoneline.yaml`, emits defaults via `--print-default-config`, and runs side-effect-free `--validate-config`:
   <!-- run: new-12-factor-app -->
   ```sh
   mkdir -p ~/oci-bundle-demo/config && cd ~/oci-bundle-demo
   cat > main.go <<'EOF'
   package main

   import (
   	"flag"
   	"fmt"
   	"os"
   	"strings"
   )

   const defaultYAML = "greeting: \"Hello from ConfigHub\"\ntimeout_seconds: 5\n"

   func main() {
   	cfg := flag.String("config", "/etc/phoneline/phoneline.yaml", "config file")
   	printDef := flag.Bool("print-default-config", false, "emit default YAML")
   	validate := flag.Bool("validate-config", false, "validate config without starting")
   	flag.Parse()
   	if *printDef { fmt.Print(defaultYAML); return }
   	raw, err := os.ReadFile(*cfg)
   	if err != nil || !strings.Contains(string(raw), "greeting:") || strings.Contains(string(raw), "timeout_seconds: -") {
   		fmt.Fprintf(os.Stderr, "invalid config %s\n", *cfg); os.Exit(1)
   	}
   	if *validate { fmt.Println("config valid"); return }
   	fmt.Printf("loaded %d bytes from %s\n", len(raw), *cfg)
   }
   EOF
   ```
2. Generate `config/phoneline.yaml` from `--print-default-config` and scaffold `.confighub-bundle.yaml` with `confighub mini bundle init`. Declaring `validate_cmd` in `.confighub-bundle.yaml` lets ConfigHub's `PostToolUse` hook automatically run `--validate-config` after every agent edit:
   <!-- run: bundle-init -->
   ```sh
   cd ~/oci-bundle-demo
   go run ./main.go --print-default-config > config/phoneline.yaml
   confighub mini bundle init \
     --dir config \
     --mount /etc/phoneline \
     --validate-cmd "go run ./main.go --validate-config --config config/phoneline.yaml"
   cat .confighub-bundle.yaml
   ```
3. Run `confighub mini bundle validate` to verify valid YAML passes, confirm an invalid setting (`timeout_seconds: -1`) or accidental secret is caught before packaging, and restore valid defaults:
   <!-- run: bundle-validate -->
   ```sh
   cd ~/oci-bundle-demo
   confighub mini bundle validate
   printf 'greeting: "Bad"\ntimeout_seconds: -1\n' > config/phoneline.yaml
   confighub mini bundle validate || echo "caught invalid config before build"
   go run ./main.go --print-default-config > config/phoneline.yaml
   confighub mini bundle validate
   ```
4. Build a deterministic, digest-pinned OCI Image Layout with `confighub mini bundle build --out` and inspect its manifest, file entries, and reproducible `sha256:` digest with `confighub mini bundle inspect`:
   <!-- run: bundle-build -->
   ```sh
   cd ~/oci-bundle-demo
   confighub mini bundle build --out dist/phoneline-bundle.oci
   confighub mini bundle inspect dist/phoneline-bundle.oci
   ```
5. Emit a PSS-hardened Kubernetes 1.36+ `volumes[].image` PodSpec mounting the digest-pinned OCI Config Bundle read-only at `/etc/phoneline` so autoscaling and restarts always boot the exact immutable digest:
   <!-- run: bundle-podspec -->
   ```sh
   cd ~/oci-bundle-demo
   DIGEST=$(confighub mini bundle inspect dist/phoneline-bundle.oci --digest-only)
   confighub mini bundle podspec \
     --app phoneline \
     --image ghcr.io/acme/phoneline@sha256:example \
     --ref "ghcr.io/acme/phoneline-config@${DIGEST}" \
     --mount /etc/phoneline > k8s-podspec.yaml
   cat k8s-podspec.yaml
   ```

### Undo it

Delete `~/oci-bundle-demo`. Nothing was pushed to an OCI registry or applied to a cluster.

## Agent

When building or packaging a service for immutable OCI Config Bundles:

- **Enforce the 3-rule New 12-Factor contract:** load structured YAML from `--config /etc/<app>/<app>.yaml`, expose `--print-default-config`, and provide side-effect-free `--validate-config` so the same binary scales unchanged from local files → `ConfigMap`s → Kubernetes 1.36+ `volumes[].image`.
- **Wire `.confighub-bundle.yaml` early:** set `validate_cmd` so ConfigHub's `PostToolUse` hook automatically validates every config edit before a bundle is ever built.
- **Validate before building and keep secrets out:** run `confighub mini bundle validate` before `bundle build`, never pack credentials or private keys into an OCI Config Bundle, and always pin `volumes[].image.reference` to an immutable `@sha256:...` digest (never `:latest`).
- **Keep Pod Security Standards intact:** emit `runAsNonRoot: true`, `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true`, `capabilities.drop: [ALL]`, and `readOnly: true` volume mounts.

## Testing

<!-- agent-task: oci-config-bundle -->
> Build a 20-line New 12-Factor Go service supporting --config, --print-default-config, and --validate-config, scaffold .confighub-bundle.yaml, catch a bad config with confighub mini bundle validate, build a deterministic OCI Config Bundle, and emit a PSS-hardened Kubernetes 1.36+ volumes[].image PodSpec.
<!-- agent-check oci-config-bundle: test -f ~/oci-bundle-demo/.confighub-bundle.yaml && test -f ~/oci-bundle-demo/dist/phoneline-bundle.oci/oci-layout && grep -q "volumes:" ~/oci-bundle-demo/k8s-podspec.yaml && grep -q "readOnlyRootFilesystem: true" ~/oci-bundle-demo/k8s-podspec.yaml -->
<!-- next-step boundary=same-tier: pack 20+ Grafana dashboards into an OCI bundle | Your service now packages config into a deterministic, digest-pinned OCI Config Bundle for Kubernetes 1.36+ volumes[].image. Want to pack 20+ Grafana dashboards past etcd's 1 MiB ConfigMap cap in Story 32? -->

This proves: a New 12-Factor service wired with `.confighub-bundle.yaml` validation hooks and `confighub mini bundle` builds a deterministic, digest-pinned OCI Image Layout and PSS-hardened Kubernetes 1.36+ `volumes[].image` PodSpec with zero in-place `ConfigMap` skew across autoscaling or restarts.

</details>
