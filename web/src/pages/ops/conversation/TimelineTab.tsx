import { format, isSameDay } from "date-fns";
import { Fragment } from "react";
import { AlertTriangle, Bot, Cog, Headset, Loader2, RefreshCw, Server, User } from "lucide-react";
import type { ConversationDetail, OutcomeAction, TmsTimeline } from "@/api/types";
import { byTime } from "@/api/cache";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// Event names observed on the Dellivery sandbox (internal/tms/testdata/fixtures).
// Address updates and opt-outs were not seen to add a timeline event, so they
// are checked from shipment state on the backend rather than here.
const EXPECTED_TMS: Partial<Record<OutcomeAction, string>> = {
  reattempt: "REATTEMPT_SCHEDULED",
  prepaid: "PAYMENT_LINK_SENT",
  rto: "RTO_CONFIRMED",
};
const NEUTRAL_TMS = new Set(["NDR", "OUT_FOR_DELIVERY", "PICKED_UP", "IN_TRANSIT"]);
// What the courier does after a booking is its result, not a contradiction.
const COURIER_RESULT = new Set(["DELIVERED", "DELIVERY_FAILED"]);

interface Row {
  key: string;
  at: string;
  source: "local" | "tms";
  actor: string;
  type: string;
  detail: string;
  drift?: boolean;
}

/**
 * TMS drift: we wrote outcome X but the TMS's latest meaningful event says
 * something else (or nothing). Only judged on a history read after the
 * write: a TMS that did not answer is not evidence of drift.
 */
export function detectDrift(d: ConversationDetail, tms: TmsTimeline | undefined): { drift: boolean; expected?: string; actual?: string } {
  const o = d.conversation.outcome;
  if (!o || o.status !== "written" || !tms?.read_at || tms.stale) return { drift: false };
  const expected = EXPECTED_TMS[o.action];
  if (!expected) return { drift: false };
  const written = d.writes.filter((w) => w.action === o.action).at(-1);
  if (written && Date.parse(tms.read_at) < Date.parse(written.updated_at)) return { drift: false };
  const booked = tms.entries.findLastIndex((e) => e.event === expected);
  const meaningful = tms.entries.filter((e, i) => !NEUTRAL_TMS.has(e.event) && !(booked >= 0 && i > booked && COURIER_RESULT.has(e.event)));
  const actual = meaningful.at(-1)?.event;
  return { drift: actual !== expected, expected, actual };
}

export function mergeTimeline(d: ConversationDetail, tms: TmsTimeline | undefined): Row[] {
  const drift = detectDrift(d, tms);
  const rows: Row[] = [
    ...d.timeline.map((e) => ({
      key: `l-${e.id}`,
      at: e.at,
      source: "local" as const,
      actor: e.actor,
      type: e.type,
      detail: Object.entries(e.payload)
        .filter(([, v]) => v !== undefined && v !== null && v !== "")
        .map(([k, v]) => `${k}=${typeof v === "object" ? JSON.stringify(v) : String(v)}`)
        .join(" · "),
    })),
    ...(tms?.entries ?? []).map((e, i) => ({
      key: `t-${i}`,
      at: e.at,
      source: "tms" as const,
      actor: "tms",
      type: e.event,
      detail: e.detail,
      drift: drift.drift && !NEUTRAL_TMS.has(e.event) && e.event !== drift.expected,
    })),
  ];
  return rows.sort((a, b) => byTime(a.at, b.at));
}

function ActorIcon({ actor }: { actor: string }) {
  const cls = "size-3.5";
  if (actor === "agent") return <Bot className={cls} aria-label="agent" />;
  if (actor === "customer") return <User className={cls} aria-label="customer" />;
  if (actor === "tms") return <Server className={cls} aria-label="TMS" />;
  if (actor.startsWith("ops")) return <Headset className={cls} aria-label={actor} />;
  return <Cog className={cls} aria-label="system" />;
}

/** Whether the TMS rows below are there, on their way, or missing. */
function TmsStatus({ tms, loading, onRetry }: { tms: TmsTimeline | undefined; loading: boolean; onRetry: () => void }) {
  if (!tms || tms.stale) {
    const text = loading
      ? "Reading the shipment's history from the TMS…"
      : tms?.read_at
        ? `The TMS is not answering. Its entries below are from ${format(new Date(tms.read_at), "HH:mm:ss")}.`
        : "The TMS is not answering, so its entries are missing below.";
    return (
      <div role="status" className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-muted px-2.5 py-1.5 text-xs text-muted-foreground">
        {loading ? <Loader2 className="size-3.5 animate-spin" aria-hidden /> : null}
        {text}
        {loading ? null : (
          <Button size="sm" variant="ghost" className="ml-auto h-7" onClick={onRetry}>
            <RefreshCw /> Try again
          </Button>
        )}
      </div>
    );
  }
  return null;
}

export function TimelineTab({ detail, tms, loading, onRetry }: { detail: ConversationDetail; tms: TmsTimeline | undefined; loading: boolean; onRetry: () => void }) {
  const rows = mergeTimeline(detail, tms);
  const drift = detectDrift(detail, tms);
  return (
    <div className="flex flex-col gap-2">
      <TmsStatus tms={tms} loading={loading} onRetry={onRetry} />
      {drift.drift ? (
        <div role="alert" className="flex items-start gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs text-amber-900 dark:text-amber-200">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden />
          <span>
            TMS drift: after our write we expect <b>{drift.expected}</b>, but the latest entry in the TMS is <b>{drift.actual ?? "none"}</b>. Check the shipment in the TMS before promising the customer anything.
          </span>
        </div>
      ) : null}
      <ol className="relative flex flex-col">
        {rows.map((r, i) => (
          <Fragment key={r.key}>
          {i === 0 || !isSameDay(new Date(rows[i - 1].at), new Date(r.at)) ? (
            <li className="mt-1 pl-2.5 text-[11px] font-semibold text-muted-foreground first:mt-0">{format(new Date(r.at), "EEE d MMM")}</li>
          ) : null}
          <li
            className={cn(
              "grid grid-cols-[3.5rem_1.5rem_1fr] items-start gap-2 border-l-2 py-1.5 pl-2 text-xs",
              r.source === "tms" ? "border-l-sky-500" : "border-l-transparent",
              r.drift && "rounded-r bg-amber-500/15",
            )}
          >
            <time className="font-mono text-muted-foreground" dateTime={r.at}>
              {format(new Date(r.at), "HH:mm:ss")}
            </time>
            <span className={cn("grid size-6 place-items-center rounded-full", r.source === "tms" ? "bg-sky-500/15 text-sky-700 dark:text-sky-300" : "bg-muted text-muted-foreground")}>
              <ActorIcon actor={r.actor} />
            </span>
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className={cn("font-mono font-medium", r.type.includes("failed") || r.type.includes("ambiguous") ? "text-amber-700 dark:text-amber-400" : "")}>{r.type}</span>
                <span className="text-muted-foreground">{r.source === "tms" ? "TMS" : r.actor}</span>
                {r.drift ? <span className="rounded bg-amber-500/30 px-1 text-[10px] font-semibold">DRIFT</span> : null}
              </div>
              {r.detail ? <div className="break-words text-muted-foreground">{r.detail}</div> : null}
            </div>
          </li>
          </Fragment>
        ))}
      </ol>
    </div>
  );
}
