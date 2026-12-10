#!/usr/bin/env bash
set -euo pipefail
# Safe nono launch wrapper: refuses sk_live_ / prod keys before boot and captures
# scrubbed non-secret config changes before sandbox teardown.
if [ "$#" -eq 0 ]; then
  echo "usage: ./run-safe.sh -- <command...>" >&2
  exit 2
fi
if [ "$1" = "--" ]; then shift; fi
exec cub env exec --mode test --capture -- nono run --allow-cwd -- "$@"
