#!/usr/bin/env bash
# RC.3 visual baseline (Issue #191), local run:
#   tools/v2/visual-baseline/run.sh [OUT_DIR]   (VB_QUICK=1 for 1080p Chinese only)
# Builds the embedded frontend, runs the screenshot driver against the real
# binary and writes the offline review book to OUT_DIR/index.html.
set -euo pipefail
repo="$(cd "$(dirname "$0")/../../.." && pwd)"
out="${1:-/tmp/monitor-visual-baseline}"
# Only ever clear an earlier review book (or an empty directory), never an
# arbitrary path passed by mistake.
if [ -e "$out" ] && [ -n "$(ls -A "$out")" ] && [ ! -f "$out/manifest.jsonl" ]; then
  echo "refusing to clear $out: not an earlier visual baseline output" >&2
  exit 2
fi
rm -rf "$out"
cd "$repo/web"
npx vite build
VB_OUT="$out" npx playwright test -c visual-baseline/playwright.config.ts --trace off
node "$repo/tools/v2/visual-baseline/build-report.mjs" "$out" 60547d8 "$(git -C "$repo" rev-parse --short=12 HEAD)"
