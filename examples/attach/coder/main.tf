# Coder Docker workspace template with ConfigHub durable operational memory pre-wired.
#
# Push once:
#   coder templates push confighub-agent --directory examples/attach/coder --yes
# Create ephemeral agent sandboxes sharing one durable ConfigHub Space:
#   coder create agent-1 --template confighub-agent --parameter confighub_space=shop-staging --yes
#   coder create agent-2 --template confighub-agent --parameter confighub_space=shop-staging --yes
#   coder ssh agent-2
#   claude

terraform {
  required_providers {
    coder = {
      source = "coder/coder"
    }
    docker = {
      source = "kreuzwerker/docker"
    }
  }
}

data "coder_provisioner" "me" {}
data "coder_workspace" "me" {}
data "coder_workspace_owner" "me" {}

data "coder_parameter" "confighub_space" {
  name         = "confighub_space"
  display_name = "ConfigHub Space (optional)"
  description  = "Shared ConfigHub Space for cross-sandbox locks, decisions, and staging config (leave empty for local Zero Hub mode inside this workspace)."
  default      = ""
  mutable      = true
}

data "coder_parameter" "confighub_agent_token" {
  name         = "confighub_agent_token"
  display_name = "ConfigHub Scoped Proposer Token (optional — Cloud Hub)"
  description  = "Optional scoped Ed25519 proposer token for cross-sandbox Cloud Hub sync (writes staging freely, receives HTTP 403 on production approval)."
  default      = ""
  mutable      = true
  ephemeral    = true
}

data "coder_parameter" "confighub_version" {
  name         = "confighub_version"
  display_name = "ConfigHub Plugin Version"
  description  = "Pinned confighubai/confighub-mini-plugin release tag."
  default      = "v0.99.109"
  mutable      = true
}

resource "coder_agent" "main" {
  arch = data.coder_provisioner.me.arch
  os   = "linux"

  env = merge(
    {
      CONFIGHUB_SPACE = data.coder_parameter.confighub_space.value
      CONFIGHUB_AGENT = data.coder_workspace.me.name
    },
    data.coder_parameter.confighub_agent_token.value != "" ? {
      CUB_TOKEN = data.coder_parameter.confighub_agent_token.value
    } : {}
  )

  startup_script = <<-EOT
    #!/usr/bin/env bash
    set -euo pipefail

    # 0. Ensure curl and ca-certificates exist on minimal base images (such as stock ubuntu:24.04).
    if ! command -v curl >/dev/null 2>&1; then
      if command -v apt-get >/dev/null 2>&1; then
        (sudo apt-get update -qq && sudo apt-get install -y -qq curl ca-certificates) || \
          (apt-get update -qq && apt-get install -y -qq curl ca-certificates)
      fi
    fi

    # 1. Install pinned MIT cub binary with SHA-256 verification (~7 MB, zero server required).
    VERSION="${data.coder_parameter.confighub_version.value}"
    ARCH="$(uname -m)"
    case "$ARCH" in
      x86_64|amd64) ARCH="amd64" ;;
      aarch64|arm64) ARCH="arm64" ;;
      *) echo "Unsupported arch: $ARCH" >&2; exit 1 ;;
    esac
    ASSET="confighub-linux-$${ARCH}.gz"
    BASE="https://github.com/confighubai/confighub-mini-plugin/releases/download/$${VERSION}"
    mkdir -p "$HOME/.local/bin"
    TMP="$(mktemp -d)"
    trap 'rm -rf "$TMP"' EXIT
    curl -fsSL "$${BASE}/SHA256SUMS" -o "$${TMP}/SHA256SUMS"
    curl -fsSL "$${BASE}/$${ASSET}" -o "$${TMP}/$${ASSET}"
    (cd "$TMP" && grep " $${ASSET}\$" SHA256SUMS | sha256sum -c -)
    gzip -dc "$${TMP}/$${ASSET}" > "$HOME/.local/bin/confighub"
    chmod +x "$HOME/.local/bin/confighub"
    if ! command -v cub >/dev/null 2>&1; then
      ln -sf "$HOME/.local/bin/confighub" "$HOME/.local/bin/cub"
    fi
    export PATH="$HOME/.local/bin:$PATH"
    for rc in "$HOME/.profile" "$HOME/.bashrc"; do
      touch "$rc"
      grep -q '\.local/bin' "$rc" || echo 'export PATH="$HOME/.local/bin:$PATH"' >> "$rc"
    done

    # 2. Wire hooks for whichever coding assistants exist in the image (Claude Code, Codex, Antigravity)
    #    and run the 2-second offline pre-write hold self-test.
    cub agent setup --client all --no-test
    cub agent test

    if [ -n "$${CONFIGHUB_SPACE:-}" ]; then
      if [ -n "$${CUB_TOKEN:-}" ]; then
        # Pull promoted Cloud Hub field locks into the local sub-20 ms hook cache; report failure honestly.
        if cub agent pull-locks --space "$${CONFIGHUB_SPACE}" --quiet; then
          echo "ConfigHub ready · space=$${CONFIGHUB_SPACE} (Cloud Hub locks synced) · workspace=${data.coder_workspace.me.name} · run 'claude' or 'codex'"
        else
          echo "WARNING: ConfigHub could not sync Cloud Hub locks for space=$${CONFIGHUB_SPACE} (check CUB_TOKEN / network; local Zero Hub hooks active) · workspace=${data.coder_workspace.me.name}" >&2
        fi
      else
        echo "ConfigHub ready · space=$${CONFIGHUB_SPACE} (local Zero Hub mode; set confighub_agent_token to sync Cloud Hub locks) · workspace=${data.coder_workspace.me.name} · run 'claude' or 'codex'"
      fi
    else
      echo "ConfigHub ready · mode=zero-hub · workspace=${data.coder_workspace.me.name} · run 'claude' or 'codex'"
    fi
  EOT
}

resource "docker_volume" "home_volume" {
  name = "coder-${data.coder_workspace.me.id}-home"
}

resource "docker_container" "workspace" {
  count = data.coder_workspace.me.start_count
  image = "codercom/enterprise-base:ubuntu"
  name  = "coder-${data.coder_workspace_owner.me.name}-${lower(data.coder_workspace.me.name)}"
  entrypoint = [
    "sh",
    "-c",
    replace(coder_agent.main.init_script, "/localhost|127\\.0\\.0\\.1/", "host.docker.internal"),
  ]
  env = ["CODER_AGENT_TOKEN=${coder_agent.main.token}"]
  host {
    host = "host.docker.internal"
    ip   = "host-gateway"
  }
  volumes {
    container_path = "/home/coder"
    volume_name    = docker_volume.home_volume.name
    read_only      = false
  }
}
