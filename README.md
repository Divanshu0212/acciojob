# NDR Rescue Agent

A multilingual (English, Hinglish, Hindi, Tamil) agent that rescues failed COD deliveries for Dellivery: it chats with the customer, confirms a fix (reattempt, address update, prepaid, or return), and writes it back to the TMS **exactly once**, even when the TMS loses responses. The conversation layer is rules-first, so it stays correct when the LLM is unavailable. An ops console lets the desk see, audit, take over and switch off anything.

One Go binary (API + embedded React SPA + in-process jobs) and one Postgres.

## Architecture

```mermaid
flowchart LR
    subgraph TMS["Dellivery TMS (sandbox)"]
        T1[NDR feed /v1/ndr]
        T2[Shipments + writes]
        T3[Pincodes]
        T4[Webhook ndr.created]
    end

    subgraph APP["NDR Rescue service (single Go binary)"]
        ING[Ingestor<br/>poller + webhook]
        PRI[Priority queue<br/>₹ at risk, quiet hours]
        ORC[Conversation engine<br/>state machine per reason]
        NLU[NLU: rules → LLM → validator]
        SAFE[Safety: PII vault, promise guard,<br/>STOP gateway, injection guard]
        GW[Channel gateway<br/>web chat / voice / Telegram]
        WL[Write ledger + reconciler]
        TC[TMS client<br/>per-key limiter, retries, breaker]
        JOBS[Jobs: reminders, handoff,<br/>reconcile, poll]
        OPS[Ops API + SSE]
        EVAL[Eval hooks /api/eval/*<br/>EVAL_HOOKS=true]
    end

    DB[(Postgres<br/>state, ledger, timeline, jobs)]
    LLM[[LLM provider<br/>masked text only]]
    UI[React SPA<br/>customer chat + ops console]

    T4 --> ING
    T1 --> TC
    ING --> PRI --> ORC
    EVAL --> ORC
    ORC <--> NLU
    NLU <-->|masked| LLM
    ORC --> SAFE --> GW --> UI
    ORC --> WL --> TC --> T2
    TC --> T3
    JOBS --> ORC
    JOBS --> WL
    APP <--> DB
    OPS --> UI
```

## Quickstart

Requirements: Go 1.27+, Docker with Compose v2, GNU make.

```bash
make dev        # creates .env from .env.example, starts Postgres, runs the server on :8080
curl localhost:8080/healthz
curl localhost:8080/readyz
```

Other targets: `make test` (race detector; database tests use testcontainers, so Docker must be running), `make up` / `make down` (full stack in Docker), `make build`, `make web`, `make lint`, `make vuln`, `make eval`, `make probe`. Run `make help` for the list.

Production (free VM): set `DOMAIN` in `.env`, then `docker compose --profile prod up -d --build`. Caddy terminates HTTPS and proxies to the API with streaming enabled for SSE.

## Configuration

All configuration is environment variables, loaded and validated at startup by [`internal/config`](internal/config/config.go). See [`.env.example`](.env.example) for every variable with defaults, and [docs/PLANNING.md §13](docs/PLANNING.md#13-deployment-and-configuration) for what each one does.

## Repository layout

```
cmd/
  server/          API + SPA (+ jobs) in one process
  eval/            eval harness (placeholder)
  probe/           TMS sandbox probes (placeholder)
internal/
  config/          env → validated Config
  clock/           Clock interface, Real, Fake, IST
  logging/         slog JSON + MaskingHandler (PII masker plugs in here)
  db/              pgx pool, goose migrations (embedded, applied at startup)
    migrations/    0001_init.sql, …
  store/           data access; WithTx, advisory locks; one file per domain
  httpapi/         chi router, middleware, health probes, SPA, Module seam
  testutil/        NewPostgres(t): migrated throwaway DB per test
web/               React SPA; dist/ is embedded into the binary
docs/              planning, discovery, ADRs, runbook
```

Planned packages (tms, writeback, agent, llm, safety, channels, jobs, insights, brands) follow [docs/PLANNING.md §11](docs/PLANNING.md#11-repository-layout).

## Docs

- [docs/PLANNING.md](docs/PLANNING.md): design, data model, API surface, test strategy, execution plan

## Status

- [x] Scaffold: config, clock, logging, db + migrations, store helpers, HTTP router, Docker, CI
- [ ] TMS client (limiter with lanes, retries, breaker, paginator) + fake TMS
- [ ] Write ledger + read-back reconciliation (property test: zero duplicates under chaos)
- [ ] Conversation engine, rules NLU, playbooks, 4-language templates
- [ ] Eval hooks (`/api/eval/*`)
- [ ] Safety: PII vault + log masking, promise guard, STOP gateway
- [ ] LLM fallback (masked, structured output)
- [ ] Jobs: reminder, handoff, reconcile, poll (River)
- [ ] Customer web chat
- [ ] Ops console (queue, conversation, timeline, takeover, metrics, resilience)
- [ ] Bonus: pincode check, Hindi/Tamil script replies, browser voice call
- [ ] Deploy + eval report + discovery note
