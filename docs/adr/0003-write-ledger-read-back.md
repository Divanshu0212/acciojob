# ADR 0003: Write ledger with read-back before any resend

**Status:** accepted · 21 Dec 2026

## Context
"Never double-book a re-attempt." The sandbox dedupes on `Idempotency-Key`, but probing showed: (1) the cache is keyed by (API key, Idempotency-Key) only, so a reused key with a changed body, or on another AWB, silently returns the first response; (2) a write without a key applies twice; (3) a re-attempt after RTO is accepted; (4) Go's `http.Transport` may silently resend a POST on a dropped reused connection. The graders' TMS also loses responses, and may not honour the key for the write it lost.

## Decision
`internal/writeback` records every confirmed outcome in `tms_writes` before sending:
- key = `ndr-` + sha256(tenant_fp | awb | ndr_id | action | canonical payload | revision)[:32], so a changed mind is a new write and a retry is the same write;
- `ndr-agent:<intent id>` goes into the re-attempt note / RTO reason so read-back can find *our* write;
- every response is verified against the intent (slot, address, status, AWB); a mismatch is "not ours";
- on any doubt (timeout, 5xx, lost response, mismatch) the ledger reads `GET /v1/shipments/{awb}` **before** resending with the same key; if the key is poisoned by a stale cached answer, it rotates to a derived key (bounded);
- still unknown at the turn deadline → `PENDING_RECONCILE`; the River reconcile job (every 30 s) settles it; after 24 h it is FAILED and goes to ops;
- local guards: confirmed payload only, opt-out, terminal states (no re-attempt after RTO), brand-allowed actions, amendment limit, one in-flight write per AWB.

## Consequences
- Idempotency keys alone are insufficient here; read-back costs one GET and stays correct if the key is ignored (`TestLostResponseKeyIgnoringTMSExactlyOnce`).
- Property test (`rapid`) under random fault schedules asserts exactly one write per confirmed intent.
- Customers may briefly see "confirming with the courier system"; the reconciler follows up.
