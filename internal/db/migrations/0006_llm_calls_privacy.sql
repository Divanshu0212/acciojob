-- 0004_llm_calls_privacy: llm_calls carries what the provider actually saw
-- (Privacy page "what the LLM saw", PII canary evidence) and what it said
-- (Decision Trace / cost meter). Written by store.LLMCallSink (llm.CallSink).
--
--   kind           extract | reply | summary (llm.Kind); purpose keeps the
--                  0001 vocabulary (extract | phrase | summary)
--   masked_prompt  the dynamic user message exactly as sent (PII-masked)
--   response_json  the model output (masked; placeholders not restored)
--   sent           false when the call never left the process (PII refusal,
--                  local rate limit, disabled)

-- +goose Up
ALTER TABLE llm_calls
    ADD COLUMN kind          text,
    ADD COLUMN masked_prompt text,
    ADD COLUMN response_json jsonb,
    ADD COLUMN sent          boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE llm_calls
    DROP COLUMN IF EXISTS sent,
    DROP COLUMN IF EXISTS response_json,
    DROP COLUMN IF EXISTS masked_prompt,
    DROP COLUMN IF EXISTS kind;
