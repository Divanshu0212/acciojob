# ADR 0001: Modular monolith in Go + one Postgres

**Status:** accepted · 21 Dec 2026

## Context
Five-day build, free-tier hosting (1 GB VM or Render free), graders calling synchronous eval hooks that must not cold-start. The hard parts are concurrency (one rate limiter, breaker and priority dispatcher per TMS key) and correctness of TMS writes, not scale: the TMS allows 30 req/min per key.

## Decision
One Go binary (`cmd/server`): chi HTTP API, embedded React SPA (`web/embed.go`), embedded goose migrations, and River workers in-process. One Postgres holds state, the write ledger, timeline and the job queue. Packages under `internal/` are the module boundaries (tms, writeback, agent/*, safety, channels, jobs, ...). Business code never calls `time.Now` (`internal/clock`), so IST edge cases are testable.

## Consequences
- One deploy artifact (distroless image), one URL, no CORS; `docker compose up` runs everything.
- `context.Context` deadlines carry the 25 s turn budget through every TMS and LLM call.
- Single replica: the SSE replay ring, chat call registry and per-key limiter are in-memory. Scaling out needs a shared limiter (e.g. Redis) and sticky SSE; not needed at 24 req/min/key.
- No Python NLP libraries (Presidio, spaCy); acceptable because PII masking uses a known-entity vault plus regex (ADR 0005, `internal/safety`).
