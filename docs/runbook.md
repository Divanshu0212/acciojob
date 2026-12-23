# Runbook

For engineers running, deploying and operating ndr-rescue. Architecture: [architecture.md](architecture.md).

## 1. Local development

Requirements: Go 1.27+, Docker with Compose v2, GNU make, Node 22 (only to rebuild the SPA).

```bash
make dev          # creates .env from .env.example, starts Postgres (compose), runs the server on :8080
curl localhost:8080/healthz      # {"status":"ok"}
curl localhost:8080/readyz       # checks the database
open http://localhost:8080/ops   # console; users from OPS_USERS
```

| Target | Does |
|---|---|
| `make dev` | Postgres in Docker, server on the host with `.env` |
| `make up` / `make down` / `make logs` | Full stack (api + postgres) in Docker; `down` keeps the volume |
| `make test` | `go test -race ./...` (database tests start Postgres via testcontainers; Docker must run) |
| `make test-short` | Same without database tests |
| `make vet` / `make lint` / `make vuln` | `go vet`, golangci-lint, govulncheck |
| `make web` | Builds the SPA into `web/dist` (embedded by the next `go build`) |
| `make build` | Static binary in `bin/server` |
| `make eval` | `go run ./cmd/eval` (see §5) |
| `make probe` | Re-runs the sandbox probes, writes redacted fixtures |

Frontend only, no backend: `cd web && npm install && npm run dev:mock` (see [web/README.md](../web/README.md)). Against the Go server: `npm run dev` (Vite proxies `/api`).

Migrations are embedded and applied on every start. Add a new `internal/db/migrations/NNNN_name.sql`; never edit a merged one. `0004` is intentionally unused (0001–0003, 0005, 0006 exist): goose applies files in version order and a gap is fine, so do not renumber.

## 2. Environment variables

Source of truth: `internal/config/config.go` and `jobs.go`. The server refuses to start on an invalid value and logs non-fatal warnings (e.g. rules-only mode).

| Variable | Default | Required | Purpose |
|---|---|---|---|
| `DATABASE_URL` | none | **yes** | pgx DSN (compose overrides it to the `postgres` service) |
| `APP_SECRET` | none | **yes**, ≥ 32 chars | Session cookies, chat-link tokens, TMS key encryption, phone hashes (see §10) |
| `HTTP_ADDR` | `:8080` | | Listen address |
| `PUBLIC_BASE_URL` | empty | for webhooks | External URL: chat links and webhook registration |
| `LOG_LEVEL` | `info` | | debug, info, warn, error |
| `EVAL_HOOKS` | `false` | **true on the graded deploy** | Enables `/api/eval/*` (404 otherwise) |
| `TURN_DEADLINE` | `25s` | | Budget of one synchronous turn (1s–5m) |
| `TMS_BASE_URL` | sandbox URL | | TMS base |
| `TMS_API_KEY` | empty | for ingestion | Own tenant for polling/webhook; eval hooks bring their own key |
| `TMS_RPM` | `24` | | Token bucket per key (1–30) |
| `CHAOS` | `off` | | `on` enables the chaos transport at boot (defaults p500 0.1, lost 0.2, p429 0.05 if none saved) |
| `CHAOS_INCLUDE_EVAL` | `false` | | `true` lets chaos also fault eval-channel conversations; by default graded eval traffic is never faulted |
| `OPTOUT_SCOPE` | `phone` | | How far a STOP reaches **within one tenant**: `phone` (every shipment of that phone) or `shipment` (that AWB only). Eval conversations always use `shipment`; suppression never crosses tenants |
| `LLM_MODE` | `fallback` | | `off`, `fallback`, `always` |
| `LLM_PROVIDER` | empty | | `anthropic`, `gemini`, `groq`, or an ordered failover chain such as `gemini,groq`; empty = rules-only |
| `LLM_MODEL` | empty | if provider set | e.g. `claude-haiku-5-5`; used by every chain member without its own model (only one member may rely on it) |
| `GEMINI_MODEL` / `GROQ_MODEL` | empty | in a chain | Per-provider model ids, e.g. `gemini-2.5-flash-lite`, `llama-3.1-8b-instant` |
| `ANTHROPIC_API_KEY` / `GEMINI_API_KEY` / `GROQ_API_KEY` | empty | for that provider | One key each (still supported) |
| `GEMINI_API_KEYS` / `GROQ_API_KEYS` | empty | | Comma-separated key lists, merged with the single-key variable (duplicates dropped) and rotated round-robin |
| `LLM_KEY_RPM` | `gemini=10,groq=25` | **set from the dashboard** | Requests/minute per key: `N` or `gemini=10,groq=25` |
| `LLM_KEY_RPD` | `0` (unlimited) | | Requests per rolling 24h per key, same syntax |
| `LLM_COOLDOWN` | `60s` | | Minimum rest for a key after a 429 (1s–1h) |
| `REMINDER_DELAY` / `HANDOFF_DELAY` | `2h` / `4h` | | No-reply timers; handoff must be later than reminder. Demo: `60s` / `120s` |
| `CONTACT_WINDOW` | `08:00-21:00` | | IST window for outbound contact; brand quiet hours override |
| `OPS_USERS` | empty | to log in | `user:role:password,...`, role `ops` or `lead` |
| `TELEGRAM_BOT_TOKEN` | empty | | Customers can continue the chat on Telegram ([how](#telegram)); empty = off |
| `MSG_COST_INR` / `RTO_COST_INR` | `0.136` / `175` | | Cost meter: ₹ per message sent, ₹ per avoided return |
| `USD_INR` | `92.9` | | Rupees per dollar for LLM token prices (dollar prices: `internal/llm/pricing.go`) |
| `INGEST_ENABLED` | `false` | | Poll `TMS_API_KEY`'s feed and accept `POST /webhooks/tms` |
| `INGEST_AUTOSTART` | `false` | | Start conversations automatically (priority order, inside the window) |
| `INGEST_POLL_INTERVAL` | `2m` | | Poll period (10s–24h) |
| `INGEST_STARTS_PER_MIN` | `6` | | First-contact budget (1–30) |
| `WEBHOOK_SECRET` | empty | | ≥ 16 chars; then required on the webhook |
| `POSTGRES_USER` / `POSTGRES_PASSWORD` / `POSTGRES_DB` | `ndr` | compose | Postgres container |
| `DOMAIN` | `localhost` | prod profile | Hostname Caddy gets a certificate for |

For the **graded deployment** ([template](../deploy/env.prod.example)): `EVAL_HOOKS=true`, `CHAOS=off`, `INGEST_ENABLED=true` with `INGEST_AUTOSTART=false` (our own tenant's NDRs appear in the console and nobody is contacted until a person starts one), short timers (`REMINDER_DELAY=60s`, `HANDOFF_DELAY=120s`) so a no-reply case shows reminder then handoff via the `tick` hook, and a paid LLM or `LLM_MODE=off`.

### LLM keys: rotation, failover, check

Free-tier Gemini / Groq keys have small per-minute and per-day limits, so the server spreads calls over every configured key and degrades to rules/templates instead of stalling a turn:

- **Rotation** (`internal/llm/keypool.go`): each HTTP request leases the next key round-robin, skipping keys that are cooling down, at their `LLM_KEY_RPM` (sliding minute) or `LLM_KEY_RPD` (rolling 24h, minute buckets; not the provider's calendar-day reset) budget, or disabled.
- **429**: that key rests `max(Retry-After / Gemini retryDelay / Groq "try again in" or x-ratelimit-reset-*, LLM_COOLDOWN)`; a 429 naming a per-day quota marks it `daily_exhausted` for at least 1h. The request is retried once on a **different** key.
- **401 / 403 / Gemini `API_KEY_INVALID`**: the key is disabled until restart; one warning is logged with its fingerprint.
- **5xx / transport**: the key rests 2s; retried once on another key.
- **No key free** within min(1s, turn deadline): `ErrRateLimited` at once, nothing is sent, and the engine uses rules/templates.
- **Failover chain** (`LLM_PROVIDER=gemini,groq`): rate-limited / 5xx / timed-out / bad-key failures pass to the next provider (a non-last provider gets 60% of the remaining time); bad JSON, refusals and truncation do not. `llm_calls` rows and the Decision Trace name the provider/model that actually answered.
- **Resilience page**: the "LLM keys" card (`GET /api/ops/resilience` → `llm`) shows fingerprint, provider, state, req/min, req/day and cooldown per key.

Keys are secrets: they never appear in logs, errors, traces, `llm_calls` or API responses, only as 8-hex sha256 fingerprints.

Before a deploy, check every key (lists models, confirms the configured model is visible to the key, and makes one tiny JSON-schema extraction on a masked sentence):

```bash
go run ./cmd/llmcheck              # reads the environment + ./.env if present (file wins, like make dev)
go run ./cmd/llmcheck -env prod.env -timeout 30s
```

**Going paid.** Put Gemini first, `LLM_PROVIDER=gemini,groq`: at paid prices Gemini 3.1 Flash-Lite costs about ₹0.064 per call against ₹0.088 for Groq `gpt-oss-120b` ([measured](eval_report.md#latency-and-cost)), and Google does not use paid-tier prompts to improve its products (it does on the free tier). Raise `LLM_KEY_RPM` to the paid limit. When a price or the exchange rate changes, update `internal/llm/pricing.go` or `USD_INR`; the meter prices new calls only.

`llmcheck` prints one row per key (provider, key fingerprint, models ok, model available, extraction ok, JSON-schema mode, latency, error code) and exits non-zero when no key works.

## 3. Deploy

Steps for every path (Render + Neon, a VM, a laptop tunnel) and the check to run afterwards: [deploy.md](deploy.md).

The image builds natively for the host arch (the Dockerfile builds the SPA, then a static Go binary, then a distroless non-root image with a built-in healthcheck). Migrations run on start. On a VM, Caddy terminates HTTPS and proxies to `api:8080` with `flush_interval -1` so SSE streams are not buffered; Postgres and the API bind to `127.0.0.1` only.

## 4. Database connection

Use a direct Postgres connection, not a transaction-mode pooler (Neon hosts with `-pooler`, PgBouncer). River relies on `LISTEN`/`NOTIFY` and migrations on a session advisory lock; a pooler supports neither, and nothing warns you: the server starts and looks healthy, but job notifications are lost and the lock does not protect concurrent starts.

## 5. Sandbox key and the eval

Create a tenant (each gets its own copy of the 2,000 NDRs and its own AWB prefix):

```bash
curl -s -X POST https://d2fx6o52qv8n2b.cloudfront.net/v1/sandbox/tenants \
  -H 'content-type: application/json' -d '{"name":"ndr-dev"}'
# → {"tenant_id": "...", "api_key": "...", "ndr_events": 2000}
```

Put it in `.env` as `TMS_API_KEY` only if you want ingestion. Never commit keys; the server stores keys encrypted and logs only an 8-char fingerprint.

Start one conversation by hand (what the graders do):

```bash
AWB=$(curl -s -H "Authorization: Bearer $KEY" "$TMS/v1/ndr?status=open&per_page=1" | jq -r '.data[0].awb')
curl -s -X POST localhost:8080/api/eval/conversations -H 'content-type: application/json' \
  -d "{\"awb\":\"$AWB\",\"tms_api_key\":\"$KEY\"}"
curl -s -X POST localhost:8080/api/eval/conversations/<id>/messages -H 'content-type: application/json' \
  -d '{"text":"kal shaam mein aa jao"}'
```

Run the harness (needs `data/pilot/sample_conversations.jsonl` locally; it creates fresh tenants and NDRs on the sandbox, then checks real TMS state):

```bash
go run ./cmd/eval -server http://localhost:8080 -smoke -tenants 2       # 10 stratified cases
go run ./cmd/eval -server http://localhost:8080                          # dev split (200)
go run ./cmd/eval -server https://$DOMAIN -split holdout -min-accuracy 0.97   # at most once a day
```

Reports land in `eval/reports/`. Expect ~4–5 conversations per minute per tenant (30 req/min per key, shared with the server). Rules, flags and scoring: [eval/README.md](../eval/README.md). Chaos does not touch eval traffic: requests for eval-channel conversations are marked and the chaos transport passes them through unless `CHAOS_INCLUDE_EVAL=true` (counted as `SkippedEval`). Opt-outs on the eval channel are per shipment: the sandbox clones every new NDR from the tenant's first row, so all of them share one phone, and a phone-wide STOP would silence every later case.

## 6. Kill switch

Console: Settings → global switch (confirm step) or per-brand switches. API (lead only):

```bash
# log in first: curl -c cookies -H 'content-type: application/json' -d '{"username":"ritu","password":"…"}' $BASE/api/ops/login
J='content-type: application/json'
curl -b cookies -H "$J" -X POST $BASE/api/ops/settings/kill-switch -d '{"enabled": false}'                 # all brands off
curl -b cookies -H "$J" -X POST $BASE/api/ops/settings/kill-switch -d '{"brand":"boAt","enabled": false}'  # one brand
```

Effect: new NDRs are queued for ops (timeline `kill_switch`), customer turns and due timers route to ops instead of replying, and the gateway blocks any agent message. Ops replies and actions still work. Re-enable with `"enabled": true`. Every switch is in `audit_log`.

## 7. Chaos switch

Resilience page → Chaos panel (lead only), or `POST /api/ops/settings/chaos` with `{"enabled": true, "p500": 0.1, "p_lost_response": 0.3, "p429": 0.05, "latency_ms": 300}` (probabilities sum ≤ 1, latency ≤ 10,000 ms). It sits in front of the **real** TMS client, so lost responses really commit on the sandbox and then vanish: watch "duplicate writes prevented", reconciliations and retries climb while the TMS timeline keeps exactly one event. Settings persist in `app_settings` across restarts. Eval-channel conversations are skipped unless `CHAOS_INCLUDE_EVAL=true`. Switch it off after the demo.

## 8. Approving writes (shadow mode)

Brands page → set autonomy to `approve_writes` (or `draft_only`). The agent still chats and confirms, then parks the write as `AWAITING_APPROVAL` (flag `awaiting_approval`, customer told "confirming"). Workbench → Outcome & Writes → **Approve** sends it through the ledger (`POST /api/ops/conversations/{id}/approve`). In `draft_only` agent replies are stored as drafts and not sent.

### Ops corrections (quick actions)

A console action (Workbench → Reschedule / Address / Pay online / Return; `POST /api/ops/conversations/{id}/actions/{reattempt|address|prepaid|rto}`) is a **correction, not a customer amendment**: the brand's `max_amendments` does not apply and it does not use up the customer's amendment. It is still exactly-once: superseding a landed write takes the next revision (new idempotency key), and repeating the same correction replays it. It is still refused after an opt-out (local or on the TMS), while another write for the AWB is `PENDING_RECONCILE`, and after an RTO done outside our system. A **reattempt after an RTO that we wrote** needs `"override": true` in the body (e.g. `{"date":"2026-12-24","slot":"morning","override":true}`); without it the API answers 409 `write_refused`. A correction that supersedes a landed write logs a timeline event `ops.override` (actor `ops:<user>`) and an `audit_log` row `ops.override` next to `action.<kind>`.

## 9. PENDING_RECONCILE writes

Normally nothing to do: the `reconcile` periodic job runs every 30 s, picks open writes (`PENDING`, `SENT`, `AMBIGUOUS`, `PENDING_RECONCILE`) untouched for 30 s and not under a send lease, reads back first, resends with the same key only if absent, and the engine messages the customer when it settles. After 24 h a write gets one last read-back and becomes `FAILED` (handed to ops).

Inspect:

```sql
SELECT id, action, status, attempts, last_error, updated_at, claimed_until
FROM tms_writes WHERE status IN ('PENDING','SENT','AMBIGUOUS','PENDING_RECONCILE') ORDER BY updated_at;
```

If rows are not moving: check the breaker on the Resilience page (open breaker = TMS down; it retries every 30 s), the `reconcile` jobs in `river_job`, and logs for `resolve key` errors (a tenant key that cannot be decrypted, see §10). Restarting the server is safe: leases expire and the job runs on start. Do not edit ledger rows by hand; to finish a write manually, take over the conversation and use a quick action (it goes through the ledger and its guards). To not wait for the job, press **Settle now** on the Resilience page (`POST /api/ops/reconcile`): the same pass at once, for up to 20 writes, with an audit row.

## 10. Rotating APP_SECRET

`APP_SECRET` keys four things: ops session cookies, customer chat-link tokens, TMS key encryption in `tenants`, and phone hashes in `suppression_list`. `cmd/rekey` moves the two stored ones to the new secret, in one transaction:

1. Kill switch on, wait until no write is open (Resilience page), take a backup (§11), stop the server.
2. Dry run. It prints counts only and changes nothing:

```bash
export DATABASE_URL=...  OLD_APP_SECRET=...  APP_SECRET=...   # current secret, new secret
go run ./cmd/rekey
```

3. `go run ./cmd/rekey -apply`, then set the new `APP_SECRET`, start the server, kill switch off.

Afterwards everyone logs in again, and old chat links stop working (new ones appear in the console).

Phone hashes cannot be reversed, so the tool finds an opt-out's phone among the NDRs we stored. If a phone-wide opt-out has no known phone, or a TMS key opens with neither secret, it **changes nothing** and exits with 1: a lost opt-out could mean messaging somebody who said STOP. The usual reason is a wrong `OLD_APP_SECRET`. Running it twice is harmless.

## 11. Backups

Compose stores Postgres in the `pgdata` volume. Daily dump (cron on the VM):

```bash
docker compose exec -T postgres pg_dump -U ndr -Fc ndr > backups/ndr-$(date +%F).dump
```

Restore into an empty database: `docker compose exec -T postgres pg_restore -U ndr -d ndr --clean < backups/ndr-YYYY-MM-DD.dump`. Copy dumps off the VM; they contain customer data (raw messages, phones), so store them encrypted. Neon has point-in-time restore on its own. An automated off-site backup job is **next**.

## 12. Reading the Resilience page

| Panel | Meaning | Act when |
|---|---|---|
| Token gauge per key | Tokens left in the 24/min bucket; lane depths P0 (live turn), P1 (writes/reconcile), P2 (polling) | P0 waiting > 0 for long: polling is too aggressive; raise `INGEST_POLL_INTERVAL` |
| Paused until | A 429 `Retry-After` paused the key | Repeated: another client shares the key |
| Breaker | `open` after 5 consecutive transient failures, half-open after 30 s | Open: TMS down; customers get "confirming", reconcile catches up |
| Calls by status / retries | Every TMS call (`tms_calls`) | 5xx spike without chaos: tell the TMS team |
| Writes | succeeded, reconciled, pending, rejected, **duplicates prevented** | Pending growing: see §9 |
| Recent calls | Last calls with lane, attempt, latency | |

### Re-attempt success (Metrics page)

An hourly job (`delivery_check`) reads the shipments whose booked day is over, at low priority, and records *delivered*, *failed again* or *returned*. A shipment without a result is read again after 12 hours, for at most 7 days. Until the TMS reports something the tile says "no delivery result yet" and shows no percentage. The sandbox never reports deliveries; if the real TMS uses another event name than `DELIVERED`, change `tms.EventDelivered`.

## 13. Telegram

<a id="telegram"></a>
Optional and free. Customers can move a chat from the web page to a Telegram bot.

1. In Telegram, write `/newbot` to @BotFather and copy the token.
2. Set `TELEGRAM_BOT_TOKEN` and restart. The log says `telegram bot connected`; a wrong token logs `TELEGRAM_BOT_TOKEN was refused` and everything else keeps working.
3. In the console, open a conversation and press **Telegram link**. Whoever opens that link in Telegram and presses Start continues this conversation there, with buttons for the choices.

A bot cannot write to somebody first, so the customer has to open the link. Messages go through the same engine and gateway as the web chat: STOP, the promise guard, takeover and the kill switch work the same. One bot belongs to one running server; use a second bot for local tests. If a customer blocks the bot, delivery there stops and the web chat still works.

## 14. Troubleshooting

- **429 storms**: the limiter runs at 80% of the quota, so 429s mean the key is shared (eval harness, a second server, manual curl). The harness keeps itself to `-tms-rpm 12`; use more tenants (`-tenants`) instead of more speed. The bucket pauses on `Retry-After` by itself.
- **Breaker open**: the TMS returned 5 transient failures in a row (or chaos is on). Check `/api/ops/settings` for chaos, then the sandbox. Validation errors (4xx) never trip it.
- **SSE not updating behind a proxy**: the proxy is buffering. Caddy needs `flush_interval -1` (in the repo's Caddyfile); nginx needs `proxy_buffering off` (the server also sends `X-Accel-Buffering: no`); keep idle timeouts above the 15 s heartbeat. The server sets no write timeout for this reason.
- **Eval hook returns 404**: `EVAL_HOOKS` is not `true`.
- **Console login fails**: `OPS_USERS` empty or malformed (startup log names the entry, never the password). Cookies are `Secure` behind HTTPS (`X-Forwarded-Proto`).
- **Replies in English for a Tamil customer**: the customer has not written yet and the NDR language is null; replies follow the customer's script once they write.
- **No reminder fired**: outside the contact window it moves to the next window start; `POST /api/ops/tick` (console: "Fire due reminders now") fires what is due.
