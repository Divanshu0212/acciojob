# HTTP API contract (v1)

Shared contract between the Go backend (`internal/httpapi`) and the React app (`web/`). All JSON is UTF-8, `snake_case`, timestamps RFC 3339 UTC. Errors: `{"error": {"code": "STRING", "message": "human text"}}`.

## Shared types

```ts
type Lang = "en" | "hinglish" | "hi" | "ta" | "tanglish";
type ReasonCode = "CUSTOMER_NOT_REACHABLE" | "ADDRESS_ISSUE" | "FUTURE_DELIVERY_REQUESTED" | "CUSTOMER_REFUSED" | "COD_NOT_READY";
type ConvState = "QUEUED" | "OPENED" | "COLLECTING" | "CONFIRMING" | "WRITING" | "PENDING_TMS" | "RESOLVED"
               | "REMINDED" | "HANDED_TO_OPS" | "HUMAN" | "CLOSED_ABUSE" | "OPTED_OUT" | "CLOSED";
type Owner = "agent" | "human";
type Flag = "needs_human" | "tms_pending" | "ghost_attempt" | "opted_out" | "abuse" | "high_value" | "awaiting_approval";
type OutcomeAction = "reattempt" | "address_update" | "prepaid" | "rto" | "opt_out" | "none";

interface Outcome {
  action: OutcomeAction;
  date?: string;            // YYYY-MM-DD (reattempt)
  slot?: "morning" | "afternoon" | "evening";
  line1?: string; landmark?: string; city?: string; pincode?: string;
  payment_link?: string;
  status: "proposed" | "confirmed" | "written" | "pending_tms" | "rejected";
}

interface Chip { label: string; value: string }            // value is sent back as the message text
interface Card { type: "payment_link"; url: string; amount_inr: number }

interface Message {
  id: string;
  direction: "in" | "out";
  sender: "agent" | "customer" | "ops" | "system";
  sender_name?: string;      // ops user name when sender = ops
  text: string;
  language?: Lang;
  channel: "webchat" | "voice" | "eval" | "telegram";
  template_id?: string;
  chips?: Chip[];
  card?: Card;
  created_at: string;
}

interface TimelineEvent {
  id: number;
  at: string;
  actor: string;              // agent | customer | system | tms | ops:<user>
  type: string;               // ndr.received, message.out, tms.write.succeeded, ...
  payload: Record<string, unknown>;   // already PII-masked
  correlation_id?: string;
}
```

## Customer web chat

The console shows a chat link per conversation: `/c/{conversation_id}?t={token}` (token = HMAC of the id; prevents guessing).

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/api/chat/conversations/{id}?t=` | | `{conversation: {id, brand, item, cod_amount, language, state}, messages: Message[]}` |
| POST | `/api/chat/conversations/{id}/messages?t=` | `{text, client_msg_id}` | `{messages: Message[]}` (agent replies for this turn; empty if a human owns the chat) |
| GET | `/api/chat/conversations/{id}/stream?t=` | | SSE: `message` (Message), `state` ({state}), `call` ({call_id, language, greeting}) |
| POST | `/api/chat/conversations/{id}/call/{call_id}/turn?t=` | `{transcript, language}` | `{messages: Message[], speak: string, end: boolean}` |

## Ops console

Auth: `POST /api/ops/login {username, password}` sets an HttpOnly session cookie; `POST /api/ops/logout`; `GET /api/ops/me` → `{username, role: "ops" | "lead"}`. Users come from env `OPS_USERS="ritu:lead:pass,fatima:ops:pass"`. All other `/api/ops/*` routes return 401 without a session.

```ts
interface ConversationSummary {
  id: string; awb: string; brand: string; reason_code: ReasonCode; courier_remark: string;
  language: Lang; state: ConvState; owner: Owner; outcome: Outcome | null;
  cod_amount: number; attempt_no: number; priority: number; flags: Flag[];
  attempted_at: string; opened_at: string | null; last_message_at: string | null;
  last_message_preview: string | null; sla_due_at: string | null; resolved_at: string | null;
  chat_url: string;
}

interface Write {
  id: string; action: OutcomeAction; idempotency_key: string; status: string;
  attempts: number; last_error?: string; created_at: string; updated_at: string;
  payload: Record<string, unknown>;
  courier_note?: string;     // what the courier reads with a reattempt or rto write; omitted when empty
}

interface TraceStep {           // Decision Trace, one per customer turn
  message_id: string; at: string;
  masked_text: string;
  rules: { intents: string[]; date?: string; slot?: string; address?: Record<string,string>; reasons: string[] };
  llm?: { provider: string; model: string; json: Record<string, unknown>; confidence: number; latency_ms: number; cost_inr: number };
  validation: { check: string; ok: boolean; detail?: string }[];
  decision: string;             // ASK | CONFIRM | WRITE | CLOSE | REDIRECT | REFUSE_PROMISE | HANDOFF
  template_id?: string;
  tms_calls: { method: string; path: string; status: number; attempt: number; idempotency_key?: string }[];
}
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/api/ops/conversations?state=&reason=&language=&brand=&flag=&outcome=&q=&cursor=&limit=` | | `{items: ConversationSummary[], next_cursor: string \| null, total: number}` |
| GET | `/api/ops/conversations/{id}` | | `{conversation: ConversationSummary & {customer_name, phone_masked, address, items}, messages: Message[], timeline: TimelineEvent[], tms_timeline: {at, event, detail}[], writes: Write[], trace: TraceStep[], handoff: {summary, suggested_reply} \| null}` |
| POST | `/api/ops/conversations/{id}/takeover` | `{}` | `ConversationSummary` |
| POST | `/api/ops/conversations/{id}/handback` | `{}` | `ConversationSummary` |
| POST | `/api/ops/conversations/{id}/reply` | `{text}` | `Message` |
| POST | `/api/ops/conversations/{id}/actions/reattempt` | `{date, slot, override?}` (`override: true` only to re-attempt after an RTO we wrote; audited) | `{write: Write, conversation: ConversationSummary}` |
| POST | `/api/ops/conversations/{id}/actions/address` | `{line1, landmark, city, pincode}` | same |
| POST | `/api/ops/conversations/{id}/actions/prepaid` | `{}` | same |
| POST | `/api/ops/conversations/{id}/actions/rto` | `{reason}` | same |
| POST | `/api/ops/conversations/{id}/approve` | `{write_id}` | same (approve_writes autonomy mode) |
| POST | `/api/ops/conversations/{id}/call` | `{}` | `{call_id}` (starts a browser voice call to the customer chat) |
| GET | `/api/ops/metrics?from=&to=&brand=` | | see below |
| GET | `/api/ops/resilience` | | see below |
| GET | `/api/ops/insights` | | see below |
| GET | `/api/ops/brands` · `/api/ops/brands/{brand}` | | `BrandConfig[]` / `BrandConfig` |
| PUT | `/api/ops/brands/{brand}` | `BrandConfig` | `BrandConfig` (lead only) |
| GET | `/api/ops/settings` | | `{agent_enabled, killed_brands: string[], chaos: Chaos, eval_hooks: boolean, llm: {mode, provider, model}, reminder_delay_s, handoff_delay_s}` |
| POST | `/api/ops/settings/kill-switch` | `{brand?: string, enabled: boolean}` | settings (lead only) |
| POST | `/api/ops/settings/chaos` | `Chaos` | settings (lead only) |
| POST | `/api/ops/tick` | `{}` | `{fired: number}` (run due reminders/handoffs now; demo helper) |
| GET | `/api/ops/privacy/{conversation_id}` | | `{llm_calls: {at, masked_prompt, response_json}[], pii_canary: "pass" \| "fail"}` (lead only) |
| GET | `/api/ops/stream` | | SSE, see below |

```ts
interface Kpis {
  contacted: number; replied: number; reply_rate: number; resolved: number;
  rescued: number; rescued_pct: number; rto_confirmed: number;
  median_ttr_s: number | null; p90_ttr_s: number | null;
  takeover_pct: number; optout_pct: number;
  cost_total_inr: number; cost_per_rescue_inr: number | null; rto_cost_avoided_inr: number;
  llm_turn_share: number;          // share of customer turns that needed the LLM
}
interface Breakdown { key: string; contacted: number; resolved: number; rescued: number; rescued_pct: number }
// GET /api/ops/metrics
{ kpis: Kpis, by_reason: Breakdown[], by_language: Breakdown[], by_brand: Breakdown[],
  funnel: { stage: "ndr" | "contacted" | "replied" | "confirmed" | "written"; count: number }[],
  ttr_histogram: { bucket_s: number; count: number }[] }

interface Chaos { enabled: boolean; p500: number; p_lost_response: number; p429: number; latency_ms: number }
// GET /api/ops/resilience
{ keys: { key_fp: string; tokens: number; waiting: {p0: number; p1: number; p2: number}; paused_until: string | null; breaker: "closed" | "open" | "half-open" }[],
  calls: { total: number; by_status: Record<string, number>; retries: number },
  writes: { succeeded: number; reconciled: number; pending: number; rejected: number; duplicates_prevented: number },
  recent: { at: string; method: string; path: string; status: number; attempt: number; latency_ms: number }[],
  chaos: Chaos,
  // LLM key pool (extension). Keys appear only as 8-hex sha256 fingerprints.
  llm: { mode: "off" | "fallback" | "always"; chain: string[];   // e.g. ["gemini", "groq"]
         keys: { fp: string; provider: string; state: "ready" | "cooling" | "disabled" | "daily_exhausted";
                 cooldown_until: string | null; requests_1m: number; requests_24h: number;
                 rpm_limit: number; rpd_limit: number;          // 0 = unlimited
                 errors: number; last_error_code: string }[] } }  // "429" | "503" | "transport" | ""

// GET /api/ops/insights
{ ghost: { by_hour: {hour: number; ndrs: number; disputed: number}[]; by_pincode: {pincode: string; city: string; ndrs: number; night_share: number; disputed: number}[] },
  address_hotspots: { pincode: string; city: string; address_ndrs: number; landmark_needed: number }[],
  recommendations: { title: string; detail: string; impact_inr?: number }[] }

interface BrandConfig {
  brand: string; tone: "warm" | "crisp" | "formal"; languages: Lang[];
  allowed_actions: ("reattempt" | "address_update" | "prepaid" | "rto")[];
  autonomy: "auto" | "approve_writes" | "draft_only";
  reminder_delay_s: number; handoff_delay_s: number;
  quiet_hours: { start: string; end: string };
  max_amendments: number; escalate_if_cod_above: number | null;
  ops_contact: string; forbidden_phrases: string[]; agent_enabled: boolean;
}
```

**Ops SSE** (`GET /api/ops/stream`, `text/event-stream`, heartbeat comment every 15s):

| event | data |
|---|---|
| `conversation.updated` | `ConversationSummary` |
| `message.created` | `{conversation_id, message: Message}` |
| `timeline.appended` | `{conversation_id, event: TimelineEvent}` |
| `metrics.tick` | `Kpis` (every 10s) |
| `resilience.tick` | resilience payload (every 5s) |

## Resolved details (agreed with the frontend build)

1. `GET /api/ops/conversations`: `outcome=rescued` is an alias for `reattempt | address_update | prepaid`; `state=` accepts a comma-separated list.
2. `Write.status` includes `AWAITING_APPROVAL` for brands in `approve_writes` mode; the console's Approve button keys off it.
3. Chat `POST …/messages` returns only the agent's replies. The customer's own message is echoed over the chat SSE stream as `message` with `direction: "in"`; the client swaps it for its optimistic bubble (matching text) and dedupes by `id`.
4. Both SSE streams send `id:` lines; on reconnect the client passes `?last_event_id=` (and the browser sends `Last-Event-ID`). The server replays missed events from a short in-memory buffer when it can, else the client refetches.
5. `GET /api/ops/privacy/{id}`: `llm_calls[].raw_prompt` is optional (lead only); without it the page shows raw customer messages next to the masked prompt.
6. TMS timeline event names observed on the sandbox: `DELIVERY_FAILED`, `REATTEMPT_SCHEDULED`, `PAYMENT_LINK_SENT`, `RTO_CONFIRMED`. Address updates and opt-outs are checked from shipment state, not timeline events.
7. Browser speech: `hi-IN` for Hindi, `ta-IN` for Tamil, `en-IN` for English, Hinglish and Tanglish.

## Eval hooks (fixed by the brief, only when `EVAL_HOOKS=true`)

| Method | Path | Body | Response |
|---|---|---|---|
| POST | `/api/eval/conversations` | `{awb, tms_api_key}` | `{conversation_id, messages: [{text}]}` |
| POST | `/api/eval/conversations/{id}/messages` | `{text}` | `{messages: [{text}]}` after all acting incl. TMS write-back |
| GET | `/api/eval/conversations/{id}` | | extra: `{state, outcome, messages, timeline}` |
