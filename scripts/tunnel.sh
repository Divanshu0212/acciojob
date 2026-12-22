#!/usr/bin/env bash
# Instant public HTTPS address for the stack on this laptop (Cloudflare quick tunnel, no account).
#
#   scripts/tunnel.sh        tunnel to http://localhost:8080, starting the stack if needed
#   API_PORT=8090 scripts/tunnel.sh
#
# For demos and as a last resort. The address works only while this script runs, the laptop
# is awake and it is online; every start gives a new address. Use docs/deploy.md for grading.
# Uses cloudflared when installed, else its Docker image.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

PORT=${API_PORT:-8080}
LOCAL="http://localhost:$PORT"
IMAGE=cloudflare/cloudflared:latest

die() { echo "ERROR: $*" >&2; exit 1; }
command -v curl >/dev/null || die "curl is required"

if ! curl -fsS --max-time 5 -o /dev/null "$LOCAL/readyz" 2>/dev/null; then
  command -v docker >/dev/null || die "nothing answers on $LOCAL and docker is not installed"
  echo "Nothing answers on $LOCAL: starting the stack with docker compose (first build: a few minutes)..."
  [[ -f .env ]] || die "no .env file: run 'make env', set APP_SECRET and the OPS_USERS passwords in it, then try again"
  API_PORT=$PORT docker compose up -d --build --wait
fi

# An empty start request is answered 400 when the graded hooks are on, 404 when they are off.
hooks=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{}' "$LOCAL/api/eval/conversations" || true)

log=$(mktemp)
pid=""
cleanup() {
  [[ -z $pid ]] || kill "$pid" 2>/dev/null || true
  rm -f "$log"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

if command -v cloudflared >/dev/null; then
  cloudflared tunnel --no-autoupdate --url "$LOCAL" >"$log" 2>&1 &
elif command -v docker >/dev/null; then
  docker run --rm --network host "$IMAGE" tunnel --no-autoupdate --url "$LOCAL" >"$log" 2>&1 &
else
  die "install cloudflared or docker"
fi
pid=$!

echo "Opening the tunnel..."
url=""
for _ in $(seq 60); do
  url=$(grep -oE 'https://[a-z0-9]+(-[a-z0-9]+)+\.trycloudflare\.com' "$log" | head -n 1 || true)
  [[ -z $url ]] || break
  kill -0 "$pid" 2>/dev/null || { cat "$log" >&2; die "cloudflared stopped"; }
  sleep 1
done
[[ -n $url ]] || { cat "$log" >&2; die "no tunnel address after 60 seconds"; }

reachable="not reachable yet: new addresses can take a minute to appear in DNS"
for _ in $(seq 20); do
  if curl -fsS --max-time 5 -o /dev/null "$url/readyz" 2>/dev/null; then
    reachable="reachable"
    break
  fi
  sleep 3
done

cat <<EOF

  $url    ($reachable)

  Console      $url/ops
  Test it      scripts/remote_smoke.sh $url

  WARNING  Temporary address. It stops working when this script ends, the laptop sleeps or
           the network drops, and the next start gives a different one.
  WARNING  Everybody with the address can reach this laptop's server. Change the default
           OPS_USERS passwords in .env before sharing it.
  WARNING  Quick tunnels do not carry server-sent events: the console and the customer chat
           do not update live through this address. Reload the page to see changes.
EOF
[[ $hooks == 400 ]] || echo "  WARNING  The graded test hooks are off. Set EVAL_HOOKS=true in .env and restart the server."
echo
echo "  Press Ctrl+C to close the tunnel."
wait "$pid"
