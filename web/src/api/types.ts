// Exact types from docs/api-contract.md (v1). Keep in sync with the Go backend.

export type Lang = "en" | "hinglish" | "hi" | "ta" | "tanglish";
export type ReasonCode =
  | "CUSTOMER_NOT_REACHABLE"
  | "ADDRESS_ISSUE"
  | "FUTURE_DELIVERY_REQUESTED"
  | "CUSTOMER_REFUSED"
  | "COD_NOT_READY";
export type ConvState =
  | "QUEUED"
  | "OPENED"
  | "COLLECTING"
  | "CONFIRMING"
  | "WRITING"
  | "PENDING_TMS"
  | "RESOLVED"
  | "REMINDED"
  | "HANDED_TO_OPS"
  | "HUMAN"
  | "CLOSED_ABUSE"
  | "OPTED_OUT"
  | "CLOSED";
export type Owner = "agent" | "human";
export type Flag =
  | "needs_human"
  | "tms_pending"
  | "ghost_attempt"
  | "opted_out"
  | "abuse"
  | "high_value"
  | "awaiting_approval";
export type OutcomeAction = "reattempt" | "address_update" | "prepaid" | "rto" | "opt_out" | "none";
export type Slot = "morning" | "afternoon" | "evening";

export interface Outcome {
  action: OutcomeAction;
  date?: string;
  slot?: Slot;
  line1?: string;
  landmark?: string;
  city?: string;
  pincode?: string;
  payment_link?: string;
  status: "proposed" | "confirmed" | "written" | "pending_tms" | "rejected";
}

export interface Chip {
  label: string;
  value: string;
}
export interface Card {
  type: "payment_link";
  url: string;
  amount_inr: number;
}

export type Channel = "webchat" | "voice" | "eval" | "telegram";

export interface Message {
  id: string;
  direction: "in" | "out";
  sender: "agent" | "customer" | "ops" | "system";
  sender_name?: string;
  text: string;
  language?: Lang;
  channel: Channel;
  template_id?: string;
  chips?: Chip[];
  card?: Card;
  created_at: string;
}

export interface TimelineEvent {
  id: number;
  at: string;
  actor: string;
  type: string;
  payload: Record<string, unknown>;
  correlation_id?: string;
}

// ---------- customer chat ----------

export interface ChatConversation {
  id: string;
  brand: string;
  item: string;
  cod_amount: number;
  language: Lang;
  state: ConvState;
}
export interface ChatConversationResponse {
  conversation: ChatConversation;
  messages: Message[];
}
export interface ChatPostBody {
  text: string;
  client_msg_id: string;
}
export interface MessagesResponse {
  messages: Message[];
}
export interface CallEvent {
  call_id: string;
  language: Lang;
  greeting: string;
}
export interface CallTurnBody {
  transcript: string;
  language: Lang;
}
export interface CallTurnResponse {
  messages: Message[];
  speak: string;
  end: boolean;
}

// ---------- ops ----------

export type Role = "ops" | "lead";
export interface Me {
  username: string;
  role: Role;
}

/** Every queue row is in exactly one view; the server decides which. */
export type QueueView = "waiting" | "scheduled" | "in_progress" | "needs_human" | "done";
export type QueueSort = "priority" | "sla" | "oldest" | "recent";

/** Why a row ranks where it does: priority = cod_inr × rescue_odds × attempt_weight. */
export interface PriorityFactors {
  cod_inr: number;
  rescue_odds: number;
  attempt_weight: number;
}

/** Set on rows that are NDRs nobody has contacted yet (no conversation). */
export interface QueueRow {
  contact_at: string;
  source: string;
  ghost_signals: string[];
  language_known: boolean;
  starting: boolean;
  start_failed: boolean;
}

export interface ConversationSummary {
  /** Conversation id, or the NDR event id while `queue` is set. */
  id: string;
  ndr_event_id: string;
  view: QueueView;
  awb: string;
  brand: string;
  reason_code: ReasonCode;
  courier_remark: string;
  language: Lang;
  state: ConvState;
  owner: Owner;
  outcome: Outcome | null;
  cod_amount: number;
  attempt_no: number;
  priority: number;
  priority_factors?: PriorityFactors;
  flags: Flag[];
  attempted_at: string;
  opened_at: string | null;
  last_message_at: string | null;
  last_message_preview: string | null;
  sla_due_at: string | null;
  resolved_at: string | null;
  chat_url: string;
  telegram_url?: string;
  queue?: QueueRow;
}

export interface ConversationListResponse {
  items: ConversationSummary[];
  next_cursor: string | null;
  total: number;
}

export interface QueueStatus {
  counts: {
    waiting: number;
    scheduled: number;
    in_progress: number;
    needs_human: number;
    done: number;
    not_contacted_cod_inr: number;
  };
  starting: number;
  skipped: Record<string, number>;
  intake: { enabled: boolean; autostart: boolean; starts_per_min: number };
  window: { open: boolean; hours: string; opens_at: string } | null;
}

export interface StartBatchResponse {
  accepted: string[];
  starts_per_min: number;
}

export interface QueueUpdate {
  added: ConversationSummary[];
  starting: string[];
  stopped: { id: string; reason: string; removed: boolean }[];
}

export interface Write {
  id: string;
  action: OutcomeAction;
  idempotency_key: string;
  status: string;
  attempts: number;
  last_error?: string;
  created_at: string;
  updated_at: string;
  payload: Record<string, unknown>;
  /** What the courier reads with this write (re-attempt and RTO only). */
  courier_note?: string;
}

export interface TraceStep {
  message_id: string;
  at: string;
  masked_text: string;
  rules: {
    intents: string[];
    date?: string;
    slot?: string;
    address?: Record<string, string>;
    reasons: string[];
    confident?: boolean;
  };
  llm?: {
    provider: string;
    model: string;
    json: Record<string, unknown>;
    confidence: number;
    latency_ms: number;
    cost_inr: number;
  };
  validation: { check: string; ok: boolean; detail?: string }[];
  decision: string;
  template_id?: string;
  tms_calls: { method: string; path: string; status: number; attempt: number; idempotency_key?: string }[];
}

export interface ConversationDetailConversation extends ConversationSummary {
  customer_name: string;
  phone_masked: string;
  /** Where the courier goes now. */
  address: string;
  /** What the order said, once a new address has been written. */
  address_on_order?: string;
  items: string;
}

export interface TmsTimelineEntry {
  at: string;
  event: string;
  detail: string;
}

export interface TmsTimeline {
  entries: TmsTimelineEntry[];
  /** When the TMS last answered; null = never for this shipment. */
  read_at: string | null;
  stale: boolean;
}

export interface Handoff {
  summary: string;
  suggested_reply: string;
  source: "record" | "llm";
}

/** Where the shipment stands: ok = no mistake found, check = somebody has to ask first. */
export type IncidentVerdict = "ok" | "fixed" | "open" | "check" | "waiting";

export interface IncidentStep {
  kind: "asked" | "understood" | "read_back" | "answered" | "written" | "objected";
  at: string;
  who: string;
  title: string;
  value?: string;
  /** Exact words, with names, phones and addresses hidden. */
  quote?: string;
  /** Why there is no quote. */
  hidden?: string;
  note?: string;
  /** Departs from what the customer asked for. */
  wrong: boolean;
}

export interface IncidentPeer {
  conversation_id: string;
  awb: string;
  brand: string;
  at: string;
  verdict: IncidentVerdict;
  text: string;
}

/** "What happened?": one conversation explained by rules from the record. No customer PII. */
export interface Incident {
  conversation_id: string;
  awb: string;
  brand: string;
  generated_at: string;
  verdict: IncidentVerdict;
  headline: string;
  summary: string;
  steps: IncidentStep[];
  /** The customer said yes to something else than they had asked for; `unclear`: `asked` lists what the message could mean. */
  mismatch: { asked: string; unclear: boolean; confirmed: string; text: string } | null;
  cause: { code: string; trigger: string; title: string; evidence: { at: string | null; text: string }[]; also: string[] };
  others: {
    state: "compared" | "not_needed" | "not_possible";
    text: string;
    checked: number;
    count: number;
    open: number;
    items: IncidentPeer[];
    from: string;
    to: string;
    capped: boolean;
    related_text: string;
    related_count: number;
    related: IncidentPeer[];
  };
  next: {
    action: "none" | "reschedule" | "ask" | "approve" | "wait" | "tms";
    text: string;
    can_reschedule: boolean;
    valid_days: { date: string; slots: Slot[] }[];
    suggested_date?: string;
    suggested_slot?: Slot;
    engineering: string;
    message_id?: string;
  };
  tms: { state: "same" | "differs" | "moved_on" | "not_read" | "no_answer" | "not_needed"; read_at: string | null; text: string };
  share_text: string;
}

export interface ConversationDetail {
  conversation: ConversationDetailConversation;
  messages: Message[];
  timeline: TimelineEvent[];
  writes: Write[];
  trace: TraceStep[];
}

export interface ActionResponse {
  write: Write;
  conversation: ConversationSummary;
}

export interface Kpis {
  contacted: number;
  replied: number;
  reply_rate: number;
  resolved: number;
  rescued: number;
  rescued_pct: number;
  rto_confirmed: number;
  median_ttr_s: number | null;
  p90_ttr_s: number | null;
  takeover_pct: number;
  optout_pct: number;
  cost_total_inr: number;
  llm_cost_inr: number;
  cost_per_rescue_inr: number | null;
  rto_cost_avoided_inr: number;
  llm_turn_share: number;
  /** delivered ÷ re-attempts with a known result; null while the TMS has reported none. */
  reattempt_success: number | null;
  reattempt_results: number;
  reattempts_waiting: number;
}
export interface Breakdown {
  key: string;
  contacted: number;
  resolved: number;
  rescued: number;
  rescued_pct: number;
}
export type FunnelStage = "ndr" | "contacted" | "replied" | "confirmed" | "written";
export interface Metrics {
  kpis: Kpis;
  by_reason: Breakdown[];
  by_language: Breakdown[];
  by_brand: Breakdown[];
  funnel: { stage: FunnelStage; count: number }[];
  ttr_histogram: { bucket_s: number; count: number }[];
}

export interface Chaos {
  enabled: boolean;
  p500: number;
  p_lost_response: number;
  p429: number;
  latency_ms: number;
}
export type BreakerState = "closed" | "open" | "half-open";
export interface ResilienceKey {
  key_fp: string;
  tokens: number;
  burst: number;
  rpm: number;
  waiting: { p0: number; p1: number; p2: number };
  paused_until: string | null;
  breaker: BreakerState;
}
export type LLMKeyState = "ready" | "cooling" | "disabled" | "daily_exhausted";
/** One pooled LLM API key (fingerprint only, never the key). */
export interface LLMKeyStat {
  fp: string;
  provider: string;
  state: LLMKeyState;
  cooldown_until: string | null;
  requests_1m: number;
  requests_24h: number;
  rpm_limit: number; // 0 = unlimited
  rpd_limit: number; // 0 = unlimited
  errors: number;
  last_error_code: string; // "429", "503", "transport" or ""
}
export interface LLMResilience {
  mode: string;
  chain: string[];
  keys: LLMKeyStat[];
}
export interface Resilience {
  keys: ResilienceKey[];
  calls: { total: number; by_status: Record<string, number>; retries: number };
  writes: { succeeded: number; reconciled: number; pending: number; rejected: number; duplicates_prevented: number };
  recent: { at: string; method: string; path: string; status: number; attempt: number; latency_ms: number }[];
  chaos: Chaos;
  /** LLM key pool; optional so older payloads / mocks still type-check. */
  llm?: LLMResilience;
}

export interface Insights {
  ghost: {
    /** One sentence computed from the data. */
    finding: string;
    by_hour: { hour: number; ndrs: number; replied: number; disputed: number }[];
    by_pincode: { pincode: string; city: string; ndrs: number; night_share: number; replied: number; disputed: number }[];
  };
  address_hotspots: { pincode: string; city: string; address_ndrs: number; landmark_needed: number }[];
  recommendations: { title: string; detail: string; impact_inr?: number; shipments?: number }[];
}

export type BrandAction = "reattempt" | "address_update" | "prepaid" | "rto";
export type Autonomy = "auto" | "approve_writes" | "draft_only";
export interface BrandConfig {
  brand: string;
  tone: "warm" | "crisp" | "formal";
  languages: Lang[];
  allowed_actions: BrandAction[];
  autonomy: Autonomy;
  reminder_delay_s: number;
  handoff_delay_s: number;
  quiet_hours: { start: string; end: string };
  max_amendments: number;
  escalate_if_cod_above: number | null;
  ops_contact: string;
  forbidden_phrases: string[];
  agent_enabled: boolean;
}

/** Paid list price of a model in use, ₹ per million tokens before GST. */
export interface LlmPrice {
  provider: string;
  model: string;
  input_inr: number;
  cached_input_inr: number;
  output_inr: number;
}

export interface Settings {
  agent_enabled: boolean;
  killed_brands: string[];
  chaos: Chaos;
  eval_hooks: boolean;
  llm: { mode: string; provider: string; model: string; prices?: LlmPrice[] | null };
  reminder_delay_s: number;
  handoff_delay_s: number;
  rto_cost_inr: number;
  msg_cost_inr: number;
}

export interface Privacy {
  // raw_prompt is an optional extension (lead only); when absent the page shows
  // the raw customer transcript next to the masked prompts instead.
  llm_calls: { at: string; masked_prompt: string; raw_prompt?: string; response_json: Record<string, unknown> }[];
  pii_canary: "pass" | "fail";
}

// ---------- SSE ----------

export type OpsStreamEvent =
  | { type: "conversation.updated"; data: ConversationSummary }
  | { type: "queue.updated"; data: QueueUpdate }
  | { type: "message.created"; data: { conversation_id: string; message: Message } }
  | { type: "timeline.appended"; data: { conversation_id: string; event: TimelineEvent } }
  | { type: "metrics.tick"; data: Kpis }
  | { type: "resilience.tick"; data: Resilience };

export type ChatStreamEvent =
  | { type: "message"; data: Message }
  | { type: "state"; data: { state: ConvState } }
  | { type: "call"; data: CallEvent };

export interface ConversationFilters {
  view?: QueueView;
  sort?: QueueSort;
  resolved_from?: string;
  state?: string;
  reason?: string;
  language?: string;
  brand?: string;
  flag?: string;
  outcome?: string;
  q?: string;
}
