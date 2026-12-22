#!/usr/bin/env bash
# Start (or update) the production stack on this machine: server, Postgres and Caddy with HTTPS.
#
#   sudo deploy/vm-up.sh                          first run and every later update
#   sudo DOMAIN=ndr.example.org deploy/vm-up.sh   first run with your own host name
#
# First run: writes .env from deploy/env.prod.example with generated secrets, a fresh TMS
# sandbox tenant and <public ip>.sslip.io as the host name. An existing .env is never
# changed: APP_SECRET and POSTGRES_PASSWORD must stay the same for the life of the database.
# Works on x86-64 and ARM64. Secrets are written to .env only, never printed.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
ENV_FILE=.env
TEMPLATE=deploy/env.prod.example
COMPOSE=(docker compose --profile prod)

log() { printf '[vm-up] %s\n' "$*"; }
die() { printf '[vm-up] ERROR: %s\n' "$*" >&2; exit 1; }

env_get() { sed -n "s/^$1=//p" "$ENV_FILE" | tail -n 1; }

# set_var FILE KEY VALUE: replace "KEY=..." in place. The value travels through the
# environment, so it needs no escaping and never shows up in the process list.
set_var() {
  local tmp="$1.tmp"
  KEY=$2 VALUE=$3 awk '
    index($0, ENVIRON["KEY"] "=") == 1 { print ENVIRON["KEY"] "=" ENVIRON["VALUE"]; next }
    { print }' "$1" >"$tmp"
  mv "$tmp" "$1"
}

public_ip() {
  local url ip
  for url in https://checkip.amazonaws.com https://api.ipify.org https://ifconfig.me/ip; do
    ip=$(curl -4fsS --max-time 10 "$url" 2>/dev/null | tr -d '[:space:]') || continue
    if [[ $ip =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
      echo "$ip"
      return 0
    fi
  done
  return 1
}

# A sandbox tenant is free and needs no account. Prints the key, or nothing on failure.
new_tms_key() {
  curl -fsS --max-time 30 --retry 4 --retry-all-errors -X POST \
    -H 'Content-Type: application/json' -d '{"name":"ndr-rescue-console"}' \
    "$1/v1/sandbox/tenants" 2>/dev/null |
    sed -n 's/.*"api_key"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p'
}

write_env() {
  local domain=${DOMAIN:-} ip tms_url key
  if [[ -z $domain ]]; then
    ip=$(public_ip) || die "cannot find the public IP; run again with DOMAIN=<host name>"
    domain="${ip//./-}.sslip.io"
  fi
  # A tmp file with 0600 first, so a failure half-way leaves no partial .env behind.
  local new="$ENV_FILE.new"
  (umask 077 && cp "$TEMPLATE" "$new")
  chmod 600 "$new"
  tms_url=$(sed -n 's/^TMS_BASE_URL=//p' "$new")
  key=$(new_tms_key "$tms_url") || key=""
  [[ -n $key ]] || log "WARNING: no TMS sandbox tenant (TMS unreachable?): the console queue stays empty until TMS_API_KEY is set in $ENV_FILE"
  umask 077
  set_var "$new" TMS_API_KEY "$key"
  set_var "$new" APP_SECRET "$(openssl rand -hex 32)"
  set_var "$new" POSTGRES_PASSWORD "$(openssl rand -hex 24)"
  set_var "$new" WEBHOOK_SECRET "$(openssl rand -hex 24)"
  set_var "$new" OPS_USERS "lead:lead:$(openssl rand -hex 8),ops:ops:$(openssl rand -hex 8)"
  set_var "$new" DOMAIN "$domain"
  set_var "$new" PUBLIC_BASE_URL "https://$domain"
  mv "$new" "$ENV_FILE"
  log "wrote $ENV_FILE for https://$domain"
}

# Asks the local Caddy for the public name. curl verifies the certificate, and a CA only
# issues one after reaching this machine from the internet, so success proves both.
wait_https() { # wait_https SECONDS DOMAIN
  local deadline=$((SECONDS + $1))
  until curl -fsS --max-time 5 --resolve "$2:443:127.0.0.1" -o /dev/null "https://$2/readyz" 2>/dev/null; do
    ((SECONDS < deadline)) || return 1
    sleep 3
  done
}

command -v docker >/dev/null || die "docker is not installed (sudo apt-get install -y docker.io docker-compose-v2)"
docker compose version >/dev/null 2>&1 || die "docker compose v2 is not installed (sudo apt-get install -y docker-compose-v2)"
docker info >/dev/null 2>&1 || die "cannot talk to docker: run with sudo"

if [[ -f $ENV_FILE ]]; then
  log "keeping the existing $ENV_FILE"
  if [[ -n ${DOMAIN:-} && $DOMAIN != "$(env_get DOMAIN)" ]]; then
    die "$ENV_FILE already uses DOMAIN=$(env_get DOMAIN); edit DOMAIN and PUBLIC_BASE_URL there to change it"
  fi
else
  write_env
fi
domain=$(env_get DOMAIN)
[[ -n $domain ]] || die "DOMAIN is empty in $ENV_FILE"

# A prebuilt image saves a small VM a long build. Without one, build for this CPU.
if [[ -n $(env_get NDR_IMAGE) ]] && "${COMPOSE[@]}" pull --quiet api 2>/dev/null; then
  log "using the prebuilt image $(env_get NDR_IMAGE)"
else
  log "no prebuilt image available: building from source (5-20 minutes on a small VM)"
  "${COMPOSE[@]}" build api
fi
"${COMPOSE[@]}" up -d --no-build --wait --wait-timeout 180

log "stack is up; waiting for the HTTPS certificate"
if wait_https 180 "$domain"; then
  log "READY: https://$domain   (console: https://$domain/ops)"
else
  log "the stack runs, but https://$domain has no certificate yet. Check that TCP ports 80 and 443"
  log "are open in the cloud firewall and that $domain points here. Details: ${COMPOSE[*]} logs caddy"
fi
log "console logins:  sudo grep OPS_USERS $PWD/$ENV_FILE"
