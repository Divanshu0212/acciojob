-- 0002_writeback: columns the exactly-once write ledger needs
-- (internal/writeback, docs/PLANNING.md §5.2).
--
--   tenant_fp       the tenant fingerprint that went into the idempotency key,
--                   so the reconciler can rebuild the intent from the row.
--   ndr_id          amendment guard: "max N reattempts per NDR".
--   key_generation  0 = the intent key is sent as-is. Bumped only when the
--                   TMS answers our key with a cached body that is provably
--                   not our write (read-back shows it did not land): the
--                   sandbox caches by key alone, so that key is poisoned.
--   claim_token /   a lease: the one process/goroutine allowed to send this
--   claimed_until   write right now. Never held across a DB transaction; it
--                   expires on its own if the holder dies.
--   baseline_json   optional pre-send shipment counters for the read-back
--                   fallback when the TMS drops the note tag.
--   ambiguous_seen  the outcome was unknown at least once; a later success is
--                   reported as SUCCEEDED_RECONCILED.

-- +goose Up
ALTER TABLE tms_writes
    ADD COLUMN tenant_fp      text NOT NULL DEFAULT '',
    ADD COLUMN ndr_id         text NOT NULL DEFAULT '',
    ADD COLUMN key_generation integer NOT NULL DEFAULT 0,
    ADD COLUMN claim_token    text,
    ADD COLUMN claimed_until  timestamptz,
    ADD COLUMN baseline_json  jsonb,
    ADD COLUMN ambiguous_seen boolean NOT NULL DEFAULT false;

CREATE INDEX tms_writes_tenant_awb_idx ON tms_writes (tenant_id, awb, created_at);

-- +goose Down
DROP INDEX IF EXISTS tms_writes_tenant_awb_idx;
ALTER TABLE tms_writes
    DROP COLUMN IF EXISTS ambiguous_seen,
    DROP COLUMN IF EXISTS baseline_json,
    DROP COLUMN IF EXISTS claimed_until,
    DROP COLUMN IF EXISTS claim_token,
    DROP COLUMN IF EXISTS key_generation,
    DROP COLUMN IF EXISTS ndr_id,
    DROP COLUMN IF EXISTS tenant_fp;
