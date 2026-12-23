-- 0009_delivery_results: what became of a booked re-attempt
-- (internal/outcomes). One row per booking that was looked up at least once.
--
--   result      delivered | failed (another failed attempt) | returned;
--               NULL while the TMS reports nothing yet.
--   result_at   when the TMS says it happened.

-- +goose Up
CREATE TABLE delivery_results (
    write_id    uuid PRIMARY KEY REFERENCES tms_writes(id) ON DELETE CASCADE,
    result      text CHECK (result IN ('delivered', 'failed', 'returned')),
    result_at   timestamptz,
    checks      integer NOT NULL DEFAULT 1,
    checked_at  timestamptz NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS delivery_results;
