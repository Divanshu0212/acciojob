-- 0001_init: core schema (docs/PLANNING.md §9).
--
-- Conventions for every migration:
--   * ids: uuid DEFAULT gen_random_uuid() for entities; bigint identity for
--     append-only logs where insertion order matters (rows written in one
--     transaction share now(), so order by id, not by timestamp).
--   * timestamps: timestamptz. Application code passes clock.Now(); the
--     DEFAULT now() is only a fallback.
--   * enums: text + CHECK for values WE own (state, owner, action...).
--     Values that come from the TMS (reason_code, preferred_language,
--     payment_mode) are NOT constrained: an unexpected value must never
--     break ingestion. The playbook layer decides what is supported.
--   * River manages its own tables (rivermigrate); they are not here.

-- +goose Up

CREATE TABLE tenants (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    key_fp      text NOT NULL UNIQUE,          -- sha256(api_key)[:16] hex; safe to log
    key_enc     bytea NOT NULL,                -- AES-256-GCM(api_key) keyed from APP_SECRET
    label       text,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ndr_events (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    ndr_id              text NOT NULL,
    awb                 text NOT NULL,
    brand               text NOT NULL,
    reason_code         text NOT NULL,
    courier_remark      text,
    attempt_no          integer NOT NULL DEFAULT 1,
    attempted_at        timestamptz,
    payment_mode        text,
    cod_amount          bigint NOT NULL DEFAULT 0,   -- whole rupees, as the TMS sends it
    customer_name       text,
    phone               text,
    preferred_language  text,
    city                text,
    pincode             text,
    address_json        jsonb NOT NULL DEFAULT '{}'::jsonb,
    items_json          jsonb NOT NULL DEFAULT '[]'::jsonb,
    tms_status          text,                        -- open | closed as last seen
    priority_score      double precision,
    ghost_score         double precision,
    source              text NOT NULL CHECK (source IN ('poll', 'webhook', 'eval', 'manual')),
    raw_json            jsonb NOT NULL DEFAULT '{}'::jsonb,
    received_at         timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT ndr_events_tenant_ndr_uniq UNIQUE (tenant_id, ndr_id)
);
CREATE INDEX ndr_events_tenant_awb_idx ON ndr_events (tenant_id, awb);
CREATE INDEX ndr_events_pincode_idx ON ndr_events (pincode);
CREATE INDEX ndr_events_priority_idx ON ndr_events (priority_score DESC NULLS LAST);

CREATE TABLE conversations (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    ndr_event_id    uuid NOT NULL REFERENCES ndr_events(id) ON DELETE CASCADE,
    awb             text NOT NULL,
    brand           text NOT NULL,
    reason_code     text NOT NULL,
    channel         text NOT NULL DEFAULT 'webchat'
                    CHECK (channel IN ('eval', 'webchat', 'voice', 'telegram', 'whatsapp')),
    language        text NOT NULL DEFAULT 'en'
                    CHECK (language IN ('en', 'hinglish', 'hi', 'ta', 'tanglish')),
    script          text NOT NULL DEFAULT 'latin'
                    CHECK (script IN ('latin', 'devanagari', 'tamil')),
    state           text NOT NULL DEFAULT 'OPENED'
                    CHECK (state IN ('OPENED', 'COLLECTING', 'CONFIRMING', 'WRITING', 'PENDING_TMS',
                                     'RESOLVED', 'REMINDED', 'HANDED_TO_OPS', 'HUMAN',
                                     'CLOSED_ABUSE', 'OPTED_OUT', 'CLOSED')),
    owner           text NOT NULL DEFAULT 'agent' CHECK (owner IN ('agent', 'human')),
    assigned_to     text,
    outcome_json    jsonb,
    slots_json      jsonb NOT NULL DEFAULT '{}'::jsonb,  -- collected-so-far slots
    revision        integer NOT NULL DEFAULT 0,
    amendments      integer NOT NULL DEFAULT 0,
    clarifications  integer NOT NULL DEFAULT 0,
    opened_at       timestamptz NOT NULL DEFAULT now(),
    first_reply_at  timestamptz,
    last_inbound_at timestamptz,
    resolved_at     timestamptz,
    closed_reason   text,
    flags           text[] NOT NULL DEFAULT '{}',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX conversations_state_idx ON conversations (state, updated_at DESC);
CREATE INDEX conversations_brand_idx ON conversations (brand, updated_at DESC);
CREATE INDEX conversations_reason_idx ON conversations (reason_code, updated_at DESC);
CREATE INDEX conversations_language_idx ON conversations (language, updated_at DESC);
CREATE INDEX conversations_updated_idx ON conversations (updated_at DESC);
CREATE INDEX conversations_awb_idx ON conversations (awb);
CREATE INDEX conversations_tenant_awb_idx ON conversations (tenant_id, awb);
CREATE INDEX conversations_ndr_event_idx ON conversations (ndr_event_id);
CREATE INDEX conversations_flags_idx ON conversations USING gin (flags);

CREATE TABLE messages (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    seq             bigint GENERATED ALWAYS AS IDENTITY UNIQUE,  -- stable transcript order
    conversation_id uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    direction       text NOT NULL CHECK (direction IN ('in', 'out')),
    channel         text NOT NULL,
    sender          text NOT NULL CHECK (sender IN ('agent', 'customer', 'system') OR sender LIKE 'ops:%'),
    text            text NOT NULL,
    masked_text     text,
    template_id     text,
    language        text,
    client_msg_id   text,                -- channel message id / Idempotency-Key for dedupe
    in_reply_to     uuid REFERENCES messages(id) ON DELETE SET NULL,  -- replay returns stored replies
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX messages_client_msg_uniq ON messages (conversation_id, client_msg_id)
    WHERE client_msg_id IS NOT NULL;
CREATE INDEX messages_conversation_idx ON messages (conversation_id, seq);
CREATE INDEX messages_in_reply_to_idx ON messages (in_reply_to) WHERE in_reply_to IS NOT NULL;

CREATE TABLE nlu_results (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    message_id  uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    source      text NOT NULL CHECK (source IN ('rules', 'llm')),
    result_json jsonb NOT NULL,
    confidence  real,
    latency_ms  integer,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX nlu_results_message_idx ON nlu_results (message_id);

CREATE TABLE tms_writes (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    conversation_id  uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    awb              text NOT NULL,
    idempotency_key  text NOT NULL,
    action           text NOT NULL CHECK (action IN ('reattempt', 'address_update', 'prepaid', 'rto', 'opt_out')),
    payload_json     jsonb NOT NULL,
    note_tag         text,                 -- "ndr-agent:<id>" for read-back matching
    revision         integer NOT NULL DEFAULT 0,
    status           text NOT NULL DEFAULT 'PENDING'
                     CHECK (status IN ('PENDING', 'SENT', 'SUCCEEDED', 'SUCCEEDED_RECONCILED', 'AMBIGUOUS',
                                       'PENDING_RECONCILE', 'FAILED', 'REJECTED')),
    attempts         integer NOT NULL DEFAULT 0,
    last_error       text,
    response_json    jsonb,
    created_by       text NOT NULL DEFAULT 'agent',   -- agent | ops:<user>
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT tms_writes_idempotency_key_uniq UNIQUE (idempotency_key)
);
CREATE INDEX tms_writes_conversation_idx ON tms_writes (conversation_id, created_at);
CREATE INDEX tms_writes_open_idx ON tms_writes (status, updated_at)
    WHERE status IN ('PENDING', 'SENT', 'AMBIGUOUS', 'PENDING_RECONCILE');

CREATE TABLE tms_calls (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id        uuid REFERENCES tenants(id) ON DELETE SET NULL,
    key_fp           text NOT NULL,
    method           text NOT NULL,
    path             text NOT NULL,
    lane             text NOT NULL CHECK (lane IN ('P0', 'P1', 'P2')),
    status           integer,              -- HTTP status; NULL on transport error
    error            text,
    latency_ms       integer NOT NULL,
    attempt          integer NOT NULL DEFAULT 1,
    idempotency_key  text,
    at               timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tms_calls_at_idx ON tms_calls (at DESC);
CREATE INDEX tms_calls_key_at_idx ON tms_calls (key_fp, at DESC);
CREATE INDEX tms_calls_idem_idx ON tms_calls (idempotency_key) WHERE idempotency_key IS NOT NULL;

CREATE TABLE timeline_events (
    id                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    conversation_id      uuid REFERENCES conversations(id) ON DELETE CASCADE,  -- NULL for pre-conversation events
    awb                  text NOT NULL,
    at                   timestamptz NOT NULL DEFAULT now(),
    actor                text NOT NULL CHECK (actor IN ('agent', 'customer', 'system', 'tms') OR actor LIKE 'ops:%'),
    type                 text NOT NULL,
    masked_payload_json  jsonb NOT NULL DEFAULT '{}'::jsonb,
    correlation_id       text
);
CREATE INDEX timeline_conversation_idx ON timeline_events (conversation_id, at, id);
CREATE INDEX timeline_awb_idx ON timeline_events (awb, at);
CREATE INDEX timeline_type_at_idx ON timeline_events (type, at);

CREATE TABLE suppression_list (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   uuid REFERENCES tenants(id) ON DELETE CASCADE,
    phone_hash  text NOT NULL,
    awb         text,                      -- NULL = all shipments for this phone
    reason      text NOT NULL,
    at          timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT suppression_uniq UNIQUE NULLS NOT DISTINCT (tenant_id, phone_hash, awb)
);
CREATE INDEX suppression_phone_idx ON suppression_list (phone_hash);
CREATE INDEX suppression_awb_idx ON suppression_list (awb) WHERE awb IS NOT NULL;

CREATE TABLE brand_configs (
    brand        text PRIMARY KEY,
    version      integer NOT NULL DEFAULT 1,
    config_json  jsonb NOT NULL,
    updated_by   text NOT NULL DEFAULT 'system',
    updated_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE llm_calls (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    conversation_id     uuid REFERENCES conversations(id) ON DELETE SET NULL,
    message_id          uuid REFERENCES messages(id) ON DELETE SET NULL,
    provider            text NOT NULL,
    model               text NOT NULL,
    purpose             text NOT NULL DEFAULT 'extract',   -- extract | phrase | judge | simulate
    input_tokens        integer NOT NULL DEFAULT 0,
    cached_tokens       integer NOT NULL DEFAULT 0,
    output_tokens       integer NOT NULL DEFAULT 0,
    cost_inr            numeric(12, 4) NOT NULL DEFAULT 0,
    latency_ms          integer,
    masked_prompt_hash  text,
    error               text,
    at                  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX llm_calls_conversation_idx ON llm_calls (conversation_id);
CREATE INDEX llm_calls_at_idx ON llm_calls (at DESC);

CREATE TABLE audit_log (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor         text NOT NULL,           -- PLANNING.md calls this "user" (a reserved word in Postgres)
    action        text NOT NULL,
    target        text,
    payload_json  jsonb NOT NULL DEFAULT '{}'::jsonb,
    at            timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_at_idx ON audit_log (at DESC);
CREATE INDEX audit_log_target_idx ON audit_log (target);

CREATE TABLE pincode_cache (
    pincode      text PRIMARY KEY,
    valid        boolean NOT NULL,
    serviceable  boolean NOT NULL,
    checked_at   timestamptz NOT NULL DEFAULT now()
);

-- Runtime switches (kill switch, chaos, autonomy overrides) that must
-- survive restarts. Not in §9; added so ops/settings work needs no migration.
CREATE TABLE app_settings (
    key         text PRIMARY KEY,
    value_json  jsonb NOT NULL,
    updated_by  text NOT NULL DEFAULT 'system',
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- Resumable NDR paginator cursor (§5.1): one row per (key, status filter).
CREATE TABLE ingest_cursors (
    key_fp      text NOT NULL,
    status      text NOT NULL,
    last_page   integer NOT NULL DEFAULT 0,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (key_fp, status)
);

-- +goose Down
DROP TABLE IF EXISTS ingest_cursors;
DROP TABLE IF EXISTS app_settings;
DROP TABLE IF EXISTS pincode_cache;
DROP TABLE IF EXISTS audit_log;
DROP TABLE IF EXISTS llm_calls;
DROP TABLE IF EXISTS brand_configs;
DROP TABLE IF EXISTS suppression_list;
DROP TABLE IF EXISTS timeline_events;
DROP TABLE IF EXISTS tms_calls;
DROP TABLE IF EXISTS tms_writes;
DROP TABLE IF EXISTS nlu_results;
DROP TABLE IF EXISTS messages;
DROP TABLE IF EXISTS conversations;
DROP TABLE IF EXISTS ndr_events;
DROP TABLE IF EXISTS tenants;
