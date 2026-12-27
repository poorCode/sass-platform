#!/usr/bin/env bash
# Start the local dev runtime (README.md「本地开发环境」): the dedicated dev
# Redis on :16380 (Docker, unless REDIS_ADDR points elsewhere), the four Go
# services + fakerouter built into .dev/bin, and the Next.js dev server on
# :3000. The PostgreSQL Compose stack is expected to be up (`make compose-up`,
# which `make dev-up` runs first).
#
# State lives in .dev/ (gitignored): bin/, etc/ (service configs rendered with
# non-conflicting DevServer ports 16060-16063), logs/, spool/, *.pid.
#
# Usage: scripts/dev/dev-up.sh [--no-web]
#   --no-web  start only the Go services (skip pnpm dev)
set -euo pipefail

REPO="$(cd "$(dirname "$0")/../.." && pwd)"
BASE="${DEV_RUNTIME_DIR:-$REPO/.dev}"
WEB=1
for arg in "$@"; do
  case "$arg" in
    --no-web) WEB=0 ;;
    *) echo "unknown argument: $arg" >&2; exit 2 ;;
  esac
done

# --- Connection + runtime env (same values as README §3) --------------------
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
export CONSOLE_API_URL="${CONSOLE_API_URL:-http://127.0.0.1:8081}"
export OPS_API_URL="${OPS_API_URL:-http://127.0.0.1:8082}"

mkdir -p "$BASE"/{bin,etc,logs,spool}

# --- Dedicated dev Redis on :16380 (README §3「Redis 隔离」) ----------------
if [ "$REDIS_ADDR" = "127.0.0.1:16380" ] && command -v docker >/dev/null 2>&1; then
  if docker container inspect sass-platform-dev-redis >/dev/null 2>&1; then
    docker start sass-platform-dev-redis >/dev/null 2>&1 || true
  else
    docker run -d --name sass-platform-dev-redis -p 127.0.0.1:16380:6379 redis:7-alpine >/dev/null
  fi
fi

port_in_use() {
  lsof -nP -iTCP:"$1" -sTCP:LISTEN -t >/dev/null 2>&1
}

# Recorded process still alive?
running() {
  [ -f "$BASE/$1.pid" ] && kill -0 "$(cat "$BASE/$1.pid")" 2>/dev/null
}

# Start "$@" as a tracked background process; fail fast when its port is
# already taken by something this script does not own (another checkout).
start() {
  local name="$1" port="$2"; shift 2
  if running "$name"; then
    echo "$name already running (pid $(cat "$BASE/$name.pid"))"
    return
  fi
  if port_in_use "$port"; then
    echo "port $port is already in use by another process (not started by dev-up)" >&2
    echo "stop it first, e.g. the old /tmp runtime or another checkout's dev server" >&2
    exit 1
  fi
  nohup "$@" > "$BASE/logs/$name.log" 2>&1 < /dev/null &
  echo $! > "$BASE/$name.pid"
  echo "started $name (pid $!, log $BASE/logs/$name.log)"
}

# --- Build the Go binaries (cheap when nothing changed) ---------------------
cd "$REPO/backend"
build() {
  # build <binary name> <package dir relative to backend/>
  local name="$1" pkg="$2"
  go build -o "$BASE/bin/$name" "./$pkg"
}
build console-api console-api
build ops-api ops-api
build gateway gateway
build usage usage
build fakerouter cmd/fakerouter

# --- Render service configs: one DevServer port per service ----------------
render_etc() {
  local svc="$1" dev_port="$2"
  sed -e "s/^  Port: 6060$/  Port: $dev_port/" \
    "$REPO/backend/$svc/etc/$svc.yaml" > "$BASE/etc/$svc.yaml"
}
render_etc console-api 16061
render_etc ops-api 16062
render_etc gateway 16060
render_etc usage 16063

start fakerouter 19000 "$BASE/bin/fakerouter" -addr 127.0.0.1:19000
start console-api 8081 "$BASE/bin/console-api" -f "$BASE/etc/console-api.yaml"
start ops-api 8082 "$BASE/bin/ops-api" -f "$BASE/etc/ops-api.yaml"
start gateway 8080 "$BASE/bin/gateway" -f "$BASE/etc/gateway.yaml"
start usage 8083 "$BASE/bin/usage" -f "$BASE/etc/usage.yaml"

# Wait for each service's readiness probe.
for port in 8081 8082 8080 8083; do
  ready=0
  for _ in $(seq 1 100); do
    if curl -fsS "http://127.0.0.1:$port/readyz" >/dev/null 2>&1; then ready=1; break; fi
    sleep 0.1
  done
  if [ "$ready" != 1 ]; then
    echo "backend on :$port did not become ready; see $BASE/logs/" >&2
    exit 1
  fi
done
echo "backend ready: console-api :8081, ops-api :8082, gateway :8080, usage :8083"

if [ "$WEB" = 1 ]; then
  cd "$REPO/web"
  start web 3000 pnpm dev --port 3000 --hostname localhost
fi
