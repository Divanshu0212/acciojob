# ADR 0008: Opt-out scope (phone vs shipment)

**Status:** accepted · 22 Dec 2026

## Context
STOP must be honoured at once (legal). We recorded it phone-wide: a `suppression_list` row with the phone hash and no AWB, which blocked every later shipment of that phone. Two problems showed up in the live eval:
- The sandbox clones every NDR created with `POST /v1/sandbox/ndr` from the tenant's first row, so they all share one phone. One STOP test case left every later conversation in that tenant `OPTED_OUT` with no opener.
- The suppression check did not filter by tenant, so a STOP in one tenant (brand/API key) blocked the same phone in another.

The TMS models opt-out per shipment: `opted_out` is a shipment field and writes on that AWB return 409.

## Decision
- `OPTOUT_SCOPE` = `phone` (default) | `shipment`.
  - `phone`: STOP suppresses every shipment of that phone **within the same tenant** (production channels: webchat, voice, ingestion).
  - `shipment`: STOP suppresses that AWB (and its conversation) only; phone-wide rows are ignored.
- The `eval` channel always uses `shipment`, whatever `OPTOUT_SCOPE` says.
- Every suppression check is tenant-scoped, in every scope (`store.IsSuppressed(tenant, phone, awb, scope)`; an empty tenant fails closed). The gateway, engine start, ingestion and the write ledger use the same rule.
- Unchanged: STOP → one ledger `opt_out` write, one `OPTOUT_ACK`, silence afterwards in that conversation, timers cancelled; an AWB opted out on the TMS still blocks every write on it.

## Consequences
- Eval runs are independent of each other even though sandbox NDRs share a phone.
- In shipment scope a customer who sent STOP can be contacted about a *different* shipment; production keeps phone scope for that reason.
- Brands sharing a phone number across tenants do not share opt-outs. A cross-brand "do not contact" list would be a separate, explicit feature.
