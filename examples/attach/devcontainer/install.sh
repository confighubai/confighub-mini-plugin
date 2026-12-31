#!/bin/sh
set -eu

# Dev Container Feature installer for ConfigHub (`cub`, MIT, ~7 MB, SHA-256 verified).
# Works on Debian/Ubuntu/Alpine Linux (amd64 and arm64) in GitHub Codespaces,
# DevPod, VS Code Dev Containers, and Cursor Dev Containers.

VERSION="${VERSION:-v0.99.113}"
if [ -n "${INSTALL_DIR:-}" ]; then
  TARGET_DIR="${INSTALL_DIR}"
elif [ -w /usr/local/bin ]; then
  TARGET_DIR="/usr/local/bin"
else
  TARGET_DIR="${HOME}/.local/bin"
fi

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

mkdir -p "${TARGET_DIR}"
gzip -dc "${TMP}/${ASSET}" > "${TARGET_DIR}/confighub"
chmod 0755 "${TARGET_DIR}/confighub"
if ! command -v cub >/dev/null 2>&1; then
  ln -sf "${TARGET_DIR}/confighub" "${TARGET_DIR}/cub"
fi

if [ -n "${SPACE:-}" ] && [ -d /etc/profile.d ] && [ -w /etc/profile.d ]; then
  printf 'export CONFIGHUB_SPACE=%s\n' "${SPACE}" > /etc/profile.d/confighub.sh
fi

echo "Installed $("${TARGET_DIR}/confighub" --version) to ${TARGET_DIR}/cub"
