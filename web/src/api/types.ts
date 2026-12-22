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

export interface ConversationSummary {
  id: string;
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
  flags: Flag[];
  attempted_at: string;
  opened_at: string | null;
  last_message_at: string | null;
  last_message_preview: string | null;
  sla_due_at: string | null;
  resolved_at: string | null;
  chat_url: string;
}

export interface ConversationListResponse {
  items: ConversationSummary[];
  next_cursor: string | null;
  total: number;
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
  address: string;
  items: string;
}

export interface TmsTimelineEntry {
  at: string;
  event: string;
  detail: string;
}

export interface Handoff {
  summary: string;
  suggested_reply: string;
}

export interface ConversationDetail {
  conversation: ConversationDetailConversation;
  messages: Message[];
  timeline: TimelineEvent[];
  tms_timeline: TmsTimelineEntry[];
  writes: Write[];
  trace: TraceStep[];
  handoff: Handoff | null;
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
  cost_per_rescue_inr: number | null;
  rto_cost_avoided_inr: number;
  llm_turn_share: number;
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
    by_hour: { hour: number; ndrs: number; disputed: number }[];
    by_pincode: { pincode: string; city: string; ndrs: number; night_share: number; disputed: number }[];
  };
  address_hotspots: { pincode: string; city: string; address_ndrs: number; landmark_needed: number }[];
  recommendations: { title: string; detail: string; impact_inr?: number }[];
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

export interface Settings {
  agent_enabled: boolean;
  killed_brands: string[];
  chaos: Chaos;
  eval_hooks: boolean;
  llm: { mode: string; provider: string; model: string };
  reminder_delay_s: number;
  handoff_delay_s: number;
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
  | { type: "message.created"; data: { conversation_id: string; message: Message } }
  | { type: "timeline.appended"; data: { conversation_id: string; event: TimelineEvent } }
  | { type: "metrics.tick"; data: Kpis }
  | { type: "resilience.tick"; data: Resilience };

export type ChatStreamEvent =
  | { type: "message"; data: Message }
  | { type: "state"; data: { state: ConvState } }
  | { type: "call"; data: CallEvent };

export interface ConversationFilters {
  state?: string;
  reason?: string;
  language?: string;
  brand?: string;
  flag?: string;
  outcome?: string;
  q?: string;
}
