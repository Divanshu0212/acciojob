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
// One row of the live queue: a conversation, or (with `queue` set) an NDR nobody has contacted yet.
interface ConversationSummary {
  id: string;                // conversation id; the NDR event id while `queue` is set
  ndr_event_id: string;      // a conversation replaces the waiting row whose id this is
  view: "waiting" | "scheduled" | "in_progress" | "needs_human" | "done";   // every row is in exactly one
  awb: string; brand: string; reason_code: ReasonCode; courier_remark: string;
  language: Lang; state: ConvState; owner: Owner; outcome: Outcome | null;
  cod_amount: number; attempt_no: number; flags: Flag[];
  priority: number;          // ₹ at risk = cod_inr × rescue_odds × attempt_weight
  priority_factors?: { cod_inr: number; rescue_odds: number; attempt_weight: number };
  attempted_at: string; opened_at: string | null; last_message_at: string | null;
  last_message_preview: string | null; sla_due_at: string | null; resolved_at: string | null;
  chat_url: string;          // "" while `queue` is set
  telegram_url?: string;     // only with TELEGRAM_BOT_TOKEN: moves this chat to Telegram
  queue?: {                  // only on rows without a conversation (state QUEUED)
    contact_at: string;      // earliest first message: now, or the next opening of the contact window
    source: string; ghost_signals: string[]; language_known: boolean;
    starting: boolean;       // a start was requested and is pending
    start_failed: boolean;   // automatic starts gave up; a person can retry
  };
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
  rules: { intents: string[]; date?: string; slot?: string; address?: Record<string,string>; reasons: string[]; confident?: boolean };
  llm?: { provider: string; model: string; json: Record<string, unknown>; confidence: number; latency_ms: number; cost_inr: number };
  validation: { check: string; ok: boolean; detail?: string }[];
  decision: string;             // ASK | CONFIRM | WRITE | CLOSE | REDIRECT | REFUSE_PROMISE | HANDOFF
  template_id?: string;
  tms_calls: { method: string; path: string; status: number; attempt: number; idempotency_key?: string }[];
}

// "What happened?": one conversation explained by rules from stored facts, no LLM. No customer name,
// phone or address in any field, quotes included. Texts are plain English; times in them are IST.
interface Incident {
  conversation_id: string; awb: string; brand: string; generated_at: string;
  verdict: "ok" | "fixed" | "open" | "check" | "waiting";   // check: ask somebody first
  headline: string; summary: string;                         // what went wrong, is it fixed
  steps: {                                                   // oldest first
    kind: "asked" | "understood" | "read_back" | "answered" | "written" | "objected";
    at: string; who: string; title: string;
    value?: string; quote?: string; hidden?: string;         // hidden: why there is no quote
    note?: string; wrong: boolean;                           // departs from what the customer asked for
  }[];
  mismatch: { asked: string; unclear: boolean; confirmed: string; text: string } | null;  // yes to something else than asked
  cause: { code: string; trigger: string; title: string; evidence: { at: string | null; text: string }[]; also: string[] };
  others: {                                                  // blast radius: same cause AND same trigger, last 7 days
    state: "compared" | "not_needed" | "not_possible"; text: string;      // text: exactly what was compared and counted
    checked: number; count: number; open: number; items: Peer[];          // newest first, at most 20
    from: string; to: string; capped: boolean;                            // capped: more than 2,000 confirmations that week
    related_text: string; related_count: number; related: Peer[];         // same trigger, other cause
  };
  next: {
    action: "none" | "reschedule" | "ask" | "approve" | "wait" | "tms"; text: string;
    can_reschedule: boolean; valid_days: { date: string; slots: string[] }[];
    suggested_date?: string; suggested_slot?: string; engineering: string; message_id?: string;
  };
  tms: { state: "same" | "differs" | "moved_on" | "not_read" | "no_answer" | "not_needed"; read_at: string | null; text: string };
  share_text: string;                                        // plain text for an email to the brand
}
interface Peer { conversation_id: string; awb: string; brand: string; at: string; verdict: Incident["verdict"]; text: string }
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/api/ops/conversations?view=&state=&reason=&language=&brand=&flag=&outcome=&resolved_from=&q=&sort=&cursor=&limit=` | | `{items: ConversationSummary[], next_cursor: string \| null, total: number}`; `sort` = `priority` (default) \| `sla` \| `oldest` \| `recent` |
| GET | `/api/ops/queue?reason=&language=&brand=&q=` | | `QueueStatus`: rows per view for these filters, and what the NDR intake is doing |
| POST | `/api/ops/queue/{ndr_event_id}/start` | `{outside_window?}` | `ConversationSummary` of the new (or already open) conversation. 409 `closed_in_tms` \| `opted_out` \| `not_found` \| `start_failed` \| `not_waiting` \| `outside_contact_window`; 503 `tms_unavailable`; 404 `intake_off` |
| POST | `/api/ops/queue/start` | `{ids}` or `{n}` (1 to 50), `outside_window?` | 202 `{accepted: string[], starts_per_min}` (lead only); runs in the background, in order, within the start budget |
| GET | `/api/ops/conversations/{id}` | | `{conversation: ConversationSummary & {customer_name, phone_masked, address, address_on_order?, items}, messages: Message[], timeline: TimelineEvent[], writes: Write[], trace: TraceStep[]}`: our own data only, never waits for the TMS or an LLM |
| GET | `/api/ops/conversations/{id}/tms-timeline` | | `{entries: {at, event, detail}[], read_at: string \| null, stale: boolean}` (`stale`: the TMS did not answer, entries are from `read_at`; null = never read) |
| GET | `/api/ops/conversations/{id}/handoff` | | `{handoff: {summary, suggested_reply, source: "record" \| "llm"} \| null}`; three lines, null unless a person has or should take the conversation |
| GET | `/api/ops/conversations/{id}/incident?tms=` | | `Incident`. Without `tms` it answers from our own records and a TMS copy we already hold (`tms.state: "not_read"` when there is none); `tms=read` reads the shipment first and may change the cause. Audited as `incident.open` and `incident.tms_check` |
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
| GET | `/api/ops/settings` | | `{agent_enabled, killed_brands: string[], chaos: Chaos, eval_hooks: boolean, llm: {mode, provider, model, prices: {provider, model, input_inr, cached_input_inr, output_inr}[]}, reminder_delay_s, handoff_delay_s, rto_cost_inr, msg_cost_inr}` |
| POST | `/api/ops/settings/kill-switch` | `{brand?: string, enabled: boolean}` | settings (lead only) |
| POST | `/api/ops/settings/chaos` | `Chaos` | settings (lead only) |
| POST | `/api/ops/reconcile` | `{}` | `{settled, succeeded, failed, open: number}` (settle open TMS writes now: read back first, then the same key; `failed` ones went to the desk) |
| POST | `/api/ops/tick` | `{}` | `{fired: number}` (run due reminders/handoffs now; demo helper) |
| GET | `/api/ops/privacy/{conversation_id}` | | `{llm_calls: {at, masked_prompt, response_json}[], pii_canary: "pass" \| "fail"}` (lead only) |
| GET | `/api/ops/stream` | | SSE, see below |

```ts
// GET /api/ops/queue
interface QueueStatus {
  counts: { waiting: number; scheduled: number; in_progress: number; needs_human: number; done: number; not_contacted_cod_inr: number };
  starting: number;                       // requested starts still pending
  skipped: Record<string, number>;        // left the queue without a message: closed_in_tms, opted_out, not_found
  intake: { enabled: boolean; autostart: boolean; starts_per_min: number };
  window: { open: boolean; hours: string; opens_at: string } | null;   // contact hours (IST); null when intake is off
}

interface Kpis {
  contacted: number; replied: number; reply_rate: number; resolved: number;
  rescued: number; rescued_pct: number; rto_confirmed: number;
  median_ttr_s: number | null; p90_ttr_s: number | null;
  takeover_pct: number; optout_pct: number;
  cost_total_inr: number; llm_cost_inr: number;   // LLM part: tokens at paid list prices, before GST
  cost_per_rescue_inr: number | null; rto_cost_avoided_inr: number;
  llm_turn_share: number;          // share of customer turns that needed the LLM
  reattempt_success: number | null;   // delivered ÷ booked re-attempts with a known result; null = no result yet
  reattempt_results: number; reattempts_waiting: number;   // with / without a result
}
interface Breakdown { key: string; contacted: number; resolved: number; rescued: number; rescued_pct: number }
// GET /api/ops/metrics
{ kpis: Kpis, by_reason: Breakdown[], by_language: Breakdown[], by_brand: Breakdown[],
  funnel: { stage: "ndr" | "contacted" | "replied" | "confirmed" | "written"; count: number }[],
  ttr_histogram: { bucket_s: number; count: number }[] }

interface Chaos { enabled: boolean; p500: number; p_lost_response: number; p429: number; latency_ms: number }
// GET /api/ops/resilience
{ keys: { key_fp: string; tokens: number; burst: number; rpm: number; waiting: {p0: number; p1: number; p2: number}; paused_until: string | null; breaker: "closed" | "open" | "half-open" }[],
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
// finding: one sentence computed from the data. Rates are disputed ÷ replied: only a customer who wrote back can dispute.
{ ghost: { finding: string; by_hour: {hour: number; ndrs: number; replied: number; disputed: number}[]; by_pincode: {pincode: string; city: string; ndrs: number; night_share: number; replied: number; disputed: number}[] },
  address_hotspots: { pincode: string; city: string; address_ndrs: number; landmark_needed: number }[],
  recommendations: { title: string; detail: string; impact_inr?: number; shipments?: number }[] }   // impact = shipments × RTO_COST_INR

interface BrandConfig {
  brand: string; tone: "warm" | "crisp" | "formal"; languages: Lang[];
  allowed_actions: ("reattempt" | "address_update" | "prepaid" | "rto")[];
  autonomy: "auto" | "approve_writes" | "draft_only";
  reminder_delay_s: number; handoff_delay_s: number;   // 0 = use the default (settings)
  quiet_hours: { start: string; end: string };
  max_amendments: number; escalate_if_cod_above: number | null;
  ops_contact: string; forbidden_phrases: string[]; agent_enabled: boolean;
}
```

**Ops SSE** (`GET /api/ops/stream`, `text/event-stream`, heartbeat comment every 15s):

| event | data |
|---|---|
| `conversation.updated` | `ConversationSummary` |
| `queue.updated` | `{added: ConversationSummary[], starting: string[], stopped: {id, reason, removed}[]}`: NDRs that joined the queue, starts now pending, and starts that ended without a conversation (`removed`: the NDR left the queue) |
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
7. `Incident.cause.code`: exactly one per report. The trigger is part of the comparison with other conversations.

   | Code | When | Triggers |
   |---|---|---|
   | `none` | booked what the customer asked for and confirmed | |
   | `nothing_booked` | nobody confirmed anything | |
   | `waiting` | confirmed, not settled | `approval`, `no_answer` |
   | `not_written` | confirmed, but refused | the TMS or ledger code (`BAD_DATE`, `OPTED_OUT`, …), `refused_by_ledger` |
   | `tms_differs` | the TMS shows something else than we wrote | `other_day`, `missing`, `returned` |
   | `misread` | the customer objected, or somebody rebooked, and the first message can be read that way | `several_days`, `several_slots`, `day_as_limit` ("after Thursday"), `after_midnight` ("tomorrow" at 00:40) |
   | `changed_mind` | a later request that the first message does not explain | `day`, `slot`, `day_and_slot`, `to_return`, `to_delivery`, `address` |
   | `changed_by_ops` | a console user booked something the customer had not asked for in the chat | `ops:<user>` |
   | `day_unavailable` | the day asked for cannot be booked and the customer took our proposal | `sunday`, `beyond_window`, `before_today`, `slot_passed`, `only_slot` |
   | `lost_reply` | right booking, found by read-back after the TMS's answer was lost | `outcome_unknown`, `response_mismatch`, … |
   | `cannot_tell` | the stored data allows more than one explanation | the `misread` triggers when nobody objected, `disputed`, `llm_reading` |

8. Browser speech: `hi-IN` for Hindi, `ta-IN` for Tamil, `en-IN` for English, Hinglish and Tanglish.

## Eval hooks (fixed by the brief, only when `EVAL_HOOKS=true`)

| Method | Path | Body | Response |
|---|---|---|---|
| POST | `/api/eval/conversations` | `{awb, tms_api_key}` | `{conversation_id, messages: [{text}]}` |
| POST | `/api/eval/conversations/{id}/messages` | `{text}` | `{messages: [{text}]}` after all acting incl. TMS write-back |
| GET | `/api/eval/conversations/{id}` | | extra: `{state, outcome, messages, timeline, llm_cost_inr}` |
