-- 0007_courier_note: the instruction the courier reads next to a
-- re-attempt or a return (internal/ridernote).
--
--   courier_note  the text after "<note_tag> | " in the reattempt note / RTO
--                 reason. Written once with the intent and never updated, so
--                 a retry and the reconciler send exactly the same note.
--                 It is not part of the idempotency key. '' = tag only (rows
--                 from before this migration and the other actions).

-- +goose Up
ALTER TABLE tms_writes ADD COLUMN courier_note text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE tms_writes DROP COLUMN IF EXISTS courier_note;
