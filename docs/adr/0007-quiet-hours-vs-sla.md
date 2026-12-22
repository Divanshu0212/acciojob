# ADR 0007: Quiet hours vs the 30-minute contact SLA

**Status:** accepted (to confirm with Ritu) · 21 Dec 2026

## Context
The brief: reach every NDR customer within 30 minutes. The pilot data: 45% of attempts are logged outside 08:00–21:00 IST and 32% between 22:00 and 06:00. Messaging at 2 a.m. annoys customers and raises opt-outs; for voice it is also illegal outside 09:00–21:00.

## Decision
- `CONTACT_WINDOW` (default `08:00-21:00` IST) bounds all outbound contact; a brand's `quiet_hours` overrides it.
- Ingested NDRs outside the window are queued and prioritised (₹ at risk × P(rescue) × 2nd-attempt boost); first messages go out from the window start, budgeted by `INGEST_STARTS_PER_MIN`.
- Reminders respect the window. The SLA clock (`sla_due_at`) counts contactable minutes only.
- The `eval` channel is exempt, so graded hooks reply at any hour.

## Consequences
- The 30-minute SLA is measured inside the window; overnight NDRs are measured against 08:15.
- A morning burst competes for the 24 req/min TMS budget; the priority score decides who goes first.
- Night-time attempt stamps also feed the Ghost-Attempt Radar (Insights page).
