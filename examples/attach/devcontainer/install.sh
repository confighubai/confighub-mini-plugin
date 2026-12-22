#!/usr/bin/env bash
set -euo pipefail

# Dev Container Feature installer for ConfigHub (MIT, ~7 MB, SHA-256 verified).
# Works on Debian/Ubuntu/Alpine Linux (amd64 and arm64) in GitHub Codespaces,
# DevPod, VS Code Dev Containers, and Cursor Dev Containers.

VERSION="${VERSION:-v0.99.81}"
INSTALL_DIR="${INSTALL_DIR:-/usr/local/bin}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "${ARCH}" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: ${ARCH}" >&2; exit 1 ;;
esac

ASSET="confighub-${OS}-${ARCH}.gz"
BASE="https://github.com/confighubai/confighub-mini-plugin/releases/download/${VERSION}"

TMP="$(mktemp -d)"
trap 'rm -rf "${TMP}"' EXIT

curl -fsSL "${BASE}/SHA256SUMS" -o "${TMP}/SHA256SUMS"
curl -fsSL "${BASE}/${ASSET}" -o "${TMP}/${ASSET}"

if command -v sha256sum >/dev/null 2>&1; then
  (cd "${TMP}" && grep " ${ASSET}\$" SHA256SUMS | sha256sum -c -)
else
  (cd "${TMP}" && grep " ${ASSET}\$" SHA256SUMS | shasum -a 256 -c -)
fi

mkdir -p "${INSTALL_DIR}"
gzip -dc "${TMP}/${ASSET}" > "${INSTALL_DIR}/confighub"
chmod 0755 "${INSTALL_DIR}/confighub"

echo "Installed $("${INSTALL_DIR}/confighub" --version) to ${INSTALL_DIR}/confighub"
