# Architecture

One Go binary (`cmd/server`) serves the HTTP API, the embedded React SPA and the River job workers, backed by one Postgres. Design rationale: [docs/adr/](docs/adr/). Full design notes: [PLANNING.md](docs/PLANNING.md). HTTP contract: [api-contract.md](docs/api-contract.md).

**Contents:** [Diagram](#components) · [One customer turn](#one-customer-turn) · [Data model](#data-model) · [Trade-offs](#trade-offs) · [Exactly-once writes](#how-exactly-once-works) · [Safety](#how-safety-works) · [LLM rules and cost](#llm-fallback-rules-and-cost) · [Reply language](#reply-language) · [Packages](#package-map) · [Live updates](#sse-events) · [Limits](#limits-stated-not-hidden)

## Components

```mermaid
flowchart LR
    subgraph TMS["Dellivery TMS (sandbox)"]
        T1[NDR feed /v1/ndr]
        T2[Shipments + writes]
        T3[Pincodes]
        T4[Webhook ndr.created]
    end

    subgraph APP["ndr-rescue (single Go binary)"]
        HOOK[Eval hooks /api/eval/*<br/>EVAL_HOOKS=true]
        CHAT[Chat API + voice turns<br/>/api/chat/*]
        OPS[Ops API + SSE<br/>/api/ops/*]
        WH[Webhook /webhooks/tms]
        ING[ingest<br/>poller, scoring, dispatch]
        ENG[agent/engine<br/>turn pipeline, playbooks, timers]
        NLU[agent/nlu + datewin<br/>rules, IST dates]
        LLM[llm<br/>guarded fallback]
        TPL[agent/templates<br/>en, hinglish, hi, ta, tanglish]
        SAFE[safety<br/>PII vault, promise guard,<br/>injection, suppression]
        GW[channels.Gateway<br/>last gate before a customer]
        WB[writeback ledger<br/>verify, read-back, reconcile]
        TC[tms client<br/>lanes, limiter, retry, breaker]
        CH[chaos transport]
        JOBS[jobs on River<br/>reminder, handoff, reconcile,<br/>sweep, poll, dispatch]
    end

    DB[(Postgres<br/>state, ledger, timeline,<br/>river_job)]
    PROV[[Anthropic / Gemini / Groq<br/>masked text only]]
    UI[React SPA<br/>customer chat + ops console]

    T4 --> WH --> ING
    ING --> ENG
    HOOK --> ENG
    CHAT --> ENG
    OPS --> ENG
    ENG --> NLU
    ENG --> LLM --> PROV
    ENG --> TPL
    ENG --> SAFE
    ENG --> GW --> UI
    ENG --> WB --> TC --> CH --> T2
    TC --> T1
    TC --> T3
    JOBS --> ENG
    JOBS --> WB
    JOBS --> ING
    APP <--> DB
    OPS -. SSE .-> UI
```

## One customer turn

The same `engine.HandleTurn` serves the eval hook, web chat and voice call.

```mermaid
sequenceDiagram
    participant C as Customer / grader
    participant H as HTTP (eval / chat)
    participant E as Engine
    participant N as NLU + datewin
    participant L as LLM (fallback)
    participant W as Write ledger
    participant T as TMS
    participant G as Gateway

    C->>H: text (+ optional Idempotency-Key)
    H->>H: replay stored response if key seen
    H->>E: HandleTurn
    E->>E: pg_advisory_lock(conversation), dedupe client_msg_id
    E->>E: pre-intercepts: human-owned, opted out, closed, kill switch, STOP, abuse
    E->>N: language/script, intents, date, slot, yes/no, address, pincode
    alt rules not confident and LLM_MODE allows
        E->>L: masked text + state → JSON (confidence)
        L-->>E: used only if ≥ 0.7 and no date/slot conflict
    end
    E->>N: validate: IST window, Sunday, passed slot
    E->>T: GET /v1/pincodes/{p} (cached) for address turns
    alt customer said yes to a confirm-back
        E->>W: Execute(intent)
        W->>W: guards, INSERT tms_writes (key = hash of payload)
        W->>T: POST with Idempotency-Key
        alt timeout / 5xx / lost / response mismatch
            W->>T: GET /v1/shipments/{awb} (read-back)
            W->>T: resend same key only if our write is absent
        end
        W-->>E: SUCCEEDED / RECONCILED / PENDING_RECONCILE / REJECTED
    end
    E->>G: template reply (lang + tone)
    G->>G: re-check ownership, suppression, kill switch, promise guard
    G-->>H: stored message
    E->>E: timeline events + Decision Trace, SSE publish
    H-->>C: messages (after the write is settled)
```

## Reply language

Templates and LLM replies use one language per conversation (`conversations.language`): English, Hinglish, Hindi, Tamil or Tanglish. It starts as the order's `preferred_language` (English if none) and changes only when the customer writes.

- **Script first.** Devanagari means Hindi, Tamil letters mean Tamil. For Latin letters, `nlu.Detect` weighs marker words from `internal/agent/nlu/lexicons/*.yaml`. Loanwords ("evening", "online payment") are counted apart, because Tamil and Hindi speakers use them too. Names and places ("Anna Nagar", "Panna Lal") never decide alone.
- **Hinglish and Tanglish are never swapped on a guess.** As much evidence of one as of the other means "unknown", and the conversation keeps its language. After the customer has written one of them, only a clear majority of the other changes it.
- **What does not change it:** "ok", "yes", "STOP", numbers, emoji, and, once the customer has written, addresses and messages made only of loanwords. The LLM's reading of the language is held to the same rules.
- Rules: `followable` and `keepLanguage` in `engine/slots.go`, `followLLMLanguage` in `engine/llm.go`. Tests: `engine/tanglish_test.go`, `nlu/language_test.go`.
- Limits: the chat page's own buttons and labels stay English for Tanglish, and browser speech uses `en-IN`. A Tanglish message whose words are all unknown to the lexicon keeps the current language.

## Package map

| Package | One line |
|---|---|
| `cmd/server` | Wires everything; `server healthcheck` for the distroless image |
| `cmd/eval` | End-to-end eval CLI against a running server and the real sandbox |
| `cmd/persona`, `cmd/rekey` | Persona and red-team runner; `APP_SECRET` rotation |
| `cmd/tmsfake` | The fake TMS as a server, for the browser smoke test |
| `cmd/probe` | Re-runs the sandbox probes and writes redacted fixtures |
| `internal/config` | Env → validated `Config`; fails fast at startup |
| `internal/clock` | `Clock` interface, real and fake, IST helpers |
| `internal/logging` | JSON `slog` behind a PII-masking handler |
| `internal/db` | pgx pool, embedded goose migrations applied at startup |
| `internal/store` | All SQL: conversations, messages, ledger, calls, timeline, metrics, audit, advisory locks |
| `internal/tms` | Typed TMS client: per-key priority lanes (P0 turn, P1 write/reconcile, P2 poll), token bucket, retries, breaker, paginator, pincode cache |
| `internal/tms/tmsfake` | In-process TMS reproducing sandbox semantics plus fault injection |
| `internal/chaos` | Runtime fault-injecting `RoundTripper` behind the live TMS client |
| `internal/writeback` | Exactly-once write ledger, guards, response verification, reconciliation |
| `internal/agent/nlu` | Rules NLU in 4 languages plus Tanglish (best effort: spellings vary): tokenizer, lexicons, SMS-spelling normalization, negation, dates, slots, address, pincode |
| `internal/agent/datewin` | Relative date → IST date; re-attempt window, Sunday and passed-slot checks with suggestions |
| `internal/agent/templates` | Approved replies in en / hinglish / hi / ta / tanglish, three tones, locale formatting |
| `internal/agent/engine` | Conversation engine: turn pipeline, per-reason playbooks, confirm-back, writes, takeover, approvals, timers, Decision Trace |
| `internal/llm` | Provider interface (Anthropic SDK, Gemini, Groq), guard, prompts, schema, pricing, call recorder |
| `internal/safety` | PII vault and log masker, promise guard, injection detector, opt-out hashing and send gate |
| `internal/telegram` | Optional: carries a conversation over a Telegram bot, through the same engine and gateway |
| `internal/channels` | Send gateway (the only path to a customer) and the in-process event broker |
| `internal/brands` | Per-brand policy (tone, actions, autonomy, timers, quiet hours), 10 pilot brands seeded |
| `internal/tenants` | TMS API keys encrypted at rest (AES-256-GCM), fingerprint lookup |
| `internal/ingest` | NDR poller + webhook upsert, ₹-at-risk priority, ghost score, contact-window dispatch |
| `internal/jobs` | River workers and periodic jobs |
| `internal/metrics` | KPIs, funnel, TTR histogram, cost meter in rupees (LLM + messages), Resilience payload |
| `internal/outcomes` | After the booked day, reads whether a re-attempt was delivered, failed again or was returned |
| `internal/incident` | "What happened?" report: one cause per conversation by rules from stored facts, and the same classifier over the other bookings of the last 7 days |
| `internal/insights` | Ghost-attempt radar, address hotspots, recommendation cards |
| `internal/httpapi` | chi router, eval hooks, chat, ops, auth, SSE, webhook, SPA serving |
| `internal/evalrun` | Harness behind `cmd/eval`: datasets, hooks client, TMS-state checks, reports |
| `internal/persona` | Simulated customers and attackers that check the agent end to end (`cmd/persona`) |
| `internal/rekey` | Moves stored TMS keys and opt-outs to a new `APP_SECRET` (`cmd/rekey`) |
| `internal/testutil` | Throwaway migrated Postgres per test (testcontainers) |

## Data model

Migrations: `internal/db/migrations/*.sql` (goose, embedded).

| Table | Holds |
|---|---|
| `tenants` | One row per TMS key: fingerprint + AES-GCM ciphertext |
| `ndr_events` | NDRs (poll / webhook / eval), priority and ghost scores, raw JSON |
| `ingest_cursors` | Resumable paginator position per key |
| `conversations` | State machine, owner, language, outcome, slots, revision, amendments, flags, timers (`reminder_at`, `handoff_at`), SLA |
| `messages` | In/out text, `masked_text`, template id, chips/card, `client_msg_id` (unique per conversation), draft status |
| `api_idempotency` | Stored eval/chat responses for `Idempotency-Key` replays |
| `nlu_results` | Rules/LLM readings per message |
| `tms_writes` | The ledger: unique idempotency key, payload, revision, status, attempts, send lease, response |
| `tms_calls` | Every TMS HTTP call: lane, status, latency, attempt, key, tenant |
| `timeline_events` | Append-only, masked payloads; includes `turn.trace` (Decision Trace) |
| `suppression_list` | Opt-outs by HMAC phone hash and/or AWB, always per tenant ([ADR 0008](docs/adr/0008-optout-scope.md)) |
| `brand_configs`, `app_settings` | Brand policy; kill switches, chaos settings, console overrides |
| `llm_calls` | Provider, model, tokens, cost in rupees at paid prices, latency, masked prompt |
| `audit_log` | Every human action in the console |
| `pincode_cache` | `{valid, serviceable}` per pincode |
| `river_job` etc. | River's own tables |

Write statuses: `PENDING → SENT → SUCCEEDED | SUCCEEDED_RECONCILED | AMBIGUOUS → PENDING_RECONCILE | REJECTED | FAILED`, plus `AWAITING_APPROVAL` shown to the console for `approve_writes` brands.

## Trade-offs

| We chose | Instead of | What we gain | What it costs us | When we would change it |
|---|---|---|---|---|
| One Go binary and one Postgres ([0001](docs/adr/0001-modular-monolith-go-postgres.md)) | Several services with Redis or Kafka | One thing to deploy and debug, and it runs on free plans | One replica: the rate limiter, the live-update buffer and the call registry are in memory | More than one server is needed. Then the limiter moves to a shared store |
| Rules and approved templates first, the LLM only when the rules are unsure ([0002](docs/adr/0002-rules-first-nlu-templates.md)) | An LLM that reads and writes every message | Same input, same result. Works with the LLM off, cannot promise money, costs almost nothing | New phrasings need a lexicon entry or the LLM. On unseen hard chats the rules alone got 88.3%, with the LLM 91.7% | Real chats show many messages the rules cannot read |
| Look at the shipment before sending a write again ([0003](docs/adr/0003-write-ledger-read-back.md)) | Trusting the TMS's idempotency key | No double booking, even when the TMS ignores the key or loses its answer | One more request after a lost answer, from a budget of 30 a minute | The TMS guarantees that a repeated key with the same body is safe |
| The customer confirms the exact day, slot or address before we write | Booking at the first message | Fewer wrong bookings, and proof of what the customer agreed to | One more message, about ₹0.14, and some customers never answer it | Not planned: a wrong booking costs a courier trip |
| Answer the test hook only after the write is settled, 25 s at most | Answering at once and writing later | The reply is true when the customer reads it | A slow TMS makes a slow reply. After 25 s we say "confirming with the courier system" and settle it in the background | Not planned |
| Job queue inside Postgres ([0006](docs/adr/0006-river-on-postgres.md)) | Redis or a message broker | Jobs and data are saved together, and there is no second system to run | It needs a direct database connection, and it keeps a free database awake while the server runs | Job volume grows far beyond the TMS limit |
| Web chat, browser voice and an optional Telegram bot ([0004](docs/adr/0004-web-chat-browser-voice.md)) | WhatsApp and a phone line | Works today, free, through the same engine and safety checks | Customers do not get a message on WhatsApp yet. Browser voice needs Chrome and an open chat page | WhatsApp approval is through. It is one more channel adapter |
| First message only between 08:00 and 21:00 ([0007](docs/adr/0007-quiet-hours-vs-sla.md)) | The 30-minute promise at any hour | Nobody is woken at 2 a.m. | 45% of the attempts are logged outside these hours, and those customers wait until 08:00 | The client decides otherwise. It is one setting |
| STOP covers every order of that phone within one client account ([0008](docs/adr/0008-optout-scope.md)) | Only the order being discussed | Closest to what the customer meant | They also miss messages about orders they may care about | The client wants it per order. It is one setting |
| Free hosting for the pilot | A paid server | ₹0 | The server sleeps after 15 quiet minutes, and the free database has 100 compute-hours a month ([deploy guide](docs/deploy.md)) | Before real customers use it |

## How exactly-once works

1. **No confirm, no write.** The engine calls the ledger only after the customer said yes to a confirm-back of this exact payload (the confirm hash is checked by the guard).
2. **Guards** (`writeback/guards.go`): opt-out, terminal state (no re-attempt after `RTO_CONFIRMED`, even though the TMS accepts it), brand-allowed actions, amendment limit (`max_amendments`, default 1, needs a higher revision; customer amendments only: an ops correction from the console is exempt but still needs a higher revision, and may re-attempt after our own RTO only with an explicit audited `override`), and one unresolved write per AWB.
3. **Intent first.** `INSERT … ON CONFLICT (idempotency_key)`. A replay of a settled intent returns the stored result without calling the TMS. A send lease stops two callers sending at once.
4. **Key** = `ndr-` + sha256(tenant_fp | awb | ndr_id | action | canonical payload | revision)[:32]. A changed mind is a new key; a retry is the same key.
5. **Tag.** `ndr-agent:<intent id>` goes in the re-attempt `note` and RTO `reason`, so the TMS timeline shows *our* write. After it comes a short instruction for the courier (`internal/ridernote`): `ndr-agent:<id> | Evening slot (shaam). Address updated (naya pata). Landmark "Durga mandir". Customer says nobody came last time, please call on arrival.` It states only what landed on the TMS or what the customer said, at most 140 characters, without names, phone numbers or house numbers. It is stored with the write (`tms_writes.courier_note`), so a retry sends the same text, and it is not part of the idempotency key.
6. **Verify** every 2xx against the intent (AWB, date/slot, address, payment mode, status). The sandbox returns the first cached body for a reused key, so a mismatch is treated as "not ours".
7. **Read back before resend.** Any timeout, reset, 5xx or mismatch → `GET /v1/shipments/{awb}`: tag found, or state equals the intent → `SUCCEEDED_RECONCILED`; provably absent → resend with the same key; a key poisoned by a stale cached answer is rotated to a derived key (bounded). The TMS client never auto-resends a write after an ambiguous outcome, and Go's transport-level silent POST retry is disabled.
8. **Deadline.** Still unknown at `TURN_DEADLINE` → `PENDING_RECONCILE`; the customer hears "confirming with the courier system". The reconcile job (every 30 s, lane P1) settles it and the engine sends the confirmation. After 24 h an unsettled write is `FAILED` and handed to ops.

Proof: `internal/writeback/property_test.go` (rapid, random fault schedules), `ledger_test.go` (`TestLostResponseKeyIgnoringTMSExactlyOnce`, `TestConcurrentExecuteSingleWrite`), `internal/chaos/chaos_test.go`, `internal/httpapi/eval_test.go` (`TestEvalHooksGoldActionsChaos`).

## How safety works

- **PII vault** (`safety/pii.go`): per conversation, seeded from the NDR (name and name tokens, phone variants, address line1) plus regex (Indian mobiles, email, UPI, Aadhaar-like, PAN, house/flat/plot/door numbers in 4 languages) and the shapes a customer types that are on no order (`safety/typed.go`): a numbered street or building ("221 MG Road") and an introduced name ("mera naam …", "my brother …"). Pincodes, cities, landmarks and an area named without a number stay. Every LLM prompt is masked; `llm.Guard` refuses to send a prompt that still contains a phone, email, UPI or ID pattern. Placeholders are restored in code. Logs go through `logging.MaskingHandler`. The DB keeps raw text for the console and TMS. Canary tests: `safety/safetytest`, `httpapi/eval_test.go` `TestPIICanaryLogs`.
- **Promise guard** (`safety/promiseguard.go`): multilingual lexicon (refund, discount, % off, cashback, free delivery, guarantee, exact times; Hindi, Hinglish, Tamil, Tanglish forms) plus brand `forbidden_phrases`. Templates are pre-approved; all free text (LLM steer-backs, ops replies) is scanned at the gateway and blocked on a hit. `NO_PROMISE_OFFER` is allow-listed by id because it refuses a discount.
- **STOP gateway**: a STOP-lexicon match (4 languages) writes `opt-out` through the ledger, inserts an AWB row (plus a phone-wide row in `OPTOUT_SCOPE=phone`; the eval channel is always per shipment) into `suppression_list` for that tenant, sends one acknowledgement, cancels timers. `channels.Gateway.Send` re-checks suppression (fail-closed), ownership (`FOR SHARE`, so a takeover and an agent send cannot interleave), closed state and the kill switch before every message, including reminders, voice and ops replies.
- **Injection** (`safety/injection.go`): "ignore previous instructions" style probes in English and Hinglish are flagged; customer text is data in the prompt, and the LLM never picks TMS actions.
- **Kill switch**: global and per brand. New NDRs queue for ops; in-flight turns and timers route to ops instead of replying.

## LLM fallback: rules and cost

- `LLM_MODE=off`: never called. `fallback` (default): only when the rules result is not confident (unknown intent, conflicting intents, several dates or slots, negated or conditional dates, partial answers). `always`: every turn, for A/B.
- Used only at confidence ≥ 0.7 with a known intent. A confident rules reading wins over the LLM. A rules/LLM date or slot conflict asks a clarifying question with chips; two failed clarifications hand off.
- Budget per turn: one call ≤ 6 s, skipped if less than 2 s would remain after keeping 8 s for TMS work. Max 4 concurrent calls; free tiers get a token bucket.
- Other uses: off-topic steer-back text (promise-guarded, templates on failure) and the 3-line handoff card + suggested reply.
- Prices: the providers' paid list prices (`internal/llm/pricing.go`) × `USD_INR` (₹92.9), also when a free key made the call, so the meter shows what production costs. **Gemini 3.1 Flash-Lite**, the cheaper of the two models we use: ₹23.23 in and ₹139.35 out per million tokens, about ₹0.064 per call. Groq `gpt-oss-120b`: ₹30.66 and ₹65.96, about ₹0.088 per call. A model without a listed price counts as ₹0 and logs a warning at start.
- Anthropic works too (`claude-haiku-5-5`: cached system prompt, structured output, low effort), but was not used or measured here.
- Every call is stored in `llm_calls` with tokens, cost in rupees and the masked prompt (Privacy page).

## SSE events

`GET /api/ops/stream` (console) and `GET /api/chat/conversations/{id}/stream?t=` (customer). Stored events carry `id: <boot>-<seq>`; the last 500 are kept in memory and replayed on reconnect via `Last-Event-ID` or `?last_event_id=`. Heartbeat comment every 15 s; `X-Accel-Buffering: no`; a subscriber that falls behind is disconnected so it reconnects and replays.

| Stream | Event | Data |
|---|---|---|
| ops | `conversation.updated` | `ConversationSummary` |
| ops | `message.created` | `{conversation_id, message}` |
| ops | `timeline.appended` | `{conversation_id, event}` (Decision Trace rows hidden) |
| ops | `metrics.tick` | `Kpis`, every 10 s, not stored |
| ops | `resilience.tick` | Resilience payload, every 5 s, not stored |
| chat | `message` | `Message` (customer echo has `direction: "in"`) |
| chat | `state` | `{state}` |
| chat | `call` | `{call_id, language, greeting}` (browser voice call rings) |

## Limits (stated, not hidden)

- Single replica: in-memory SSE ring, call registry and per-key limiter.
- The TMS budget is 24 req/min per key (80% of 30); a turn costs 1–3 calls.
- Channels are web chat, browser voice and an optional Telegram bot. No WhatsApp adapter and no real telephony (see [discovery.md](docs/discovery.md) scope).
- Re-attempt success is read from the TMS after the booked day, but the sandbox never delivers anything, so it shows "no result yet" there. The event name `DELIVERED` is our assumption about the real TMS (`tms.EventDelivered`).
