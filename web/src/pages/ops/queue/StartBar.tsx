import { ExternalLink, ListStart } from "lucide-react";
import { useCallback, useState } from "react";
import { Link } from "react-router";
import { useMe, useStartBatch, useStartOne } from "@/api/hooks";
import type { ConversationSummary, QueueStatus } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Select } from "@/components/ui/input";
import { formatINR, formatNumber } from "@/lib/utils";
import { intakeText, istTime, skippedText } from "./text";

type Ask = { kind: "one"; row: ConversationSummary } | { kind: "batch"; ids: string[] };

/** Start buttons shared by the rows and the bar, with one place for the result. */
export function useStarter(status: QueueStatus | undefined) {
  const one = useStartOne();
  const batch = useStartBatch();
  const [ask, setAsk] = useState<Ask | null>(null);
  const [busy, setBusy] = useState<Set<string>>(new Set());
  const [opened, setOpened] = useState<ConversationSummary | null>(null);
  const [error, setError] = useState<string | null>(null);

  const run = useCallback(
    (a: Ask, outside_window?: boolean) => {
      setAsk(null);
      setError(null);
      setOpened(null);
      if (a.kind === "batch") {
        batch.mutate({ ids: a.ids, outside_window }, { onError: (e) => (e.code === "outside_contact_window" ? setAsk(a) : setError(e.message)) });
        return;
      }
      const { row } = a;
      setBusy((b) => new Set(b).add(row.id));
      one
        .mutateAsync({ row, outside_window })
        .then(setOpened)
        .catch((e: { code?: string; message: string }) => (e.code === "outside_contact_window" ? setAsk(a) : setError(`${row.awb}: ${e.message}`)))
        .finally(() =>
          setBusy((b) => {
            const next = new Set(b);
            next.delete(row.id);
            return next;
          }),
        );
    },
    [one, batch],
  );
  // Outside contact hours a person has to say so explicitly.
  const request = useCallback((a: Ask) => (status?.window && !status.window.open ? setAsk(a) : run(a)), [run, status?.window]);

  return {
    busy,
    opened,
    error,
    ask,
    pending: batch.isPending,
    startRow: useCallback((row: ConversationSummary) => request({ kind: "one", row }), [request]),
    startBatch: (ids: string[]) => request({ kind: "batch", ids }),
    confirm: () => ask && run(ask, true),
    cancel: () => setAsk(null),
  };
}
export type Starter = ReturnType<typeof useStarter>;

export function NightDialog({ starter, status }: { starter: Starter; status: QueueStatus | undefined }) {
  const n = starter.ask?.kind === "batch" ? starter.ask.ids.length : 1;
  const w = status?.window;
  return (
    <Dialog open={!!starter.ask} onOpenChange={(open) => !open && starter.cancel()}>
      <DialogContent
        title="Message customers outside contact hours?"
        description={`${n === 1 ? "This customer gets" : `These ${n} customers get`} a message now.${w ? ` Contact hours are ${w.hours.replace("-", "–")} IST and open next at ${istTime(w.opens_at)}.` : ""}`}
      >
        <div className="flex justify-end gap-2">
          <Button variant="outline" onClick={starter.cancel}>
            Wait
          </Button>
          <Button variant="destructive" onClick={starter.confirm}>
            Message now
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

const BATCHES = [5, 10, 20, 50];

/** Above the waiting tabs: what happens to these rows, and "Start top N" for leads. */
export function StartBar({ status, rows, starter }: { status: QueueStatus; rows: ConversationSummary[]; starter: Starter }) {
  const me = useMe();
  const [n, setN] = useState(5);
  const startable = rows.filter((r) => r.queue && !r.queue.starting && !starter.busy.has(r.id));
  const ids = startable.slice(0, n).map((r) => r.id);
  const skipped = skippedText(status.skipped);
  return (
    <section aria-label="Waiting NDRs" className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-xl border border-border bg-card px-3 py-2.5 text-sm">
      <div className="min-w-0 flex-1 basis-72">
        <p>
          {status.counts.not_contacted_cod_inr > 0 ? <b className="tabular-nums">{formatINR(status.counts.not_contacted_cod_inr)} COD not contacted yet. </b> : null}
          {intakeText(status)}
        </p>
        {status.starting > 0 ? (
          <p role="status" className="text-xs text-muted-foreground">
            Starting {formatNumber(status.starting)} more, up to {status.intake.starts_per_min} a minute.
          </p>
        ) : null}
        {skipped ? <p className="text-xs text-muted-foreground">{skipped}</p> : null}
      </div>
      {status.intake.enabled && me.data?.role === "lead" ? (
        <div className="flex items-center gap-2">
          <label htmlFor="start-n" className="sr-only">
            How many to start
          </label>
          <Select id="start-n" value={n} onChange={(e) => setN(Number(e.target.value))} className="w-28">
            {BATCHES.map((b) => (
              <option key={b} value={b}>
                Top {b}
              </option>
            ))}
          </Select>
          <Button onClick={() => starter.startBatch(ids)} disabled={!ids.length || starter.pending} title="Starts the first rows of this list, in this order">
            <ListStart /> Start top {ids.length || n}
          </Button>
        </div>
      ) : null}
    </section>
  );
}

/** Result of the last single start. */
export function StartResult({ starter }: { starter: Starter }) {
  if (starter.error) {
    return (
      <p role="alert" className="rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-sm text-red-700 dark:text-red-300">
        {starter.error}
      </p>
    );
  }
  const s = starter.opened;
  if (!s) return null;
  return (
    <p role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-sm">
      <span>
        {s.view === "needs_human" ? "Opened without a message, a person has to write first: " : s.view === "done" ? "Closed without a message: " : "Conversation started: "}
        <b className="font-mono text-xs">{s.awb}</b>
      </span>
      <Link className="font-medium text-primary underline" to={`/ops/c/${s.id}`}>
        Open conversation
      </Link>
      <a className="inline-flex items-center gap-1 font-medium text-primary underline" href={s.chat_url} target="_blank" rel="noopener noreferrer">
        Customer chat <ExternalLink className="size-3.5" aria-hidden />
      </a>
    </p>
  );
}
