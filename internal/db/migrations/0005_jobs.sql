-- 0005_jobs: columns the NDR ingestor and the ₹-at-risk priority queue need
-- (internal/ingest, internal/store/priority.go, docs/PLANNING.md §5.1, §7.3, §7.5).
--
-- ndr_events
--   ghost_signals    why ghost_score is non-zero (night_attempt, remark_mismatch)
--   contactable_at   when the first contact may go out: ingest time if it was
--                    inside CONTACT_WINDOW, else the next window opening
--                    (08:00 IST). The SLA clock starts here.
--   contact_skipped  why no conversation will be started automatically
--                    (closed_in_tms, opted_out, not_found, start_failed);
--                    NULL = still eligible
--   start_attempts   failed automatic starts (bounded, then start_failed)
--
-- River's own tables (river_job, river_leader, ...) are created by
-- rivermigrate at startup (internal/jobs), not here.

-- +goose Up
ALTER TABLE ndr_events
    ADD COLUMN ghost_signals   text[] NOT NULL DEFAULT '{}',
    ADD COLUMN contactable_at  timestamptz,
    ADD COLUMN contact_skipped text,
    ADD COLUMN start_attempts  integer NOT NULL DEFAULT 0;

CREATE INDEX ndr_events_queue_idx ON ndr_events (tenant_id, priority_score DESC NULLS LAST, received_at)
    WHERE contact_skipped IS NULL;

-- +goose Down
DROP INDEX IF EXISTS ndr_events_queue_idx;
ALTER TABLE ndr_events
    DROP COLUMN IF EXISTS start_attempts,
    DROP COLUMN IF EXISTS contact_skipped,
    DROP COLUMN IF EXISTS contactable_at,
    DROP COLUMN IF EXISTS ghost_signals;
