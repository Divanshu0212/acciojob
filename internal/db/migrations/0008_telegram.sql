-- 0008_telegram: which Telegram chat follows which conversation
-- (internal/telegram). One conversation per chat and one chat per
-- conversation: opening a newer link replaces the older one.
--
--   last_seq   messages.seq up to which outbound messages were delivered, so
--              a restart sends each message once and skips nothing.
--   dead       the customer blocked the bot: nothing more is tried.

-- +goose Up
CREATE TABLE telegram_links (
    chat_id         bigint PRIMARY KEY,
    conversation_id uuid NOT NULL UNIQUE REFERENCES conversations(id) ON DELETE CASCADE,
    last_seq        bigint NOT NULL DEFAULT 0,
    dead            boolean NOT NULL DEFAULT false,
    linked_at       timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS telegram_links;
