#!/usr/bin/env bash
# Stop everything started by scripts/dev/dev-up.sh (pid files in .dev/).
# Only processes recorded by dev-up.sh (and their children) are stopped.
set -euo pipefail

REPO="$(cd "$(dirname "$0")/../.." && pwd)"
BASE="${DEV_RUNTIME_DIR:-$REPO/.dev}"

# Recursively terminate a process and its children (pnpm dev spawns next dev
# → next-server; the Go services are single processes).
kill_tree() {
  local pid="$1" child
  for child in $(pgrep -P "$pid" 2>/dev/null || true); do
    kill_tree "$child"
  done
  kill "$pid" 2>/dev/null || true
}

for name in web usage gateway ops-api console-api fakerouter; do
  pidfile="$BASE/$name.pid"
  [ -f "$pidfile" ] || continue
  pid="$(cat "$pidfile")"
  if kill -0 "$pid" 2>/dev/null; then
    kill_tree "$pid"
    echo "stopped $name (pid $pid)"
  fi
  rm -f "$pidfile"
done
