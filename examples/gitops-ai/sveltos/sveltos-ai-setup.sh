#!/usr/bin/env bash
# sveltos-ai-setup.sh — Opt-in prototype for `sveltosctl ai setup`
#
# Wires Sveltos + ConfigHub into a fleet repository for Claude Code and/or Codex,
# ONLY when the operator explicitly invokes it. Writes project-scoped files by
# default and prints exact undo commands.
#
# Usage:
#   ./sveltos-ai-setup.sh [--dir PATH] [--client claude|codex|both] [--install-plugins] [--dry-run]
#   ./sveltos-ai-setup.sh --undo [--dir PATH] [--dry-run]

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TARGET_DIR="$(pwd)"
CLIENT="claude"
INSTALL_PLUGINS=0
DRY_RUN=0
UNDO=0

usage() {
  cat <<'EOF'
Usage: sveltos-ai-setup.sh [options]

Opt-in AI setup for a Sveltos + ConfigHub fleet repository (prototype for `sveltosctl ai setup`).

Options:
  --dir PATH           Target fleet repository directory (default: current directory)
  --client MODE        claude | codex | both (default: claude)
  --install-plugins    Also run `claude plugin marketplace add` / `claude plugin install --scope project`
                       and `cub plugin install confighub/sveltos-confighub` if CLIs are present
  --dry-run            Show what would be written or run without modifying anything
  --undo               Remove the files created in --dir by this script
  -h, --help           Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dir)
      TARGET_DIR="$2"; shift 2 ;;
    --client)
      CLIENT="$2"; shift 2 ;;
    --install-plugins)
      INSTALL_PLUGINS=1; shift ;;
    --dry-run)
      DRY_RUN=1; shift ;;
    --undo)
      UNDO=1; shift ;;
    -h|--help)
      usage; exit 0 ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 2 ;;
  esac
done

case "$CLIENT" in
  claude|codex|both) ;;
  *) echo "Invalid --client '$CLIENT' (expected claude, codex, or both)" >&2; exit 2 ;;
esac

run() {
  if [[ "$DRY_RUN" -eq 1 ]]; then
    printf '[dry-run] %s\n' "$*"
  else
    "$@"
  fi
}

if [[ "$UNDO" -eq 1 ]]; then
  echo "Removing Sveltos + ConfigHub AI setup files from: $TARGET_DIR"
  for rel in \
    ".claude/settings.json" \
    ".claude/skills/sveltos-with-confighub/SKILL.md" \
    ".codex/skills/sveltos-with-confighub/SKILL.md" \
    "AGENTS.md"; do
    if [[ -e "$TARGET_DIR/$rel" ]]; then
      run rm -f "$TARGET_DIR/$rel"
      echo "  removed $rel"
    fi
  done
  echo "Done. No cluster resources, ~/.claude globals, or Sveltos profiles were touched."
  exit 0
fi

echo "Sveltos + ConfigHub opt-in AI setup"
echo "  target repo : $TARGET_DIR"
echo "  agent client: $CLIENT"
echo "  dry run     : $DRY_RUN"
echo

# 1. Check installed tooling (read-only)
for tool in kubectl helm sveltosctl cub claude codex; do
  if command -v "$tool" >/dev/null 2>&1; then
    printf '  [ok]      %s -> %s\n' "$tool" "$(command -v "$tool")"
  else
    printf '  [missing] %s (optional depending on workflow)\n' "$tool"
  fi
done
echo

# 2. Copy repo-scoped files (never touch ~/.claude silently)
if [[ ! -d "$TARGET_DIR" ]]; then
  run mkdir -p "$TARGET_DIR"
fi

if [[ -f "$TARGET_DIR/AGENTS.md" ]]; then
  echo "  [skip] AGENTS.md already exists (merge manually from $SCRIPT_DIR/AGENTS.md)"
else
  run cp "$SCRIPT_DIR/AGENTS.md" "$TARGET_DIR/AGENTS.md"
  echo "  [write] AGENTS.md"
fi

if [[ "$CLIENT" == "claude" || "$CLIENT" == "both" ]]; then
  run mkdir -p "$TARGET_DIR/.claude/skills/sveltos-with-confighub"
  if [[ -f "$TARGET_DIR/.claude/settings.json" ]]; then
    echo "  [skip] .claude/settings.json already exists (merge confighub marketplace/plugin entry manually)"
  else
    run cp "$SCRIPT_DIR/.claude/settings.json" "$TARGET_DIR/.claude/settings.json"
    echo "  [write] .claude/settings.json (project-scoped ConfigHub plugin declaration)"
  fi
  run cp "$SCRIPT_DIR/skills/sveltos-with-confighub/SKILL.md" \
    "$TARGET_DIR/.claude/skills/sveltos-with-confighub/SKILL.md"
  echo "  [write] .claude/skills/sveltos-with-confighub/SKILL.md"
fi

if [[ "$CLIENT" == "codex" || "$CLIENT" == "both" ]]; then
  run mkdir -p "$TARGET_DIR/.codex/skills/sveltos-with-confighub"
  run cp "$SCRIPT_DIR/skills/sveltos-with-confighub/SKILL.md" \
    "$TARGET_DIR/.codex/skills/sveltos-with-confighub/SKILL.md"
  echo "  [write] .codex/skills/sveltos-with-confighub/SKILL.md"
fi

# 3. Optional plugin installation (only when explicitly requested with --install-plugins)
if [[ "$INSTALL_PLUGINS" -eq 1 ]]; then
  echo
  if [[ "$CLIENT" == "claude" || "$CLIENT" == "both" ]] && command -v claude >/dev/null 2>&1; then
    run claude plugin marketplace add confighubai/confighub-mini-plugin
    run claude plugin install confighub@confighub --scope project
  fi
  if command -v cub >/dev/null 2>&1; then
    run cub plugin install confighub/sveltos-confighub@v0.15.0
  else
    echo "  [note] cub not found on PATH; install cub to run 'cub sveltos plan' and 'cub sveltos status'."
  fi
fi

cat <<EOF

Next steps:
  1. Open this folder in Claude Code (or Codex) and approve the project plugin prompt once.
  2. Export your fleet read-only (no Secrets):
       kubectl get clusterprofiles,sveltosclusters -A -o yaml > my-fleet.yaml
  3. Ask your AI:
       "Run cub sveltos plan on my-fleet.yaml for staging and prod, check the rendered objects, and explain any exclusions before writing anything."

To undo these project files cleanly:
  $SCRIPT_DIR/sveltos-ai-setup.sh --undo --dir "$TARGET_DIR"
EOF
