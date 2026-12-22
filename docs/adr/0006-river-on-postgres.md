# ADR 0006: River on Postgres for background jobs

**Status:** accepted · 21 Dec 2026

## Context
We need: exactly one no-reply reminder then a handoff per conversation, a periodic reconcile pass for ambiguous writes, NDR polling, first-contact dispatch, webhook registration. Adding Redis or a broker would be a second stateful service on a 1 GB VM.

## Decision
River (`riverqueue/river`) in-process on the same Postgres. Queues: `reminders`, `reconcile`, `ingest`, default. Reminder/handoff jobs are unique by (kind, conversation_id); periodic jobs (due sweep 60 s, reconcile 30 s, poll `INGEST_POLL_INTERVAL`, dispatch 15 s) are singletons. The conversation row stays the source of truth for timers (`reminder_at`, `handoff_at`); every worker goes back through the engine, which re-checks state under the per-conversation advisory lock. `DueSweep` catches anything a job missed.

## Consequences
- Jobs and state share transactions and backups; no extra service.
- "At most one reminder" holds even with duplicate inserts or restarts.
- Throughput is bounded by Postgres, far above the TMS's 24 req/min budget.
