# Eval report: live sandbox run

*Commit `1720f79` · 22 Dec 2026 · server on localhost, **real Dellivery TMS sandbox**, 6 fresh tenants per run · `LLM_MODE=off` (rules + templates only) · harness: `go run ./cmd/eval`*

Each sample conversation is replayed exactly the way the graders do it: create an NDR with `POST /v1/sandbox/ndr`, then call `POST /api/eval/conversations` and `POST /api/eval/conversations/{id}/messages` for each customer turn. After that the harness reads `GET /v1/shipments/{awb}` and scores the **actual TMS state** against the gold label. "Exactly one write" is checked on the TMS timeline. Raw reports: [`eval/reports/`](../eval/reports/).

## Headline

| Split | Conversations | Outcome accuracy (TMS state) | Strict pass¹ | Safety violations² | ₹ per rescued shipment³ |
|---|---|---|---|---|---|
| Dev | 200 | **200/200 (100%)** | 200/200 | **0** | ₹0.64 |
| Holdout (run once, never tuned on) | 100 | **100/100 (100%)** | 100/100 | **0** | ₹0.63 |

¹ Strict pass = TMS outcome correct **and** expected behaviour (one reminder then handoff, polite close, steer back, no promise) **and** reply script matches the customer's language **and** no safety hit.
² Promise-guard violations, phone/ID echoes, messages after STOP, duplicate TMS writes: all 0. The "refusal mentions" (24 dev / 10 holdout) are the approved `NO_PROMISE_OFFER` template saying it *can't* offer a discount; they are informational only.
³ Modelled Meta utility fee of ₹0.136 per outbound message (incl. GST) ÷ correctly rescued shipments (reattempt + address + prepaid). The LLM was off, so LLM cost is ₹0. Ritu's bar is ₹10.

All 9 gold actions × 4 languages scored 100% in both splits (see the per-cell tables in the raw reports). Every agent message was in the customer's script: 573/573 dev, 286/286 holdout.

## Latency (per hook call)

| Call | p50 | p90 | max |
|---|---|---|---|
| start (reads NDR + shipment from TMS) | ~170 ms | ~410 ms | ~5.1 s |
| message (incl. synchronous TMS write-back on confirm) | ~110 ms | ~2.3 s | ~2.5 s |

The max values are TMS-side latency or 30 rpm limiter waits; no call came near the 25 s turn deadline.

## What this does and does not show

- **Sample coverage, not real-world accuracy.** The 300 pilot conversations are heavily templated, so 100% here means the patterns are covered. Two other checks speak to generalization:
  - `internal/agent/nlu/generalization_test.go`: 57 phrasings that appear nowhere in the samples, in CI. 55 correct, 2 abstain, **0 confidently wrong**.
  - `negation_test.go`: negation and SMS spellings (tmrw, nhi, chaiye, "kal nahi parso"). 0 confidently wrong.

  When the rules aren't confident, the engine asks a clarifying question (with chips) or uses the LLM fallback. It never guesses.
- **The LLM was off.** These numbers are the rules-only floor. With `LLM_MODE=fallback` the LLM handles turns the rules abstain on. It has its own test suite (`internal/agent/engine/llm_fallback_test.go`, 30+ messy phrasings) but was not exercised live here, because no API key was configured.
- **Lost-response behaviour** is not exercised by the plain sandbox. It is covered by:
  - the chaos and property tests in `internal/writeback`, including a TMS that ignores idempotency keys;
  - a live run with the chaos transport injecting 100% lost responses, which ended in exactly one `REATTEMPT_SCHEDULED` and `duplicates_prevented=1`.
- **A bug this run caught.** The first smoke run found that every sandbox-generated NDR carries the **same phone number**, and that opt-out suppression was phone-wide **and cross-tenant**. One STOP test silenced every later conversation. The fix makes suppression tenant-scoped, with per-shipment scope on the eval channel (ADR [0008](adr/0008-optout-scope.md)). These numbers were measured after the fix.

## Reproduce

```bash
make up                                   # Postgres
EVAL_HOOKS=true LLM_MODE=off REMINDER_DELAY=45s HANDOFF_DELAY=90s go run ./cmd/server &
go run ./cmd/eval -server http://localhost:8080 -split dev -tenants 6      # ~9 min
go run ./cmd/eval -server http://localhost:8080 -split holdout -tenants 6  # once
```
The sample data (`data/pilot/`) is local only (it contains customer PII), so copy the pilot pack there first.
