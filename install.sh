#!/bin/sh
# One-command ConfigHub (`cub`) installer — MIT open source, <7 MB Minute-0 download.
#
# Default:
#   - If real `cub` is already on PATH: runs `cub plugin install confighubai/confighub-mini-plugin`
#   - Otherwise: downloads the SHA-256-verified <7 MB MIT binary directly as `~/.local/bin/cub`
#     (`cub agent ...` and `cub bundle ...` run offline in <7 ms; larger Hub commands like
#      `cub server local up` or `cub auth login` download full `cub` progressively when used).
#   - Wires `<7 ms` hooks + `/cub:*` commands into detected AI tools (Claude Code/Desktop,
#     Codex CLI/Desktop, Google Antigravity) unless `--no-setup` is passed.
#
# Usage:
#   curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh
#   curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh -s -- --no-setup
#   curl -fsSL https://confighub.github.io/helm-expt/ai-agents/install.sh | sh -s -- --full
set -eu

VERSION="${CONFIGHUB_VERSION:-v0.99.100}"
REPO="confighubai/confighub-mini-plugin"
BIN_DIR="${CONFIGHUB_BIN_DIR:-$HOME/.local/bin}"
DO_SETUP=1
FULL_CUB=0
DRY_RUN=0

for arg in "$@"; do
  case "$arg" in
    --no-setup) DO_SETUP=0 ;;
    --full)     FULL_CUB=1 ;;
    --dry-run)  DRY_RUN=1 ;;
    -h|--help)
      echo "Usage: install.sh [--no-setup] [--full] [--dry-run]"
      echo "  --no-setup  Install cub binary only (do not edit ~/.claude, ~/.codex, or ~/.gemini)"
      echo "  --full      Install full cub CLI upfront alongside the Zero Hub plugin"
      echo "  --dry-run   Print every download and file change without modifying anything"
      exit 0
      ;;
  esac
done

os_name=$(uname -s | tr '[:upper:]' '[:lower:]')
arch_name=$(uname -m)
case "$os_name" in
  darwin|linux) ;;
  *) echo "Unsupported OS: $os_name (use WSL2 or Dev Containers on Windows)" >&2; exit 1 ;;
esac
case "$arch_name" in
  x86_64|amd64) arch_name="amd64" ;;
  arm64|aarch64) arch_name="arm64" ;;
  *) echo "Unsupported architecture: $arch_name" >&2; exit 1 ;;
esac

ORIG_PATH="$PATH"
if [ "$DRY_RUN" -eq 1 ]; then
  echo "[dry-run] OS/arch: ${os_name}/${arch_name}"
  if [ "$FULL_CUB" -eq 1 ]; then
    echo "[dry-run] Would download and install full cub CLI from https://hub.confighub.com/cub/install.sh into ~/.confighub/bin/cub"
  fi
  echo "[dry-run] Would download SHA-256-verified confighub-${os_name}-${arch_name}.gz (${VERSION}) to ${BIN_DIR}/confighub and symlink ${BIN_DIR}/cub"
  if [ "$DO_SETUP" -eq 1 ]; then
    echo "[dry-run] Would run 'cub agent setup' to wire hooks & skills in detected AI clients (pass --no-setup to skip)"
  else
    echo "[dry-run] Skipping AI client setup (--no-setup)"
  fi
  exit 0
fi

if [ "$FULL_CUB" -eq 1 ]; then
  echo "Installing full cub CLI..."
  curl -fsSL https://hub.confighub.com/cub/install.sh | sh
  export PATH="$HOME/.confighub/bin:$PATH"
fi

# Detect whether a genuine (non-plugin) cub CLI is already installed.
REAL_CUB=""
if command -v cub >/dev/null 2>&1; then
  cand=$(command -v cub)
  if ! "$cand" --version 2>/dev/null | grep -q "confighub-plugin"; then
    REAL_CUB="$cand"
  fi
fi

if [ -n "$REAL_CUB" ]; then
  echo "Found cub at $REAL_CUB — installing Zero Hub plugin ($VERSION)..."
  "$REAL_CUB" plugin install "$REPO"
  CUB_CMD="$REAL_CUB"
else
  asset="confighub-${os_name}-${arch_name}.gz"
  base_url="https://github.com/${REPO}/releases/download/${VERSION}"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT

  echo "Downloading cub Zero Hub ($VERSION, ~6.6 MB MIT)..."
  curl -fsSL "${base_url}/${asset}" -o "${tmp}/${asset}"
  curl -fsSL "${base_url}/SHA256SUMS" -o "${tmp}/SHA256SUMS"

  expected=$(grep "  ${asset}\$" "${tmp}/SHA256SUMS" | awk '{print $1}')
  if [ -z "$expected" ]; then
    echo "Could not find checksum for ${asset} in SHA256SUMS" >&2
    exit 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    actual=$(sha256sum "${tmp}/${asset}" | awk '{print $1}')
  else
    actual=$(shasum -a 256 "${tmp}/${asset}" | awk '{print $1}')
  fi
  if [ "$actual" != "$expected" ]; then
    echo "SHA-256 mismatch for ${asset} (expected ${expected}, got ${actual})" >&2
    exit 1
  fi

  mkdir -p "$BIN_DIR"
  gunzip -c "${tmp}/${asset}" > "${BIN_DIR}/confighub"
  chmod 0755 "${BIN_DIR}/confighub"
  ln -sfn "${BIN_DIR}/confighub" "${BIN_DIR}/cub"
  CUB_CMD="${BIN_DIR}/cub"
  echo "Installed cub -> ${BIN_DIR}/cub (verified SHA-256)"
fi

if [ "$DO_SETUP" -eq 1 ]; then
  echo ""
  "$CUB_CMD" agent setup
fi

CUB_DIR=$(dirname "$CUB_CMD")
case ":$ORIG_PATH:" in
  *":${CUB_DIR}:"*) ;;
  *)
    if [ -x "$CUB_CMD" ]; then
      echo ""
      echo "Add ${CUB_DIR} to your current shell PATH before running 'cub':"
      echo "  export PATH=\"${CUB_DIR}:\$PATH\""
      echo "Persist across new terminals (macOS zsh / Linux bash):"
      echo "  echo 'export PATH=\"${CUB_DIR}:\$PATH\"' >> \"\${ZDOTDIR:-\$HOME}/.zshrc\""
    fi
    ;;
esac
