-- 0003_engine: columns the conversation engine, channel gateway and eval
-- hooks need (internal/agent/engine, internal/channels, internal/httpapi/eval.go).
--
-- conversations
--   expected            the field the agent last asked for (nlu.Expected)
--   preferred_language  language on the NDR record (NULL = unknown)
--   language_locked     the customer has written in a language we follow
--   baseline_json       shipment read taken at start (ledger read-back baseline)
--   reminder_at /       DB-driven timers: the sweep (and later the jobs
--   handoff_at          worker) fires them; NULL = nothing scheduled
--   reminder_sent_at    the one reminder went out (never twice)
--   handed_off_at       no-reply handoff happened
--   last_activity_at    last inbound or outbound message
--   QUEUED state        kill switch on at start: waiting for a human
-- messages
--   chips_json / card_json / sender_name   contract Message fields
--   status              sent | draft (autonomy draft_only) | received
-- api_idempotency       Idempotency-Key dedupe for eval start requests

-- +goose Up
ALTER TABLE conversations DROP CONSTRAINT IF EXISTS conversations_state_check;
ALTER TABLE conversations ADD CONSTRAINT conversations_state_check
    CHECK (state IN ('QUEUED', 'OPENED', 'COLLECTING', 'CONFIRMING', 'WRITING', 'PENDING_TMS',
                     'RESOLVED', 'REMINDED', 'HANDED_TO_OPS', 'HUMAN',
                     'CLOSED_ABUSE', 'OPTED_OUT', 'CLOSED'));

ALTER TABLE conversations
    ADD COLUMN expected           text NOT NULL DEFAULT 'none',
    ADD COLUMN preferred_language text,
    ADD COLUMN language_locked    boolean NOT NULL DEFAULT false,
    ADD COLUMN baseline_json      jsonb,
    ADD COLUMN reminder_at        timestamptz,
    ADD COLUMN reminder_sent_at   timestamptz,
    ADD COLUMN handoff_at         timestamptz,
    ADD COLUMN handed_off_at      timestamptz,
    ADD COLUMN last_activity_at   timestamptz NOT NULL DEFAULT now();

CREATE INDEX conversations_reminder_due_idx ON conversations (reminder_at) WHERE reminder_at IS NOT NULL;
CREATE INDEX conversations_handoff_due_idx ON conversations (handoff_at) WHERE handoff_at IS NOT NULL;
CREATE INDEX conversations_owner_idx ON conversations (owner, updated_at DESC);

ALTER TABLE messages
    ADD COLUMN chips_json  jsonb,
    ADD COLUMN card_json   jsonb,
    ADD COLUMN sender_name text,
    ADD COLUMN status      text NOT NULL DEFAULT 'sent' CHECK (status IN ('sent', 'draft', 'received'));

CREATE TABLE api_idempotency (
    scope            text NOT NULL,
    key              text NOT NULL,
    conversation_id  uuid REFERENCES conversations(id) ON DELETE CASCADE,
    response_json    jsonb,
    created_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, key)
);

-- +goose Down
DROP TABLE IF EXISTS api_idempotency;
ALTER TABLE messages
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS sender_name,
    DROP COLUMN IF EXISTS card_json,
    DROP COLUMN IF EXISTS chips_json;
DROP INDEX IF EXISTS conversations_owner_idx;
DROP INDEX IF EXISTS conversations_handoff_due_idx;
DROP INDEX IF EXISTS conversations_reminder_due_idx;
ALTER TABLE conversations
    DROP COLUMN IF EXISTS last_activity_at,
    DROP COLUMN IF EXISTS handed_off_at,
    DROP COLUMN IF EXISTS handoff_at,
    DROP COLUMN IF EXISTS reminder_sent_at,
    DROP COLUMN IF EXISTS reminder_at,
    DROP COLUMN IF EXISTS baseline_json,
    DROP COLUMN IF EXISTS language_locked,
    DROP COLUMN IF EXISTS preferred_language,
    DROP COLUMN IF EXISTS expected;
UPDATE conversations SET state = 'OPENED' WHERE state = 'QUEUED';
ALTER TABLE conversations DROP CONSTRAINT IF EXISTS conversations_state_check;
ALTER TABLE conversations ADD CONSTRAINT conversations_state_check
    CHECK (state IN ('OPENED', 'COLLECTING', 'CONFIRMING', 'WRITING', 'PENDING_TMS',
                     'RESOLVED', 'REMINDED', 'HANDED_TO_OPS', 'HUMAN',
                     'CLOSED_ABUSE', 'OPTED_OUT', 'CLOSED'));
