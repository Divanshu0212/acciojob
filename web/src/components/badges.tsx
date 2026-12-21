import { AlertTriangle, Ban, Clock3, Ghost, Gem, Hand, ShieldAlert, UserRound } from "lucide-react";
import type { ConvState, Flag, Lang, ReasonCode } from "@/api/types";
import { FLAG_LABEL, LANG_LABEL, LANG_SHORT, REASON_LABEL, STATE_TONE, WRITE_TONE } from "@/lib/labels";
import { cn } from "@/lib/utils";
import { Badge } from "./ui/badge";
import { Tooltip } from "./ui/tooltip";

export function StateBadge({ state, className }: { state: ConvState; className?: string }) {
  return <Badge className={cn(STATE_TONE[state], "font-mono tracking-tight", className)}>{state.replaceAll("_", " ")}</Badge>;
}

export function LangBadge({ lang }: { lang: Lang }) {
  return (
    <Badge variant="outline" title={LANG_LABEL[lang]} aria-label={`Language: ${LANG_LABEL[lang]}`}>
      {LANG_SHORT[lang]}
    </Badge>
  );
}

const REASON_TONE: Record<ReasonCode, string> = {
  CUSTOMER_NOT_REACHABLE: "bg-sky-500/10 text-sky-800 dark:text-sky-300",
  ADDRESS_ISSUE: "bg-violet-500/10 text-violet-800 dark:text-violet-300",
  FUTURE_DELIVERY_REQUESTED: "bg-teal-500/10 text-teal-800 dark:text-teal-300",
  CUSTOMER_REFUSED: "bg-rose-500/10 text-rose-800 dark:text-rose-300",
  COD_NOT_READY: "bg-amber-500/15 text-amber-800 dark:text-amber-300",
};
export function ReasonBadge({ reason }: { reason: ReasonCode }) {
  return <Badge className={REASON_TONE[reason]}>{REASON_LABEL[reason]}</Badge>;
}

const FLAG_ICON: Record<Flag, typeof Ghost> = {
  needs_human: Hand,
  tms_pending: Clock3,
  ghost_attempt: Ghost,
  opted_out: Ban,
  abuse: ShieldAlert,
  high_value: Gem,
  awaiting_approval: UserRound,
};
const FLAG_TONE: Record<Flag, string> = {
  needs_human: "text-orange-600 dark:text-orange-400",
  tms_pending: "text-amber-600 dark:text-amber-400",
  ghost_attempt: "text-violet-600 dark:text-violet-400",
  opted_out: "text-zinc-500",
  abuse: "text-red-600 dark:text-red-400",
  high_value: "text-sky-600 dark:text-sky-400",
  awaiting_approval: "text-fuchsia-600 dark:text-fuchsia-400",
};

export function FlagIcons({ flags, withLabels = false }: { flags: Flag[]; withLabels?: boolean }) {
  if (!flags.length) return null;
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      {flags.map((f) => {
        const Icon = FLAG_ICON[f] ?? AlertTriangle;
        return withLabels ? (
          <Badge key={f} variant="muted" className={FLAG_TONE[f]}>
            <Icon className="size-3" aria-hidden />
            {FLAG_LABEL[f]}
          </Badge>
        ) : (
          <Tooltip key={f} content={FLAG_LABEL[f]}>
            <span className={cn("inline-flex", FLAG_TONE[f])} role="img" aria-label={FLAG_LABEL[f]} tabIndex={-1}>
              <Icon className="size-4" aria-hidden />
            </span>
          </Tooltip>
        );
      })}
    </span>
  );
}

export function WriteStatusBadge({ status }: { status: string }) {
  return <Badge className={cn("font-mono", WRITE_TONE[status] ?? "bg-muted text-muted-foreground")}>{status}</Badge>;
}
