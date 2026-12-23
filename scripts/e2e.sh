#!/usr/bin/env bash
# Browser smoke test: a real server with the embedded console, a fake TMS and
# Postgres, driven by Playwright (web/e2e). Needs Go, Node, and Docker unless
# DATABASE_URL points at an empty database.
#
#   make e2e
#   E2E_CHROMIUM=/usr/bin/chromium make e2e     # use an installed browser
set -euo pipefail
cd "$(dirname "$0")/.."

port=${E2E_PORT:-18190}
tms_port=${E2E_TMS_PORT:-18191}
tmp=$(mktemp -d)
pids=()
container=
cleanup() {
  code=$?
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  if [ -n "$container" ]; then docker rm -f "$container" >/dev/null 2>&1 || true; fi
  if [ $code -ne 0 ] && [ -f "$tmp/server.log" ]; then echo "--- server warnings"; grep -E '"level":"(WARN|ERROR)"' "$tmp/server.log" | tail -n 20; fi
  rm -rf "$tmp"
}
trap cleanup EXIT

wait_for() { # url
  for _ in $(seq 1 120); do curl -sf -m 2 -o /dev/null "$1" && return 0; sleep 0.5; done
  echo "e2e: $1 did not come up"; return 1
}

(cd web && npm run -s build >/dev/null) # the server embeds web/dist
go build -o "$tmp/tmsfake" ./cmd/tmsfake
go build -o "$tmp/server" ./cmd/server

if [ -z "${DATABASE_URL:-}" ]; then
  container=$(docker run -d --rm -e POSTGRES_PASSWORD=e2e -p 127.0.0.1::5432 postgres:16-alpine)
  db_port=$(docker port "$container" 5432/tcp | sed 's/.*://')
  for _ in $(seq 1 60); do docker exec "$container" psql -U postgres -h 127.0.0.1 -tAc 'select 1' >/dev/null 2>&1 && break; sleep 0.5; done
  DATABASE_URL="postgres://postgres:e2e@127.0.0.1:$db_port/postgres?sslmode=disable"
fi

"$tmp/tmsfake" -addr "127.0.0.1:$tms_port" -ndrs 12 -rpm -1 >"$tmp/tms.log" 2>&1 & pids+=($!)
wait_for "http://127.0.0.1:$tms_port/"
key=$(curl -s -X POST "http://127.0.0.1:$tms_port/v1/sandbox/tenants" -H 'content-type: application/json' -d '{"name":"e2e"}' |
  sed -n 's/.*"api_key":"\([^"]*\)".*/\1/p')

# Throwaway values for a throwaway server on localhost.
env DATABASE_URL="$DATABASE_URL" HTTP_ADDR="127.0.0.1:$port" PUBLIC_BASE_URL="http://127.0.0.1:$port" \
  TMS_BASE_URL="http://127.0.0.1:$tms_port" TMS_API_KEY="$key" INGEST_ENABLED=true INGEST_AUTOSTART=false \
  EVAL_HOOKS=true LLM_MODE=off APP_SECRET=e2e-only-secret-e2e-only-secret-000 OPS_USERS=lead:lead:e2e-lead,desk:ops:e2e-desk \
  "$tmp/server" >"$tmp/server.log" 2>&1 & pids+=($!)
wait_for "http://127.0.0.1:$port/readyz"

cd web
E2E_BASE_URL="http://127.0.0.1:$port" E2E_TMS_URL="http://127.0.0.1:$tms_port" E2E_TMS_KEY="$key" npx playwright test "$@"
