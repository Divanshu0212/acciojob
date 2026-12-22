// Everything the queue says about a row or a tab, derived from the data.
import type { ConversationFilters, ConversationSummary, PriorityFactors, QueueStatus, QueueView } from "@/api/types";
import { REASON_LABEL } from "@/lib/labels";
import { istDate } from "@/lib/dates";
import { formatINR, formatNumber } from "@/lib/utils";

export const TABS: { id: QueueView | ""; label: string }[] = [
  { id: "", label: "All" },
  { id: "waiting", label: "Waiting" },
  { id: "scheduled", label: "Scheduled" },
  { id: "in_progress", label: "In progress" },
  { id: "needs_human", label: "Needs human" },
  { id: "done", label: "Done" },
];

export const SAVED_VIEWS: { id: string; label: string; filters: () => ConversationFilters }[] = [
  { id: "pending_tms", label: "Pending TMS", filters: () => ({ flag: "tms_pending" }) },
  { id: "rescued_today", label: "Rescued today", filters: () => ({ outcome: "rescued", resolved_from: istDate(new Date()) }) },
  { id: "ghost", label: "Disputed attempts", filters: () => ({ flag: "ghost_attempt" }) },
];

export function tabCount(s: QueueStatus | undefined, tab: QueueView | ""): number | undefined {
  if (!s) return undefined;
  const c = s.counts;
  return tab ? c[tab] : c.waiting + c.scheduled + c.in_progress + c.needs_human + c.done;
}

const trim = (n: number) => String(Math.round(n * 100) / 100);

/** "₹1,649 × 75% × 1.17" */
export function factorsShort(f: PriorityFactors): string {
  return [formatINR(f.cod_inr), `${Math.round(f.rescue_odds * 100)}%`, ...(f.attempt_weight === 1 ? [] : [trim(f.attempt_weight)])].join(" × ");
}

export function factorsLong(s: ConversationSummary, f: PriorityFactors): string {
  const weight = f.attempt_weight === 1 ? "" : ` × ${trim(f.attempt_weight)} (attempt ${s.attempt_no})`;
  return `₹ at risk = ${formatINR(f.cod_inr)} COD × ${Math.round(f.rescue_odds * 100)}% estimated chance of rescue for “${REASON_LABEL[s.reason_code] ?? s.reason_code}”${weight}. The estimates are set by hand, not learned from outcomes. The queue is ordered by this number.`;
}

/** 35s, 12m, 5h, 3d */
export function formatAge(from: string, now: number): string {
  const s = Math.max(0, Math.round((now - Date.parse(from)) / 1000));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 48 * 3600) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

/** Signed countdown: 12:05, 3h 10m, 2d 4h; a minus sign means overdue. */
export function formatDue(due: string, now: number): string {
  const diff = Math.round((Date.parse(due) - now) / 1000);
  const abs = Math.abs(diff);
  const d = Math.floor(abs / 86400);
  const h = Math.floor(abs / 3600);
  const m = Math.floor((abs % 3600) / 60);
  const pad = (n: number) => String(n).padStart(2, "0");
  const txt = d >= 2 ? `${d}d ${h % 24}h` : h ? `${h}h ${pad(m)}m` : `${m}:${pad(abs % 60)}`;
  return diff < 0 ? `−${txt}` : txt;
}

export const istTime = (t: string) =>
  new Intl.DateTimeFormat("en-IN", { hour: "2-digit", minute: "2-digit", hour12: false, timeZone: "Asia/Kolkata" }).format(new Date(t));

const GHOST_TEXT: Record<string, (s: ConversationSummary) => string> = {
  night_attempt: (s) => `attempt logged at ${istTime(s.attempted_at)}, at night`,
  remark_mismatch: () => "remark does not fit the reason",
};

/** What the desk knows about an NDR nobody has contacted. */
export function waitingNote(s: ConversationSummary): string {
  const parts = [s.courier_remark ? `Courier: ${s.courier_remark}` : "No courier remark"];
  for (const g of s.queue?.ghost_signals ?? []) if (GHOST_TEXT[g]) parts.push(GHOST_TEXT[g](s));
  return parts.join(" · ");
}

const SKIP_TEXT: Record<string, string> = {
  closed_in_tms: "already closed in the TMS",
  opted_out: "opted out",
  not_found: "no longer in the TMS",
};

export function skippedText(skipped: Record<string, number>): string | null {
  const parts = Object.entries(skipped)
    .filter(([, n]) => n > 0)
    .map(([k, n]) => `${formatNumber(n)} ${SKIP_TEXT[k] ?? k.replaceAll("_", " ")}`);
  return parts.length ? `Left the queue without a message: ${parts.join(", ")}.` : null;
}

/** What happens to the waiting NDRs if nobody touches them. */
export function intakeText(s: QueueStatus): string {
  if (!s.intake.enabled || !s.window) return "NDR intake is off on this server, so new NDRs do not arrive here on their own.";
  const hours = s.window.hours.replace("-", "–");
  if (!s.intake.autostart) {
    return s.window.open
      ? "Automatic start is off: nobody is contacted until you start them."
      : `Outside contact hours (${hours} IST). Automatic start is off, so these wait for you after ${istTime(s.window.opens_at)}.`;
  }
  return s.window.open
    ? `The agent starts these from the top, up to ${s.intake.starts_per_min} a minute, between ${hours} IST.`
    : `Outside contact hours. The agent starts these from the top at ${istTime(s.window.opens_at)} IST, up to ${s.intake.starts_per_min} a minute.`;
}

export function emptyText(tab: QueueView | "", filtered: boolean, s: QueueStatus | undefined): string {
  if (filtered) return "No shipments match these filters.";
  switch (tab) {
    case "waiting":
      if (s && !s.intake.enabled) return "NDR intake is off on this server, so nothing is waiting.";
      return s && s.counts.scheduled > 0 ? "Nothing may be contacted right now. See Scheduled." : "Nobody is waiting: every open NDR has been contacted.";
    case "scheduled":
      return "Nothing is held back for contact hours.";
    case "in_progress":
      return "No open conversations.";
    case "needs_human":
      return "Nothing needs a person right now.";
    case "done":
      return "Nothing is finished yet.";
  }
  return "No shipments yet.";
}
