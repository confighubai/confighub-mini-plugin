#!/usr/bin/env bash
set -euo pipefail

# Bootstrap ConfigHub inside a Linux Daytona sandbox:
#   1. Installs the pinned, SHA-256-verified cub binary (~7 MB, MIT, zero server required)
#   2. Persists ~/.local/bin on PATH, wires Claude Code, Codex CLI & Antigravity hooks, and runs the 2s self-test
#   3. Attaches CONFIGHUB_SPACE so local .env, TOML, YAML, and JSON operational memory & locks survive teardown
#
# Usage inside a Daytona sandbox:
#   CONFIGHUB_SPACE=shop-staging ./bootstrap-sandbox.sh
#   ./bootstrap-sandbox.sh --space shop-staging --version v0.99.108

VERSION="${CONFIGHUB_VERSION:-v0.99.108}"
SPACE="${CONFIGHUB_SPACE:-}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --space)
      SPACE="${2:?--space requires a value}"
      shift 2
      ;;
    --version)
      VERSION="${2:?--version requires a value}"
      shift 2
      ;;
    -h|--help)
      sed -n '3,11p' "$0"
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      exit 2
      ;;
  esac
done

for tool in curl gzip; do
  command -v "$tool" >/dev/null 2>&1 || { echo "missing required tool: $tool" >&2; exit 1; }
done

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "Unsupported arch: $ARCH" >&2; exit 1 ;;
esac

ASSET="confighub-${OS}-${ARCH}.gz"
BASE="https://github.com/confighubai/confighub-mini-plugin/releases/download/${VERSION}"
INSTALL_DIR="${HOME}/.local/bin"
mkdir -p "${INSTALL_DIR}"

TMP="$(mktemp -d)"
trap 'rm -rf "${TMP}"' EXIT

curl -fsSL "${BASE}/SHA256SUMS" -o "${TMP}/SHA256SUMS"
curl -fsSL "${BASE}/${ASSET}" -o "${TMP}/${ASSET}"

if command -v sha256sum >/dev/null 2>&1; then
  (cd "${TMP}" && grep " ${ASSET}\$" SHA256SUMS | sha256sum -c -)
else
  (cd "${TMP}" && grep " ${ASSET}\$" SHA256SUMS | shasum -a 256 -c -)
fi

gzip -dc "${TMP}/${ASSET}" > "${INSTALL_DIR}/confighub"
chmod +x "${INSTALL_DIR}/confighub"
if ! command -v cub >/dev/null 2>&1; then
  ln -sf "${INSTALL_DIR}/confighub" "${INSTALL_DIR}/cub"
fi
export PATH="${INSTALL_DIR}:$PATH"
for rc in "${HOME}/.profile" "${HOME}/.bashrc"; do
  touch "$rc"
  grep -q '\.local/bin' "$rc" || echo 'export PATH="$HOME/.local/bin:$PATH"' >> "$rc"
done

cub agent setup --client all --no-test
cub agent test

if [ -n "${SPACE}" ]; then
  export CONFIGHUB_SPACE="${SPACE}"
  for rc in "${HOME}/.profile" "${HOME}/.bashrc"; do
    touch "$rc"
    grep -v '^export CONFIGHUB_SPACE=' "$rc" > "${rc}.tmp" && mv "${rc}.tmp" "$rc"
    echo "export CONFIGHUB_SPACE=\"${SPACE}\"" >> "$rc"
  done
  # Pull any promoted Cloud Hub field locks into the local <7 ms hook cache (no-op if Zero Hub / offline).
  cub agent pull-locks --space "${SPACE}" --quiet || true
  echo "ConfigHub ready · space=${SPACE} (persisted in ~/.profile & ~/.bashrc) · run 'claude', 'codex', or 'cub agent claude --space ${SPACE}'"
else
  echo "ConfigHub ready · mode=zero-hub · run 'claude', 'codex', or 'cub agent claude --space <SPACE>'"
fi
