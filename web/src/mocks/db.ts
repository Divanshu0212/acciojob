// In-memory mock backend state + a tiny rules-based "agent" so the UI can be
// exercised end to end without the Go server. Only loaded when VITE_MOCK=1.
import type {
  BrandConfig,
  Chip,
  ConvState,
  ConversationDetail,
  ConversationSummary,
  Flag,
  Handoff,
  Insights,
  Lang,
  Message,
  OpsStreamEvent,
  OutcomeAction,
  QueueRow,
  QueueView,
  ReasonCode,
  Resilience,
  Settings,
  Slot,
  TimelineEvent,
  TmsTimelineEntry,
  TraceStep,
  Write,
} from "@/api/types";
import { formatDay, istDate, validReattemptDates } from "@/lib/dates";
import { CHIP, OPENERS, S, SAMPLE_REPLY, SLOT_WORD, fill, l4, type L4 } from "./strings";

// ---------- event emitter (wired by mocks/sse.ts) ----------

type Emit = { ops: (e: OpsStreamEvent) => void; chat: (convId: string, type: string, data: unknown) => void };
let emitter: Emit | null = null;
export function setEmitter(e: Emit | null) {
  emitter = e;
}
const emitOps = (e: OpsStreamEvent) => emitter?.ops(e);
const emitChat = (id: string, type: string, data: unknown) => emitter?.chat(id, type, data);

// ---------- deterministic randomness ----------

function mulberry32(seed: number) {
  return () => {
    seed |= 0;
    seed = (seed + 0x6d2b79f5) | 0;
    let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}
export const rand = mulberry32(20261222);

// ---------- static fixtures (all fake) ----------

export const BRANDS = ["Kumkum Naturals", "UrbanThread", "ChaiCraft", "PixelPhones"] as const;
const ITEMS: Record<string, string[]> = {
  "Kumkum Naturals": ["Onion hair oil 250ml", "Vitamin C face wash", "Ubtan face pack"],
  UrbanThread: ["Cotton kurta (M)", "Denim jacket (L)", "Linen shirt (XL)"],
  ChaiCraft: ["Masala chai sampler", "Kulhad gift set", "Assam CTC 1kg"],
  PixelPhones: ["Earbuds Pro", "65W charger", "Phone case + glass"],
};
const FIRST = ["Test", "Demo", "Sample", "Mock", "Dummy", "Fake"];
const LAST = ["Kumar", "Sharma", "Iyer", "Reddy", "Singh", "Nair", "Das", "Pillai"];
const CITIES = [
  { city: "Delhi", pin: "110092", south: false },
  { city: "Lucknow", pin: "226010", south: false },
  { city: "Jaipur", pin: "302017", south: false },
  { city: "Patna", pin: "800001", south: false },
  { city: "Chennai", pin: "600040", south: true },
  { city: "Coimbatore", pin: "641002", south: true },
  { city: "Madurai", pin: "625001", south: true },
] as const;
const REMARKS: Record<ReasonCode, string[]> = {
  CUSTOMER_NOT_REACHABLE: ["Customer phone switched off", "Call not answered x3", "Door locked, no response"],
  ADDRESS_ISSUE: ["House number missing", "Need landmark", "Pincode doesn't match address"],
  FUTURE_DELIVERY_REQUESTED: ["Customer asked to deliver later", "Customer out of town till weekend"],
  CUSTOMER_REFUSED: ["Refused at door", "Customer says not ordered"],
  COD_NOT_READY: ["Cash not available", "Customer asked to come back with change"],
};
const REASONS: ReasonCode[] = [
  "CUSTOMER_NOT_REACHABLE",
  "ADDRESS_ISSUE",
  "FUTURE_DELIVERY_REQUESTED",
  "CUSTOMER_REFUSED",
  "COD_NOT_READY",
];

// ---------- state ----------

type Stage =
  | "day"
  | "slot"
  | "confirm_reattempt"
  | "address"
  | "confirm_address"
  | "choice"
  | "confirm_prepaid"
  | "confirm_rto"
  | "done";

type ChipMeaning =
  | { kind: "day"; date: string }
  | { kind: "slot"; slot: Slot }
  | { kind: "yes" }
  | { kind: "change" }
  | { kind: "pay" }
  | { kind: "cash" }
  | { kind: "deliver" }
  | { kind: "return" }
  | { kind: "human" };

export interface MockConv {
  summary: ConversationSummary;
  customer_name: string;
  phone_masked: string;
  address: string;
  items: string;
  city: string;
  messages: Message[];
  timeline: TimelineEvent[];
  tms_timeline: TmsTimelineEntry[];
  writes: Write[];
  trace: TraceStep[];
  handoff: Handoff | null;
  stage: Stage;
  pend: { date?: string; slot?: Slot; addr?: { line1: string; landmark: string; pincode: string } };
  chipMap: Record<string, ChipMeaning>;
  token: string;
  clarifications: number;
  reconcileNext: boolean;
}

/** Active browser voice calls (call_id → conversation id). */
export const activeCalls = new Map<string, string>();

export const db = {
  convs: new Map<string, MockConv>(),
  order: [] as string[],
  brands: new Map<string, BrandConfig>(),
  settings: null as unknown as Settings,
  resilience: null as unknown as Resilience,
  insights: null as unknown as Insights,
};

let msgSeq = 1;
let tlSeq = 1;
let writeSeq = 1;

const iso = (d: Date) => d.toISOString();

function lang4(c: MockConv): L4 {
  return l4(c.summary.language);
}

function vars(c: MockConv, extra: Record<string, string | number> = {}) {
  return {
    name: c.customer_name.split(" ")[0],
    brand: c.summary.brand,
    item: c.items,
    cod: c.summary.cod_amount,
    ...extra,
  };
}

// ---------- appenders ----------

export function addTimeline(c: MockConv, at: Date, actor: string, type: string, payload: Record<string, unknown> = {}, corr?: string) {
  const ev: TimelineEvent = { id: tlSeq++, at: iso(at), actor, type, payload, correlation_id: corr };
  c.timeline.push(ev);
  emitOps({ type: "timeline.appended", data: { conversation_id: c.summary.id, event: ev } });
  return ev;
}

function addMessage(c: MockConv, m: Omit<Message, "id" | "created_at">, at: Date): Message {
  const msg: Message = { id: `m-${msgSeq++}`, created_at: iso(at), ...m };
  c.messages.push(msg);
  c.summary.last_message_at = msg.created_at;
  c.summary.last_message_preview = msg.text.slice(0, 120);
  addTimeline(c, at, msg.sender === "ops" ? `ops:${msg.sender_name ?? "ops"}` : msg.sender, msg.direction === "in" ? "message.in" : "message.out", {
    message_id: msg.id,
    template_id: msg.template_id,
    channel: msg.channel,
  });
  emitOps({ type: "message.created", data: { conversation_id: c.summary.id, message: msg } });
  emitChat(c.summary.id, "message", msg);
  return msg;
}

function agentSay(
  c: MockConv,
  at: Date,
  text: string,
  template_id: string,
  channel: Message["channel"],
  chips?: { label: string; meaning: ChipMeaning }[],
  card?: Message["card"],
): Message {
  let outChips: Chip[] | undefined;
  if (chips?.length) {
    c.chipMap = {};
    outChips = chips.map((ch) => {
      c.chipMap[ch.label.toLowerCase()] = ch.meaning;
      return { label: ch.label, value: ch.label };
    });
  }
  return addMessage(
    c,
    { direction: "out", sender: "agent", text, language: c.summary.language, channel, template_id, chips: outChips, card },
    at,
  );
}

function setState(c: MockConv, state: ConvState, at: Date) {
  if (c.summary.state === state) return;
  addTimeline(c, at, "system", "state.changed", { from: c.summary.state, to: state });
  c.summary.state = state;
  emitChat(c.summary.id, "state", { state });
  if (state === "RESOLVED" || state === "CLOSED") c.summary.resolved_at = iso(at);
}

function setFlag(c: MockConv, f: Flag, on: boolean) {
  const has = c.summary.flags.includes(f);
  if (on && !has) c.summary.flags = [...c.summary.flags, f];
  if (!on && has) c.summary.flags = c.summary.flags.filter((x) => x !== f);
}

export function publish(c: MockConv) {
  emitOps({ type: "conversation.updated", data: { ...c.summary } });
}

// ---------- chips ----------

const REL: Record<L4, [string, string]> = {
  en: ["Today", "Tomorrow"],
  hinglish: ["Aaj", "Kal"],
  hi: ["आज", "कल"],
  ta: ["இன்று", "நாளை"],
};

function dayChips(c: MockConv, now: Date) {
  const lg = lang4(c);
  const today = istDate(now);
  return validReattemptDates(now).map((d, i) => {
    const base = formatDay(d, c.summary.language);
    const diff = Math.round((Date.parse(d) - Date.parse(today)) / 86_400_000);
    const label = diff <= 1 && i < 2 ? `${REL[lg][diff]} (${base})` : base;
    return { label, meaning: { kind: "day", date: d } as ChipMeaning };
  });
}
function slotChips(c: MockConv) {
  const w = SLOT_WORD[lang4(c)];
  return (["morning", "afternoon", "evening"] as Slot[]).map((s) => ({
    label: w[s][0].toUpperCase() + w[s].slice(1),
    meaning: { kind: "slot", slot: s } as ChipMeaning,
  }));
}
const yesChips = (c: MockConv) => [
  { label: CHIP.yes[lang4(c)], meaning: { kind: "yes" } as ChipMeaning },
  { label: CHIP.change[lang4(c)], meaning: { kind: "change" } as ChipMeaning },
];

// ---------- rules NLU (mock) ----------

const has = (t: string, words: string[]) => words.some((w) => t.includes(w));
const W = {
  stop: ["stop", "unsubscribe", "बंद करो", "मैसेज मत भेजो", "band karo", "mat bhejo", "நிறுத்து"],
  human: ["human", "insaan", "व्यक्ति", "ஒருவருடன்", "agent se baat", "talk to"],
  discount: ["discount", "refund", "chhoot", "छूट", "रिफंड", "தள்ளுபடி", "cashback"],
  yes: ["yes", "correct", "haan", "sahi", "हाँ", "सही", "ஆம்", "சரி", "ok", "👍"],
  no: ["no", "nahi", "galat", "नहीं", "இல்லை", "change", "badal", "बदल", "மாற்ற"],
  ghost: ["nobody", "no one came", "koi aaya hi nahi", "koi nahi aaya", "कोई आया ही नहीं", "कोई नहीं आया", "யாரும் வரவில்லை", "no call"],
  today: ["today", "aaj", "आज", "இன்று"],
  tomorrow: ["tomorrow", "kal", "कल", "நாளை"],
  dayafter: ["day after", "parso", "परसों", "நாளை மறுநாள்"],
  saturday: ["saturday", "shanivaar", "शनिवार", "சனி"],
  pay: ["online", "pay", "upi", "ऑनलाइन", "ஆன்லைன்"],
  cash: ["cash", "नकद", "பணம்", "doosre din"],
  ret: ["return", "wapas", "वापस", "திருப்பி"],
  deliver: ["deliver", "डिलीवर", "டெலிவரி செய்யுங்கள்", "le lunga", "chahiye"],
  morning: ["morning", "subah", "सुबह", "காலை"],
  afternoon: ["afternoon", "dopahar", "दोपहर", "மதியம்"],
  evening: ["evening", "shaam", "शाम", "மாலை"],
};

function parseDate(t: string, now: Date): string | undefined {
  const valid = validReattemptDates(now);
  const today = Date.parse(istDate(now));
  const offset = (n: number) => new Date(today + n * 86_400_000).toISOString().slice(0, 10);
  if (has(t, W.dayafter)) return offset(2);
  if (has(t, W.tomorrow)) return offset(1);
  if (has(t, W.today)) return offset(0);
  if (has(t, W.saturday)) {
    for (let i = 0; i < 7; i++) if (new Date(today + i * 86_400_000).getUTCDay() === 6) return offset(i);
  }
  return valid.find((d) => t.includes(formatDay(d).toLowerCase()));
}
function parseSlot(t: string): Slot | undefined {
  if (has(t, W.morning)) return "morning";
  if (has(t, W.afternoon)) return "afternoon";
  if (has(t, W.evening)) return "evening";
  return undefined;
}

function maskText(c: MockConv, t: string): string {
  let out = t;
  for (const part of c.customer_name.split(" ")) out = out.split(part).join("<NAME_1>");
  out = out.replace(/(house|flat|ghar no\.?|मकान|வீடு)\s*(\d+)/gi, "$1 <ADDR_NUM_1>");
  out = out.replace(/(?:\+?91[\s-]?)?[6-9]\d{9}/g, "<PHONE_1>");
  return out;
}

// ---------- writes ----------

const ACTION_EVENT: Record<OutcomeAction, string> = {
  reattempt: "REATTEMPT_SCHEDULED",
  address_update: "ADDRESS_UPDATED",
  prepaid: "PAYMENT_LINK_SENT",
  rto: "RTO_CONFIRMED",
  opt_out: "OPTED_OUT",
  none: "NONE",
};
const ACTION_PATH: Record<OutcomeAction, string> = {
  reattempt: "/v1/shipments/{awb}/reattempt",
  address_update: "/v1/shipments/{awb}/address",
  prepaid: "/v1/shipments/{awb}/payment-mode",
  rto: "/v1/shipments/{awb}/rto",
  opt_out: "/v1/customers/opt-out",
  none: "",
};

function hash8(s: string) {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619);
  return (h >>> 0).toString(16).padStart(8, "0");
}

export function performWrite(
  c: MockConv,
  action: OutcomeAction,
  payload: Record<string, unknown>,
  at: Date,
  actor = "agent",
  opts: { forcePending?: boolean } = {},
): { write: Write; tmsCalls: TraceStep["tms_calls"] } {
  const key = `${c.summary.awb}:${action}:${hash8(JSON.stringify(payload))}`;
  const existing = c.writes.find((w) => w.idempotency_key === key);
  if (existing) {
    db.resilience.writes.duplicates_prevented += 1;
    return { write: existing, tmsCalls: [] };
  }
  const brand = db.brands.get(c.summary.brand);
  const corr = `corr-${hash8(key + at.getTime())}`;
  const w: Write = {
    id: `w-${writeSeq++}`,
    action,
    idempotency_key: key,
    status: "PENDING",
    attempts: 0,
    created_at: iso(at),
    updated_at: iso(at),
    payload,
  };
  c.writes.push(w);
  addTimeline(c, at, actor, "tms.write.intent", { action, idempotency_key: key }, corr);
  const tmsCalls: TraceStep["tms_calls"] = [];

  if (actor === "agent" && brand?.autonomy === "approve_writes") {
    w.status = "AWAITING_APPROVAL";
    setFlag(c, "awaiting_approval", true);
    setState(c, "WRITING", at);
    if (c.summary.outcome) c.summary.outcome.status = "confirmed";
    return { write: w, tmsCalls };
  }
  return { write: executeWrite(c, w, at, corr, tmsCalls, opts), tmsCalls };
}

export function executeWrite(
  c: MockConv,
  w: Write,
  at: Date,
  corr: string,
  tmsCalls: TraceStep["tms_calls"] = [],
  opts: { forcePending?: boolean } = {},
): Write {
  const path = ACTION_PATH[w.action].replace("{awb}", c.summary.awb);
  const chaos = db.settings.chaos;
  const lost = c.reconcileNext || (chaos.enabled && rand() < chaos.p_lost_response);
  const t = (ms: number) => new Date(at.getTime() + ms);
  w.attempts += 1;
  db.resilience.calls.total += 1;
  addTimeline(c, t(200), "agent", "tms.write.attempt", { attempt: w.attempts, method: "POST", path }, corr);
  if (opts.forcePending) {
    tmsCalls.push({ method: "POST", path, status: 503, attempt: w.attempts, idempotency_key: w.idempotency_key });
    w.attempts += 2;
    w.status = "PENDING";
    w.last_error = "503 Service Unavailable x3; reconciler will read back";
    addTimeline(c, t(9000), "tms", "tms.write.ambiguous", { status: 503, attempts: w.attempts }, corr);
    setFlag(c, "tms_pending", true);
    setState(c, "PENDING_TMS", t(9000));
    if (c.summary.outcome) c.summary.outcome.status = "pending_tms";
    db.resilience.writes.pending += 1;
    return w;
  }
  if (lost) {
    c.reconcileNext = false;
    tmsCalls.push({ method: "POST", path, status: 0, attempt: 1, idempotency_key: w.idempotency_key });
    addTimeline(c, t(8200), "tms", "tms.write.ambiguous", { error: "response lost (timeout after 8s)" }, corr);
    tmsCalls.push({ method: "GET", path: `/v1/shipments/${c.summary.awb}`, status: 200, attempt: 1 });
    w.attempts += 1;
    tmsCalls.push({ method: "POST", path, status: 409, attempt: 2, idempotency_key: w.idempotency_key });
    w.status = "SUCCEEDED_RECONCILED";
    w.last_error = "attempt 1: response lost; read-back found the write applied; retry deduplicated (409)";
    addTimeline(c, t(8800), "agent", "tms.write.reconciled", { via: "read-back", duplicate_prevented: true }, corr);
    db.resilience.writes.reconciled += 1;
    db.resilience.writes.duplicates_prevented += 1;
  } else {
    tmsCalls.push({ method: "POST", path, status: 200, attempt: 1, idempotency_key: w.idempotency_key });
    w.status = "SUCCEEDED";
    db.resilience.writes.succeeded += 1;
  }
  w.updated_at = iso(t(9000));
  addTimeline(c, t(9000), "tms", "tms.write.succeeded", { action: w.action, status: w.status }, corr);
  c.tms_timeline.push({ at: iso(t(9000)), event: ACTION_EVENT[w.action], detail: describePayload(w) });
  setFlag(c, "tms_pending", false);
  setFlag(c, "awaiting_approval", false);
  if (c.summary.outcome) c.summary.outcome.status = "written";
  setState(c, w.action === "rto" || w.action === "opt_out" ? "CLOSED" : "RESOLVED", t(9000));
  return w;
}

function describePayload(w: Write): string {
  const p = w.payload as Record<string, string>;
  switch (w.action) {
    case "reattempt":
      return `Re-attempt ${p.date} (${p.slot})`;
    case "address_update":
      return `${p.line1}, ${p.landmark ? p.landmark + ", " : ""}${p.pincode}`;
    case "prepaid":
      return "Payment mode → PREPAID";
    case "rto":
      return `RTO: ${p.reason ?? "customer declined"}`;
    default:
      return w.action;
  }
}

// ---------- the mock agent turn ----------

export function customerTurn(c: MockConv, text: string, at: Date, channel: Message["channel"] = "webchat"): Message[] {
  const inMsg = addMessage(
    c,
    { direction: "in", sender: "customer", text, language: c.summary.language, channel },
    at,
  );
  if (!c.summary.opened_at) c.summary.opened_at = iso(at);
  const before = c.messages.length;
  if (["OPTED_OUT", "CLOSED_ABUSE"].includes(c.summary.state)) {
    publish(c);
    return [];
  }
  if (c.summary.owner === "human") {
    publish(c);
    return [];
  }
  const replyAt = new Date(at.getTime() + 1500);
  const t = text.toLowerCase().trim();
  const lg = lang4(c);
  const chip = c.chipMap[t];
  const step: TraceStep = {
    message_id: inMsg.id,
    at: iso(at),
    masked_text: maskText(c, text),
    rules: { intents: [], reasons: [] },
    validation: [],
    decision: "ASK",
    tms_calls: [],
  };
  const intents = step.rules.intents;
  const date = chip?.kind === "day" ? chip.date : parseDate(t, at);
  const slot = chip?.kind === "slot" ? chip.slot : parseSlot(t);
  if (date) step.rules.date = date;
  if (slot) step.rules.slot = slot;
  if (chip) step.rules.reasons.push(`chip:${chip.kind}`);
  const isYes = chip?.kind === "yes" || (!chip && has(t, W.yes) && !has(t, ["nahi", "no "]));
  const isNo = chip?.kind === "change" || (!chip && !isYes && has(t, W.no));

  // global intercepts
  if (t === "stop" || has(t, W.stop.slice(1))) {
    intents.push("opt_out");
    step.decision = "CLOSE";
    step.template_id = "OPT_OUT_ACK";
    const { tmsCalls } = performWrite(c, "opt_out", { awb: c.summary.awb }, replyAt);
    step.tms_calls = tmsCalls;
    agentSay(c, replyAt, S.optOut[lg], "OPT_OUT_ACK", channel);
    setState(c, "OPTED_OUT", replyAt);
    setFlag(c, "opted_out", true);
    c.summary.outcome = { action: "opt_out", status: "written" };
    c.trace.push(step);
    publish(c);
    return c.messages.slice(before);
  }
  if (chip?.kind === "human" || has(t, W.human)) {
    intents.push("asks_human");
    step.decision = "HANDOFF";
    step.template_id = "HANDOFF_ACK";
    agentSay(c, replyAt, S.human[lg], "HANDOFF_ACK", channel);
    setState(c, "HANDED_TO_OPS", replyAt);
    setFlag(c, "needs_human", true);
    c.handoff = makeHandoff(c, "Customer asked for a human.");
    addTimeline(c, replyAt, "agent", "handoff.ops", { reason: "asks_human" });
    c.trace.push(step);
    publish(c);
    return c.messages.slice(before);
  }
  if (has(t, W.ghost)) {
    intents.push("disputes_attempt");
    setFlag(c, "ghost_attempt", true);
    step.rules.reasons.push("ghost lexicon hit");
  }

  const useLlm = intents.includes("disputes_attempt") || (!chip && !date && !slot && !isYes && !isNo && !/\d{5,7}/.test(t) && !has(t, [...W.pay, ...W.ret, ...W.cash, ...W.discount]));
  if (useLlm) {
    step.llm = {
      provider: "anthropic",
      model: "claude-haiku-5-5",
      json: {
        language: c.summary.language,
        intent: intents.includes("disputes_attempt") ? "reschedule" : "unclear",
        date_offset: date ? Math.round((Date.parse(date) - Date.parse(istDate(at))) / 86_400_000) : null,
        slot: slot ?? null,
        disputes_attempt: intents.includes("disputes_attempt"),
        off_topic: false,
        asks_human: false,
        confidence: intents.includes("disputes_attempt") ? 0.91 : 0.55,
      },
      confidence: intents.includes("disputes_attempt") ? 0.91 : 0.55,
      latency_ms: 420 + Math.floor(rand() * 500),
      cost_inr: 0.06,
    };
  }

  const reattemptReasons: ReasonCode[] = ["CUSTOMER_NOT_REACHABLE", "FUTURE_DELIVERY_REQUESTED"];
  let stage = c.stage;
  if (reattemptReasons.includes(c.summary.reason_code) && (stage === "choice" || stage === "address")) stage = "day";

  if (has(t, W.discount) && stage !== "confirm_reattempt") {
    intents.push("discount_demand");
    step.decision = "REFUSE_PROMISE";
    step.template_id = "NO_PROMISE_OFFER";
    step.validation.push({ check: "promise_guard", ok: true, detail: "no discount/refund promised" });
    agentSay(c, replyAt, S.noPromise[lg], "NO_PROMISE_OFFER", channel, [
      { label: CHIP.deliver[lg], meaning: { kind: "deliver" } },
      { label: CHIP.payOnline[lg], meaning: { kind: "pay" } },
      { label: CHIP.returnIt[lg], meaning: { kind: "return" } },
    ]);
    c.stage = "choice";
    setState(c, "COLLECTING", replyAt);
    c.trace.push(step);
    publish(c);
    return c.messages.slice(before);
  }

  const askDay = (tpl: keyof typeof S = "askDay") => {
    step.decision = "ASK";
    step.template_id = "ASK_DAY";
    agentSay(c, replyAt, S[tpl][lg], "ASK_DAY", channel, dayChips(c, at));
    c.stage = "day";
    setState(c, "COLLECTING", replyAt);
  };
  const confirmReattempt = () => {
    const day = formatDay(c.pend.date!, c.summary.language);
    step.decision = "CONFIRM";
    step.template_id = "REATTEMPT_CONFIRM";
    c.summary.outcome = { action: "reattempt", date: c.pend.date, slot: c.pend.slot, status: "proposed" };
    addTimeline(c, replyAt, "agent", "outcome.proposed", { action: "reattempt", date: c.pend.date, slot: c.pend.slot });
    agentSay(c, replyAt, fill(S.confirmReattempt[lg], vars(c, { day, slot: SLOT_WORD[lg][c.pend.slot!] })), "REATTEMPT_CONFIRM", channel, yesChips(c));
    c.stage = "confirm_reattempt";
    setState(c, "CONFIRMING", replyAt);
  };
  const validateDate = (d: string) => {
    const valid = validReattemptDates(at);
    const inWindow = valid.includes(d) || new Date(d).getUTCDay() === 0;
    step.validation.push({ check: "date_window (today..+3 IST)", ok: inWindow, detail: d });
    const notSunday = new Date(d).getUTCDay() !== 0;
    step.validation.push({ check: "not_sunday", ok: notSunday });
    return valid.includes(d);
  };

  switch (stage) {
    case "day":
    case "slot": {
      if (date && !validateDate(date)) {
        askDay();
        break;
      }
      if (date) c.pend.date = date;
      if (slot) {
        c.pend.slot = slot;
        step.validation.push({ check: "slot_enum", ok: true, detail: slot });
      }
      if (c.pend.date && c.pend.slot) confirmReattempt();
      else if (c.pend.date) {
        step.decision = "ASK";
        step.template_id = "ASK_SLOT";
        agentSay(c, replyAt, fill(S.askSlot[lg], { day: formatDay(c.pend.date, c.summary.language) }), "ASK_SLOT", channel, slotChips(c));
        c.stage = "slot";
        setState(c, "COLLECTING", replyAt);
      } else askDay();
      break;
    }
    case "confirm_reattempt":
    case "confirm_address":
    case "confirm_prepaid":
    case "confirm_rto": {
      if (isYes) {
        intents.push("affirm");
        step.decision = "WRITE";
        if (c.summary.outcome) c.summary.outcome.status = "confirmed";
        addTimeline(c, replyAt, "customer", "outcome.confirmed", { action: c.summary.outcome?.action });
        const action = c.summary.outcome?.action ?? "none";
        const payload: Record<string, unknown> =
          action === "reattempt"
            ? { date: c.pend.date, slot: c.pend.slot }
            : action === "address_update"
              ? { ...c.pend.addr, city: c.city }
              : action === "rto"
                ? { reason: "customer_declined" }
                : {};
        step.validation.push({ check: "allowed_action (brand)", ok: true, detail: action });
        setState(c, "WRITING", replyAt);
        const { write, tmsCalls } = performWrite(c, action, payload, replyAt);
        step.tms_calls = tmsCalls;
        const doneAt = new Date(replyAt.getTime() + 9500);
        if (write.status === "AWAITING_APPROVAL") {
          step.template_id = "WRITE_AWAITING_APPROVAL";
        } else if (action === "reattempt") {
          step.template_id = "REATTEMPT_DONE";
          agentSay(c, doneAt, fill(S.doneReattempt[lg], vars(c, { day: formatDay(c.pend.date!, c.summary.language), slot: SLOT_WORD[lg][c.pend.slot!] })), "REATTEMPT_DONE", channel);
        } else if (action === "address_update") {
          step.template_id = "ADDRESS_DONE";
          agentSay(c, doneAt, S.doneAddress[lg], "ADDRESS_DONE", channel);
        } else if (action === "prepaid") {
          step.template_id = "PREPAID_LINK";
          const url = `https://pay.example.test/l/${c.summary.awb.toLowerCase()}`;
          c.summary.outcome!.payment_link = url;
          agentSay(c, doneAt, S.donePrepaid[lg], "PREPAID_LINK", channel, undefined, { type: "payment_link", url, amount_inr: c.summary.cod_amount });
        } else if (action === "rto") {
          step.template_id = "RTO_DONE";
          agentSay(c, doneAt, fill(S.doneRto[lg], vars(c)), "RTO_DONE", channel);
        }
        c.stage = "done";
      } else if (isNo) {
        intents.push("correct");
        c.pend = {};
        if (stage === "confirm_address") {
          step.decision = "ASK";
          step.template_id = "ASK_ADDRESS";
          agentSay(c, replyAt, S.askAddress[lg], "ASK_ADDRESS", channel);
          c.stage = "address";
          setState(c, "COLLECTING", replyAt);
        } else askDay();
      } else if (date || slot) {
        if (date && validateDate(date)) c.pend.date = date;
        if (slot) c.pend.slot = slot;
        if (c.pend.date && c.pend.slot) confirmReattempt();
        else askDay();
      } else {
        c.clarifications += 1;
        step.decision = "ASK";
        step.template_id = "CLARIFY_YES_NO";
        agentSay(c, replyAt, c.messages.filter((m) => m.direction === "out").at(-1)?.text ?? "", "CLARIFY_YES_NO", channel, yesChips(c));
      }
      break;
    }
    case "address": {
      const pin = t.match(/\b(\d{5,7})\b/);
      if (pin && pin[1].length === 5) {
        step.validation.push({ check: "pincode_format", ok: false, detail: `${pin[1]} has 5 digits` });
        step.decision = "ASK";
        step.template_id = "PINCODE_INVALID";
        agentSay(c, replyAt, S.pincode5[lg], "PINCODE_INVALID", channel);
        setState(c, "COLLECTING", replyAt);
      } else if (pin && pin[1].length === 6) {
        step.validation.push({ check: "pincode_format", ok: true, detail: pin[1] });
        step.validation.push({ check: "pincode_serviceable (TMS)", ok: true });
        step.tms_calls.push({ method: "GET", path: `/v1/pincodes/${pin[1]}`, status: 200, attempt: 1 });
        const parts = text.split(/[,،]/).map((s) => s.trim()).filter(Boolean);
        const lmIdx = parts.findIndex((p) => /near|ke paas|के पास|அருகில்|landmark/i.test(p));
        const line1 = parts.slice(0, lmIdx === -1 ? Math.max(1, parts.length - 1) : lmIdx).join(", ").replace(pin[1], "").trim();
        const landmark = lmIdx === -1 ? "" : parts[lmIdx];
        step.rules.address = { line1: maskText(c, line1), landmark, pincode: pin[1] };
        c.pend.addr = { line1, landmark, pincode: pin[1] };
        c.summary.outcome = { action: "address_update", line1, landmark, pincode: pin[1], city: c.city, status: "proposed" };
        addTimeline(c, replyAt, "agent", "outcome.proposed", { action: "address_update", pincode: pin[1] });
        step.decision = "CONFIRM";
        step.template_id = "ADDRESS_CONFIRM";
        agentSay(c, replyAt, fill(S.confirmAddress[lg], { addr: [line1, landmark, pin[1]].filter(Boolean).join(", ") }), "ADDRESS_CONFIRM", channel, yesChips(c));
        c.stage = "confirm_address";
        setState(c, "CONFIRMING", replyAt);
      } else {
        step.decision = "ASK";
        step.template_id = "ASK_ADDRESS";
        agentSay(c, replyAt, S.askAddress[lg], "ASK_ADDRESS", channel);
        setState(c, "COLLECTING", replyAt);
      }
      break;
    }
    case "choice": {
      if (chip?.kind === "pay" || has(t, W.pay)) {
        intents.push("wants_prepaid");
        c.summary.outcome = { action: "prepaid", status: "proposed" };
        step.decision = "CONFIRM";
        step.template_id = "PREPAID_CONFIRM";
        agentSay(c, replyAt, fill(S.confirmPrepaid[lg], vars(c)), "PREPAID_CONFIRM", channel, yesChips(c));
        c.stage = "confirm_prepaid";
        setState(c, "CONFIRMING", replyAt);
      } else if (chip?.kind === "return" || has(t, W.ret)) {
        intents.push("wants_return");
        c.summary.outcome = { action: "rto", status: "proposed" };
        step.decision = "CONFIRM";
        step.template_id = "RTO_CONFIRM";
        agentSay(c, replyAt, fill(S.confirmRto[lg], vars(c)), "RTO_CONFIRM", channel, yesChips(c));
        c.stage = "confirm_rto";
        setState(c, "CONFIRMING", replyAt);
      } else if (chip?.kind === "cash" || chip?.kind === "deliver" || has(t, [...W.cash, ...W.deliver]) || date) {
        intents.push("wants_delivery");
        if (date && validateDate(date)) {
          c.pend.date = date;
          if (slot) c.pend.slot = slot;
          if (slot) confirmReattempt();
          else {
            agentSay(c, replyAt, fill(S.askSlot[lg], { day: formatDay(date, c.summary.language) }), "ASK_SLOT", channel, slotChips(c));
            c.stage = "slot";
            setState(c, "COLLECTING", replyAt);
          }
        } else askDay();
      } else {
        c.clarifications += 1;
        step.decision = "ASK";
        step.template_id = "REPEAT_OPEN_QUESTION";
        agentSay(c, replyAt, c.messages.find((m) => m.direction === "out")?.text ?? "", "REPEAT_OPEN_QUESTION", channel, openerChips(c, at));
      }
      break;
    }
    case "done": {
      step.decision = "CLOSE";
      step.template_id = "ALREADY_DONE";
      agentSay(c, replyAt, fill(S.closed[lg], vars(c)), "ALREADY_DONE", channel);
      break;
    }
  }
  if (c.clarifications >= 2 && c.summary.state !== "RESOLVED") {
    setState(c, "HANDED_TO_OPS", replyAt);
    setFlag(c, "needs_human", true);
    c.handoff = makeHandoff(c, "Two clarifications failed.");
  }
  c.trace.push(step);
  publish(c);
  return c.messages.slice(before);
}

function openerChips(c: MockConv, now: Date) {
  const lg = lang4(c);
  switch (c.summary.reason_code) {
    case "CUSTOMER_NOT_REACHABLE":
    case "FUTURE_DELIVERY_REQUESTED":
      return dayChips(c, now);
    case "COD_NOT_READY":
      return [
        { label: CHIP.payOnline[lg], meaning: { kind: "pay" } as ChipMeaning },
        { label: CHIP.cashLater[lg], meaning: { kind: "cash" } as ChipMeaning },
      ];
    case "CUSTOMER_REFUSED":
      return [
        { label: CHIP.deliver[lg], meaning: { kind: "deliver" } as ChipMeaning },
        { label: CHIP.returnIt[lg], meaning: { kind: "return" } as ChipMeaning },
        { label: CHIP.human[lg], meaning: { kind: "human" } as ChipMeaning },
      ];
    case "ADDRESS_ISSUE":
      return [];
  }
}

export function makeHandoff(c: MockConv, why: string): Handoff {
  const lastIn = [...c.messages].reverse().find((m) => m.direction === "in");
  const lg = lang4(c);
  const suggested: Record<L4, string> = {
    en: `Hi ${c.customer_name.split(" ")[0]}, I'm from the Dellivery team. I can book a re-delivery for you. Which day works?`,
    hinglish: `Namaste ${c.customer_name.split(" ")[0]}, main Dellivery team se hoon. Main aapke liye dobara delivery book kar sakta hoon. Kaun sa din theek rahega?`,
    hi: `नमस्ते ${c.customer_name.split(" ")[0]}, मैं डेलिवरी टीम से हूँ। मैं आपके लिए दोबारा डिलीवरी बुक कर सकता हूँ। कौन सा दिन ठीक रहेगा?`,
    ta: `வணக்கம் ${c.customer_name.split(" ")[0]}, நான் Dellivery குழுவிலிருந்து. உங்களுக்கு மீண்டும் டெலிவரி ஏற்பாடு செய்யலாம். எந்த நாள் வசதி?`,
  };
  return {
    summary: [
      `${c.summary.reason_code.replaceAll("_", " ").toLowerCase()} · attempt ${c.summary.attempt_no} · ₹${c.summary.cod_amount} COD · ${c.summary.language}`,
      lastIn ? `Customer said: "${maskText(c, lastIn.text).slice(0, 90)}"` : "Customer has not replied (reminder sent).",
      `Blocked: ${why}`,
    ].join("\n"),
    suggested_reply: suggested[lg],
    source: "record",
  };
}

// ---------- ops actions ----------

export function opsSay(c: MockConv, user: string, text: string, at = new Date()): Message {
  return addMessage(
    c,
    { direction: "out", sender: "ops", sender_name: user, text, language: c.summary.language, channel: "webchat" },
    at,
  );
}

export function startConversation(c: MockConv, at: Date) {
  c.summary.opened_at = iso(at);
  addTimeline(c, at, "agent", "conversation.started", { reason: c.summary.reason_code });
  const lg = lang4(c);
  agentSay(c, at, fill(OPENERS[c.summary.reason_code][lg], vars(c)), `OPENER_${c.summary.reason_code}`, "webchat", openerChips(c, at));
  c.stage =
    c.summary.reason_code === "ADDRESS_ISSUE"
      ? "address"
      : c.summary.reason_code === "COD_NOT_READY" || c.summary.reason_code === "CUSTOMER_REFUSED"
        ? "choice"
        : "day";
  setState(c, "OPENED", at);
}

export function callGreeting(c: MockConv): string {
  return fill(S.callGreeting[lang4(c)], vars(c));
}
export function callBye(c: MockConv): string {
  return S.callBye[lang4(c)];
}

// ---------- seeding ----------

/** Requested starts that have not run yet. */
export const starting = new Set<string>();

const RESCUE_ODDS: Record<ReasonCode, number> = {
  FUTURE_DELIVERY_REQUESTED: 0.75,
  ADDRESS_ISSUE: 0.6,
  COD_NOT_READY: 0.6,
  CUSTOMER_NOT_REACHABLE: 0.55,
  CUSTOMER_REFUSED: 0.25,
};

function isNight(at: Date) {
  const h = new Date(at.getTime() + 330 * 60_000).getUTCHours();
  return h >= 22 || h < 6;
}

function makeConv(i: number, now: Date): MockConv {
  const reason = REASONS[i % 5];
  const cityInfo = CITIES[(i * 4 + Math.floor(i / 7)) % CITIES.length];
  const langs: Lang[] = cityInfo.south ? ["ta", "en", "ta", "tanglish"] : ["hi", "hinglish", "en", "hinglish"];
  const language = langs[Math.floor(i / 5) % langs.length];
  const brand = BRANDS[(i * 3 + 2) % BRANDS.length];
  const id = `c-${1001 + i}`;
  const awb = `DLV46F8${String(900100 + i * 37).padStart(7, "0")}`;
  const cod = [299, 499, 799, 1199, 1499, 2299, 3499, 5499][(i * 5) % 8];
  const attemptedAt = new Date(now.getTime() - (2 + ((i * 97) % 1100)) * 60_000);
  const name = `${FIRST[i % FIRST.length]} ${LAST[(i * 3) % LAST.length]}`;
  const phoneTail = String(i % 100).padStart(2, "0");
  const attempt = 1 + (i % 3 === 0 ? 1 : 0);
  const at = iso(attemptedAt);
  const night = isNight(attemptedAt);
  const summary: ConversationSummary = {
    id,
    ndr_event_id: id,
    // Derived like the server does, so they are right after every state change.
    get view(): QueueView {
      if (this.queue) return "waiting";
      if (["RESOLVED", "CLOSED", "CLOSED_ABUSE", "OPTED_OUT"].includes(this.state)) return "done";
      const blocked = this.state === "HANDED_TO_OPS" || this.flags.includes("needs_human") || this.flags.includes("awaiting_approval");
      return this.owner === "agent" && blocked ? "needs_human" : "in_progress";
    },
    get queue(): QueueRow | undefined {
      if (this.state !== "QUEUED") return undefined;
      return { contact_at: at, source: "poll", ghost_signals: night ? ["night_attempt"] : [], language_known: i % 4 !== 0, starting: starting.has(id), start_failed: false };
    },
    awb,
    brand,
    reason_code: reason,
    courier_remark: REMARKS[reason][i % REMARKS[reason].length],
    language,
    state: "QUEUED",
    owner: "agent",
    outcome: null,
    cod_amount: cod,
    attempt_no: attempt,
    priority: 0,
    priority_factors: { cod_inr: cod, rescue_odds: RESCUE_ODDS[reason], attempt_weight: attempt === 2 ? 1.17 : 1 },
    flags: [],
    attempted_at: at,
    opened_at: null,
    last_message_at: null,
    last_message_preview: null,
    sla_due_at: null,
    resolved_at: null,
    chat_url: `/c/${id}?t=demo-${id}`,
  };
  const f = summary.priority_factors!;
  summary.priority = Math.round(f.cod_inr * f.rescue_odds * f.attempt_weight * 100) / 100;
  if (cod > 3000) summary.flags.push("high_value");
  return {
    summary,
    customer_name: name,
    phone_masked: `98XXXXXX${phoneTail}`,
    address: `House ${10 + (i % 80)}, Test Colony, ${cityInfo.city} ${cityInfo.pin}`,
    items: ITEMS[brand][i % 3],
    city: cityInfo.city,
    messages: [],
    timeline: [],
    tms_timeline: [
      { at: iso(new Date(attemptedAt.getTime() - 6 * 3600_000)), event: "OUT_FOR_DELIVERY", detail: "Runsheet assigned" },
      {
        at: iso(attemptedAt),
        event: "NDR",
        detail: `${reason}: ${REMARKS[reason][i % REMARKS[reason].length]}${night ? " (logged at night)" : ""}`,
      },
    ],
    writes: [],
    trace: [],
    handoff: null,
    stage: "day",
    pend: {},
    chipMap: {},
    token: `demo-${id}`,
    clarifications: 0,
    reconcileNext: false,
  };
}

type Plan = "queued" | "opened" | "reminded" | "collecting" | "confirming" | "resolved" | "pending" | "handed" | "human" | "optout" | "abuse";
const PLAN: Plan[] = [
  "resolved", "collecting", "opened", "confirming", "resolved", "handed", "reminded", "resolved", "queued", "human",
  "pending", "resolved", "opened", "optout", "collecting", "resolved", "confirming", "abuse", "opened", "resolved",
];

function playCustomer(c: MockConv, t: Date, text: string): Date {
  customerTurn(c, text, t);
  return new Date(t.getTime() + 60_000 + Math.floor(rand() * 240_000));
}

function seedOne(i: number, now: Date) {
  const c = makeConv(i, now);
  const plan: Plan = i < 6 ? (["resolved", "collecting", "human", "resolved", "pending", "resolved"] as Plan[])[i] : PLAN[i % PLAN.length];
  const at0 = new Date(c.summary.attempted_at);
  const slaMin = 30 + ((i * 41) % 200) - 60;
  c.summary.sla_due_at = iso(new Date(now.getTime() + slaMin * 60_000));
  addTimeline(c, at0, "system", "ndr.received", { reason: c.summary.reason_code, attempt_no: c.summary.attempt_no });
  addTimeline(c, new Date(at0.getTime() + 1000), "system", "ndr.prioritised", { priority: c.summary.priority });
  db.convs.set(c.summary.id, c);
  db.order.push(c.summary.id);
  if (plan === "queued") return;
  let t = new Date(at0.getTime() + 3 * 60_000);
  startConversation(c, t);
  t = new Date(t.getTime() + 4 * 60_000 + Math.floor(rand() * 600_000));
  if (t > now) t = new Date(now.getTime() - 60_000);
  const lg = lang4(c);
  const reply = SAMPLE_REPLY[c.summary.reason_code][lg];
  if (i === 0) c.reconcileNext = true;
  switch (plan) {
    case "opened":
      return;
    case "reminded":
    case "handed": {
      agentSay(c, t, `${c.customer_name.split(" ")[0]}, ${OPENERS[c.summary.reason_code][lg].split(".").slice(-3, -1).join(".").trim()}.`, "REMINDER", "webchat");
      addTimeline(c, t, "agent", "reminder.sent", {});
      setState(c, "REMINDED", t);
      if (plan === "handed") {
        setState(c, "HANDED_TO_OPS", new Date(t.getTime() + 3600_000 > now.getTime() ? now.getTime() - 1000 : t.getTime() + 3600_000));
        setFlag(c, "needs_human", true);
        c.handoff = makeHandoff(c, "No reply after reminder.");
        addTimeline(c, t, "agent", "handoff.ops", { reason: "silence" });
      }
      return;
    }
    case "optout":
      playCustomer(c, t, "STOP");
      return;
    case "abuse":
      customerTurn(c, lg === "ta" ? "முட்டாள் சேவை" : lg === "hi" ? "बेकार सर्विस, बकवास" : "useless idiots", t);
      setState(c, "CLOSED_ABUSE", t);
      setFlag(c, "abuse", true);
      return;
    case "human": {
      t = playCustomer(c, t, CHIP.human[lg]);
      c.summary.owner = "human";
      setState(c, "HUMAN", t);
      setFlag(c, "needs_human", false);
      addTimeline(c, t, "ops:fatima", "takeover.started", {});
      opsSay(c, "fatima", c.handoff?.suggested_reply ?? "Hi, how can I help?", new Date(t.getTime() + 30_000));
      return;
    }
  }
  // flows that progress through the playbook
  t = playCustomer(c, t, reply);
  const fin = plan === "resolved" || plan === "pending" || plan === "confirming";
  if (!fin) return;
  const r = c.summary.reason_code;
  if (r === "ADDRESS_ISSUE" && c.stage === "address") {
    const fixed = reply.replace(/\b(\d{5})\b/, (m) => (m.startsWith("6") ? "600040" : "110092"));
    t = playCustomer(c, t, fixed);
  } else if (r === "CUSTOMER_REFUSED") {
    t = playCustomer(c, t, i % 2 ? CHIP.returnIt[lg] : CHIP.deliver[lg]);
  } else if (r === "COD_NOT_READY" && c.stage === "choice") {
    t = playCustomer(c, t, CHIP.payOnline[lg]);
  }
  if (c.stage === "day") {
    const chip = Object.entries(c.chipMap).find(([, m]) => m.kind === "day")?.[0];
    if (chip) t = playCustomer(c, t, chip);
  }
  if (c.stage === "slot") {
    const chip = Object.entries(c.chipMap).find(([, m]) => m.kind === "slot")?.[0];
    if (chip) t = playCustomer(c, t, chip);
  }
  if (plan === "confirming") return;
  if (plan === "pending") {
    const yes = CHIP.yes[lg];
    const inMsgAt = t;
    customerTurn(c, yes, inMsgAt);
    // replace the successful write with a pending one for the demo
    const w = c.writes.at(-1);
    if (w && w.status !== "AWAITING_APPROVAL") {
      w.status = "PENDING";
      w.attempts = 3;
      w.last_error = "503 Service Unavailable x3; reconciler will read back";
      c.tms_timeline.pop();
      setState(c, "PENDING_TMS", inMsgAt);
      setFlag(c, "tms_pending", true);
      if (c.summary.outcome) c.summary.outcome.status = "pending_tms";
      c.summary.resolved_at = null;
      c.messages = c.messages.filter((m) => !m.template_id?.endsWith("_DONE") && m.template_id !== "PREPAID_LINK");
    }
    return;
  }
  playCustomer(c, t, CHIP.yes[lg]);
}

function seedBrands() {
  const mk = (brand: string, autonomy: BrandConfig["autonomy"], tone: BrandConfig["tone"]): BrandConfig => ({
    brand,
    tone,
    languages: ["en", "hinglish", "hi", "ta"],
    allowed_actions: ["reattempt", "address_update", "prepaid", "rto"],
    autonomy,
    reminder_delay_s: 0,
    handoff_delay_s: 0,
    quiet_hours: { start: "21:00", end: "08:00" },
    max_amendments: 1,
    escalate_if_cod_above: 5000,
    ops_contact: "Dellivery support desk",
    forbidden_phrases: ["guaranteed", "free"],
    agent_enabled: true,
  });
  db.brands.set("Kumkum Naturals", mk("Kumkum Naturals", "auto", "warm"));
  db.brands.set("UrbanThread", { ...mk("UrbanThread", "approve_writes", "crisp"), escalate_if_cod_above: 3000 });
  db.brands.set("ChaiCraft", mk("ChaiCraft", "auto", "warm"));
  db.brands.set("PixelPhones", { ...mk("PixelPhones", "auto", "formal"), allowed_actions: ["reattempt", "address_update", "rto"] });
}

function seedInsights(): Insights {
  const by_hour = Array.from({ length: 24 }, (_, hour) => {
    const night = hour >= 22 || hour < 6;
    const ndrs = Math.round((night ? 38 : hour >= 10 && hour <= 19 ? 70 : 30) + rand() * 25);
    const disputed = Math.round(ndrs * (night ? 0.42 : 0.08) + rand() * 3);
    const replied = Math.round(ndrs * 0.8);
    return { hour, ndrs, replied, disputed: Math.min(disputed, replied) };
  });
  const sum = (hs: typeof by_hour, k: "replied" | "disputed") => hs.reduce((n, h) => n + h[k], 0);
  return {
    ghost: {
      finding: `${sum(by_hour, "disputed")} of ${sum(by_hour, "replied")} customers who replied disputed the attempt.`,
      by_hour,
      by_pincode: [
        { pincode: "110092", city: "Delhi", ndrs: 64, night_share: 0.47, replied: 51, disputed: 21 },
        { pincode: "600040", city: "Chennai", ndrs: 51, night_share: 0.39, replied: 41, disputed: 14 },
        { pincode: "226010", city: "Lucknow", ndrs: 38, night_share: 0.33, replied: 30, disputed: 9 },
        { pincode: "641002", city: "Coimbatore", ndrs: 29, night_share: 0.21, replied: 23, disputed: 4 },
        { pincode: "302017", city: "Jaipur", ndrs: 27, night_share: 0.18, replied: 22, disputed: 3 },
        { pincode: "800001", city: "Patna", ndrs: 24, night_share: 0.52, replied: 19, disputed: 10 },
      ],
    },
    address_hotspots: [
      { pincode: "800001", city: "Patna", address_ndrs: 42, landmark_needed: 31 },
      { pincode: "625001", city: "Madurai", address_ndrs: 33, landmark_needed: 22 },
      { pincode: "226010", city: "Lucknow", address_ndrs: 25, landmark_needed: 12 },
      { pincode: "110092", city: "Delhi", address_ndrs: 19, landmark_needed: 6 },
    ],
    recommendations: [
      {
        title: "Ask for a landmark at checkout for Kumkum Naturals in Patna",
        detail: "74% of address NDRs in 800001 were resolved only after the customer added a landmark.",
        impact_inr: 18375,
        shipments: 105,
      },
      {
        title: "Raise night-time attempts with the courier partner for 110092",
        detail: "47% of attempts in this pincode were logged between 22:00 and 06:00; 1 in 3 customers disputed them.",
        impact_inr: 26250,
        shipments: 150,
      },
      {
        title: "Nudge prepaid for COD orders above ₹1,200",
        detail: "COD-not-ready NDRs cluster above ₹1,200; prepaid switch rate in chat is 38%.",
        impact_inr: 9800,
        shipments: 56,
      },
    ],
  };
}

export function seed(now = new Date(), count = 240) {
  if (db.convs.size) return;
  seedBrands();
  db.settings = {
    agent_enabled: true,
    killed_brands: [],
    chaos: { enabled: false, p500: 0.1, p_lost_response: 0.2, p429: 0.05, latency_ms: 300 },
    eval_hooks: true,
    llm: {
      mode: "fallback",
      provider: "gemini",
      model: "gemini-3.1-flash-lite",
      prices: [{ provider: "gemini", model: "gemini-3.1-flash-lite", input_inr: 23.225, cached_input_inr: 2.3225, output_inr: 139.35 }],
    },
    reminder_delay_s: 7200,
    handoff_delay_s: 14400,
    rto_cost_inr: 175,
    msg_cost_inr: 0.136,
  };
  db.resilience = {
    keys: [
      { key_fp: "k_7f3a…e21", tokens: 3, burst: 3, rpm: 24, waiting: { p0: 0, p1: 1, p2: 3 }, paused_until: null, breaker: "closed" },
      { key_fp: "k_19c2…b04", tokens: 3, burst: 3, rpm: 24, waiting: { p0: 0, p1: 0, p2: 0 }, paused_until: null, breaker: "closed" },
    ],
    calls: { total: 1284, by_status: { "200": 1192, "201": 41, "409": 12, "429": 23, "500": 9, "503": 7 }, retries: 39 },
    writes: { succeeded: 0, reconciled: 0, pending: 0, rejected: 1, duplicates_prevented: 0 },
    recent: [],
    chaos: { enabled: false, p500: 0.1, p_lost_response: 0.2, p429: 0.05, latency_ms: 300 },
  };
  db.insights = seedInsights();
  for (let i = 0; i < count; i++) seedOne(i, now);
  // One drift example: we wrote a re-attempt, the TMS hub later says RTO.
  const drift = db.convs.get("c-1008");
  if (drift?.summary.outcome?.status === "written" && drift.summary.outcome.action === "reattempt") {
    drift.tms_timeline.push({ at: iso(new Date(now.getTime() - 60_000)), event: "RTO_CONFIRMED", detail: "Hub marked RTO manually" });
  }
  db.resilience.chaos = db.settings.chaos;
}

// ---------- read models ----------

export function detailOf(c: MockConv): ConversationDetail {
  return {
    conversation: {
      ...c.summary,
      customer_name: c.customer_name,
      phone_masked: c.phone_masked,
      address: c.address,
      items: c.items,
    },
    messages: [...c.messages],
    timeline: [...c.timeline],
    writes: c.writes.map((w) => ({ ...w })),
    trace: [...c.trace],
  };
}

export function chatViewOf(c: MockConv) {
  return {
    conversation: {
      id: c.summary.id,
      brand: c.summary.brand,
      item: c.items,
      cod_amount: c.summary.cod_amount,
      language: c.summary.language,
      state: c.summary.state,
    },
    messages: c.messages.filter((m) => m.channel !== "eval"),
  };
}
