import type { ConvState, Flag, Lang, OutcomeAction, ReasonCode } from "@/api/types";

export const LANG_LABEL: Record<Lang, string> = {
  en: "English",
  hinglish: "Hinglish",
  hi: "हिन्दी",
  ta: "தமிழ்",
  tanglish: "Tanglish",
};
export const LANG_SHORT: Record<Lang, string> = { en: "EN", hinglish: "HING", hi: "HI", ta: "TA", tanglish: "TANG" };
export const LANGS: Lang[] = ["en", "hinglish", "hi", "ta", "tanglish"];

export const REASON_LABEL: Record<ReasonCode, string> = {
  CUSTOMER_NOT_REACHABLE: "Not reachable",
  ADDRESS_ISSUE: "Address issue",
  FUTURE_DELIVERY_REQUESTED: "Future delivery",
  CUSTOMER_REFUSED: "Refused",
  COD_NOT_READY: "COD not ready",
};
export const REASONS = Object.keys(REASON_LABEL) as ReasonCode[];

export const STATES: ConvState[] = [
  "QUEUED", "OPENED", "COLLECTING", "CONFIRMING", "WRITING", "PENDING_TMS", "RESOLVED",
  "REMINDED", "HANDED_TO_OPS", "HUMAN", "CLOSED_ABUSE", "OPTED_OUT", "CLOSED",
];

/** Tailwind classes per state (bg + text), readable in both themes. */
export const STATE_TONE: Record<ConvState, string> = {
  QUEUED: "bg-slate-500/15 text-slate-700 dark:text-slate-300",
  OPENED: "bg-sky-500/15 text-sky-700 dark:text-sky-300",
  COLLECTING: "bg-blue-500/15 text-blue-700 dark:text-blue-300",
  CONFIRMING: "bg-indigo-500/15 text-indigo-700 dark:text-indigo-300",
  WRITING: "bg-violet-500/15 text-violet-700 dark:text-violet-300",
  PENDING_TMS: "bg-amber-500/20 text-amber-800 dark:text-amber-300",
  RESOLVED: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300",
  REMINDED: "bg-cyan-500/15 text-cyan-700 dark:text-cyan-300",
  HANDED_TO_OPS: "bg-orange-500/20 text-orange-800 dark:text-orange-300",
  HUMAN: "bg-fuchsia-500/15 text-fuchsia-700 dark:text-fuchsia-300",
  CLOSED_ABUSE: "bg-red-500/15 text-red-700 dark:text-red-300",
  OPTED_OUT: "bg-zinc-500/20 text-zinc-700 dark:text-zinc-300",
  CLOSED: "bg-zinc-500/15 text-zinc-600 dark:text-zinc-400",
};

export const FLAG_LABEL: Record<Flag, string> = {
  needs_human: "Needs human",
  tms_pending: "TMS pending",
  ghost_attempt: "Attempt disputed",
  opted_out: "Opted out",
  abuse: "Abuse",
  high_value: "High value",
  awaiting_approval: "Awaiting approval",
};
export const FLAGS = Object.keys(FLAG_LABEL) as Flag[];

export const OUTCOME_LABEL: Record<OutcomeAction, string> = {
  reattempt: "Re-attempt",
  address_update: "Address update",
  prepaid: "Prepaid",
  rto: "RTO",
  opt_out: "Opt-out",
  none: "None",
};

export const WRITE_TONE: Record<string, string> = {
  SUCCEEDED: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300",
  SUCCEEDED_RECONCILED: "bg-teal-500/15 text-teal-700 dark:text-teal-300",
  PENDING: "bg-amber-500/20 text-amber-800 dark:text-amber-300",
  AWAITING_APPROVAL: "bg-fuchsia-500/15 text-fuchsia-700 dark:text-fuchsia-300",
  REJECTED: "bg-red-500/15 text-red-700 dark:text-red-300",
};

export const SLOT_LABEL = { morning: "Morning", afternoon: "Afternoon", evening: "Evening" } as const;
