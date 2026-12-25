-- 0010_telegram_start: which /start message made the link
-- (internal/telegram).
--
--   start_msg  Telegram's message id of that /start; ids only grow within a
--              chat. After a restart Telegram may deliver the same /start
--              again: it must not reset last_seq, or the customer gets the
--              open question twice. 0 = linked before this migration.

-- +goose Up
ALTER TABLE telegram_links ADD COLUMN start_msg bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE telegram_links DROP COLUMN IF EXISTS start_msg;
