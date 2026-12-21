import { format } from "date-fns";
import { AlertTriangle, Bot, Cog, Headset, Server, User } from "lucide-react";
import type { ConversationDetail, OutcomeAction } from "@/api/types";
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

interface Row {
  key: string;
  at: string;
  source: "local" | "tms";
  actor: string;
  type: string;
  detail: string;
  drift?: boolean;
}

/** TMS drift: we wrote outcome X but the TMS's latest meaningful event says something else (or nothing). */
export function detectDrift(d: ConversationDetail): { drift: boolean; expected?: string; actual?: string } {
  const o = d.conversation.outcome;
  if (!o || o.status !== "written") return { drift: false };
  const expected = EXPECTED_TMS[o.action];
  if (!expected) return { drift: false };
  const meaningful = d.tms_timeline.filter((e) => !NEUTRAL_TMS.has(e.event));
  const actual = meaningful.at(-1)?.event;
  return { drift: actual !== expected, expected, actual };
}

export function mergeTimeline(d: ConversationDetail): Row[] {
  const drift = detectDrift(d);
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
    ...d.tms_timeline.map((e, i) => ({
      key: `t-${i}`,
      at: e.at,
      source: "tms" as const,
      actor: "tms",
      type: e.event,
      detail: e.detail,
      drift: drift.drift && !NEUTRAL_TMS.has(e.event) && e.event !== drift.expected,
    })),
  ];
  return rows.sort((a, b) => a.at.localeCompare(b.at));
}

function ActorIcon({ actor }: { actor: string }) {
  const cls = "size-3.5";
  if (actor === "agent") return <Bot className={cls} aria-label="agent" />;
  if (actor === "customer") return <User className={cls} aria-label="customer" />;
  if (actor === "tms") return <Server className={cls} aria-label="TMS" />;
  if (actor.startsWith("ops")) return <Headset className={cls} aria-label={actor} />;
  return <Cog className={cls} aria-label="system" />;
}

export function TimelineTab({ detail }: { detail: ConversationDetail }) {
  const rows = mergeTimeline(detail);
  const drift = detectDrift(detail);
  return (
    <div className="flex flex-col gap-2">
      {drift.drift ? (
        <div role="alert" className="flex items-start gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs text-amber-900 dark:text-amber-200">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden />
          <span>
            TMS drift: we expect <b>{drift.expected}</b>, TMS shows <b>{drift.actual ?? "nothing yet"}</b>. The reconciler will re-check; escalate if it persists.
          </span>
        </div>
      ) : null}
      <ol className="relative flex flex-col">
        {rows.map((r) => (
          <li
            key={r.key}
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
        ))}
      </ol>
    </div>
  );
}
