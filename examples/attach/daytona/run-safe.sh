#!/usr/bin/env bash
set -euo pipefail

# Safe Daytona sandbox launch wrapper:
#   - Refuses sk_live_ / production keys before the command boots (--mode test)
#   - Captures scrubbed non-secret config diffs before sandbox teardown (--capture)
#   - Attaches CONFIGHUB_SPACE so local .env, TOML, YAML, and JSON decisions & locks
#     stay durable after the Daytona container is deleted
#
# Usage:
#   Local 10-second rehearsal (no Daytona account needed):
#     ./run-safe.sh --space shop-staging -- echo "sandbox booted in safe test mode"
#
#   Live Daytona sandbox execution:
#     ./run-safe.sh --space shop-staging --sandbox dev-box -- npm test

SPACE="${CONFIGHUB_SPACE:-}"
SANDBOX="${DAYTONA_SANDBOX:-}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --space)
      SPACE="${2:?--space requires a value}"
      shift 2
      ;;
    --sandbox)
      SANDBOX="${2:?--sandbox requires a value}"
      shift 2
      ;;
    --)
      shift
      break
      ;;
    -h|--help)
      sed -n '3,16p' "$0"
      exit 0
      ;;
    *)
      break
      ;;
  esac
done

if [ "$#" -eq 0 ]; then
  echo "usage: ./run-safe.sh [--space SPACE] [--sandbox SANDBOX] -- <command...>" >&2
  exit 2
fi

if [ -n "${SPACE}" ]; then
  export CONFIGHUB_SPACE="${SPACE}"
fi

# Prefer standalone `confighub` binary; fall back to `cub` with confighub-mini-plugin installed.
CLI=""
if command -v confighub >/dev/null 2>&1; then
  CLI="confighub"
elif command -v cub >/dev/null 2>&1; then
  CLI="cub"
else
  echo "confighub (or cub with confighub-mini-plugin) not found on PATH." >&2
  echo "Install with: cub plugin install confighubai/confighub-mini-plugin" >&2
  echo "Or via Homebrew: brew install confighub/tap/confighub-plugin" >&2
  exit 1
fi

if [ -n "${SANDBOX}" ]; then
  if ! command -v daytona >/dev/null 2>&1; then
    echo "daytona CLI not found on PATH; omit --sandbox for a local rehearsal or install daytona first." >&2
    exit 1
  fi
  exec "${CLI}" env exec --mode test --capture -- daytona exec "${SANDBOX}" -- "$@"
fi

exec "${CLI}" env exec --mode test --capture -- "$@"
