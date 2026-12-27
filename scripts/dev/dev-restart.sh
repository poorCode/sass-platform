#!/usr/bin/env bash
# Rebuild and restart one or more Go services started by scripts/dev/dev-up.sh.
# Usage: scripts/dev/dev-restart.sh console-api [ops-api ...]
# Each named service's binary in .dev/bin is rebuilt and its process stopped;
# dev-up.sh --no-web then starts whatever is not running.
set -euo pipefail

REPO="$(cd "$(dirname "$0")/../.." && pwd)"
BASE="${DEV_RUNTIME_DIR:-$REPO/.dev}"
export DEV_RUNTIME_DIR="$BASE"
SERVICES=("$@")
if [ "${#SERVICES[@]}" -eq 0 ]; then
  echo "usage: $0 <console-api|ops-api|gateway|usage|fakerouter> [...]" >&2
  exit 2
fi

# Same env defaults as dev-up.sh.
export DATABASE_URL="${DATABASE_URL:-postgres://sass:sass@127.0.0.1:15432/sass_platform_dev?sslmode=disable}"
export REDIS_ADDR="${REDIS_ADDR:-127.0.0.1:16380}"
export REDIS_PASSWORD="${REDIS_PASSWORD:-}"
export SITE_ORIGIN="${SITE_ORIGIN:-http://localhost:3000}"
export SESSION_SECRET="${SESSION_SECRET:-dev-session-secret-change-me}"
export COOKIE_SECURE="${COOKIE_SECURE:-false}"
export OPS_SESSION_SECRET="${OPS_SESSION_SECRET:-dev-ops-session-secret-change-me}"
export CONSOLE_BASE_URL="${CONSOLE_BASE_URL:-http://localhost:3000}"
export RETIRE_NOTICE_DAYS="${RETIRE_NOTICE_DAYS:-30}"
export X_PLATFORM_SERVICE_TOKEN="${X_PLATFORM_SERVICE_TOKEN:-dev-service-token}"
export ROUTER_ENDPOINTS="${ROUTER_ENDPOINTS:-[\"http://127.0.0.1:19000\"]}"
export METERING_SPOOL_DIR="$BASE/spool"
export CANARY_MODE="${CANARY_MODE:-false}"
export CANARY_PROJECTS="${CANARY_PROJECTS:-canary:projects}"
export CANARY_GATEWAY_ENDPOINTS="${CANARY_GATEWAY_ENDPOINTS:-[]}"

pkg_dir() {
  case "$1" in
    fakerouter) echo cmd/fakerouter ;;
    *) echo "$1" ;;
  esac
}

for svc in "${SERVICES[@]}"; do
  case "$svc" in
    console-api|ops-api|gateway|usage|fakerouter) ;;
    *) echo "unknown service: $svc" >&2; exit 2 ;;
  esac
  (cd "$REPO/backend" && go build -o "$BASE/bin/$svc" "./$(pkg_dir "$svc")")
  if [ -f "$BASE/$svc.pid" ]; then
    pid="$(cat "$BASE/$svc.pid")"
    kill "$pid" 2>/dev/null || true
    rm -f "$BASE/$svc.pid"
    for _ in $(seq 1 50); do
      kill -0 "$pid" 2>/dev/null || break
      sleep 0.1
    done
    echo "stopped $svc (pid $pid)"
  fi
done

"$REPO/scripts/dev/dev-up.sh" --no-web
