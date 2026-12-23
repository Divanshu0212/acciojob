import { Loader2, Play } from "lucide-react";
import type { ConversationSummary } from "@/api/types";
import { FlagIcons, LangBadge, StateBadge } from "@/components/badges";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";
import { OUTCOME_LABEL } from "@/lib/labels";
import { shownFlags } from "@/lib/locks";
import { cn, formatINR } from "@/lib/utils";
import { scriptLang } from "@/pages/chat/i18n";
import { factorsLong, factorsShort, formatDue, istTime, waitingNote } from "./text";

export function RiskCell({ row: s }: { row: ConversationSummary }) {
  const f = s.priority_factors;
  const cell = (
    <div className="min-w-0" tabIndex={f ? 0 : undefined}>
      <div className="font-medium tabular-nums">{formatINR(s.priority)}</div>
      <div className="truncate text-[11px] tabular-nums text-muted-foreground">{f ? factorsShort(f) : `${formatINR(s.cod_amount)} COD`}</div>
    </div>
  );
  return f ? <Tooltip content={factorsLong(s, f)}>{cell}</Tooltip> : cell;
}

export function StateCell({ row: s }: { row: ConversationSummary }) {
  if (s.queue) {
    return (
      <div className="min-w-0">
        <StateBadge state={s.state} />
        <div className="truncate text-[11px] text-muted-foreground">
          {s.queue.start_failed ? "Start failed, try again" : s.view === "scheduled" ? `From ${istTime(s.queue.contact_at)} IST` : "Not contacted yet"}
        </div>
      </div>
    );
  }
  return (
    <div className="min-w-0">
      <span className="inline-flex items-center gap-1.5">
        <StateBadge state={s.state} />
        {s.owner === "human" ? (
          <Badge variant="outline" title="A person has this conversation">
            H
          </Badge>
        ) : null}
        <FlagIcons flags={shownFlags(s)} />
      </span>
      {s.outcome ? (
        <div className="truncate text-[11px] text-muted-foreground">
          {OUTCOME_LABEL[s.outcome.action]} · {s.outcome.status.replace("_", " ")}
        </div>
      ) : null}
    </div>
  );
}

export function LangCell({ row: s }: { row: ConversationSummary }) {
  if (s.queue && !s.queue.language_known) {
    return (
      <Tooltip content="The NDR names no language. The first message goes out in English with a line saying other languages work too.">
        <span tabIndex={0}>
          <Badge variant="muted">EN?</Badge>
        </span>
      </Tooltip>
    );
  }
  return <LangBadge lang={s.language} />;
}

export function NoteCell({ row: s }: { row: ConversationSummary }) {
  const text = s.queue ? waitingNote(s) : (s.last_message_preview ?? "—");
  return (
    <span className="line-clamp-2 break-words text-xs leading-[1.2rem] text-muted-foreground" lang={scriptLang(text)} title={text}>
      {text}
    </span>
  );
}

export function SlaCell({ row: s, now }: { row: ConversationSummary; now: number }) {
  if (!s.sla_due_at || s.view === "done") return <span className="text-muted-foreground">—</span>;
  const left = Date.parse(s.sla_due_at) - now;
  return (
    <span
      className={cn(
        "whitespace-nowrap font-mono text-xs tabular-nums",
        left < 0 ? "font-semibold text-red-600 dark:text-red-400" : left < 900_000 ? "text-amber-700 dark:text-amber-400" : "text-muted-foreground",
      )}
      title={`${s.queue ? "First message" : "Next step"} due ${new Date(s.sla_due_at).toLocaleString()}`}
    >
      {formatDue(s.sla_due_at, now)}
    </span>
  );
}

export function StartButton({ row: s, busy, onStart }: { row: ConversationSummary; busy: boolean; onStart: (s: ConversationSummary) => void }) {
  if (!s.queue) return null;
  const starting = busy || s.queue.starting;
  return (
    <Button
      size="sm"
      variant="outline"
      disabled={starting}
      aria-label={starting ? `Starting ${s.awb}` : `Start conversation for ${s.awb}`}
      onClick={(e) => {
        e.stopPropagation();
        onStart(s);
      }}
      onKeyDown={(e) => e.stopPropagation()}
      className="px-2.5"
    >
      {starting ? <Loader2 className="animate-spin" /> : <Play />}
      {starting ? "Starting" : "Start"}
    </Button>
  );
}
