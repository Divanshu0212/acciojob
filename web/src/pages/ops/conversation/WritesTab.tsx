import { format } from "date-fns";
import type { ConversationDetail, Write } from "@/api/types";
import { WriteStatusBadge } from "@/components/badges";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { OUTCOME_LABEL, SLOT_LABEL } from "@/lib/labels";
import { formatDay } from "@/lib/dates";

const LANDED = new Set(["SUCCEEDED", "SUCCEEDED_RECONCILED"]);
const NOT_WRITTEN = new Set(["REJECTED", "FAILED"]);

/** The instruction on the courier's run sheet; a write the TMS refused never gets there. */
export function CourierNote({ write: w }: { write: Write }) {
  if (!w.courier_note || NOT_WRITTEN.has(w.status)) return null;
  return (
    <p className="mt-1.5 rounded-md bg-muted px-2 py-1.5 text-sm">
      <span className="text-muted-foreground">{LANDED.has(w.status) ? "Courier sees:" : "Courier will see:"}</span> {w.courier_note}
    </p>
  );
}

export function WritesTab({ detail, onApprove, approving, canApprove }: { detail: ConversationDetail; onApprove: (writeId: string) => void; approving: boolean; canApprove: boolean }) {
  const o = detail.conversation.outcome;
  return (
    <div className="flex flex-col gap-4">
      <section aria-label="Extracted outcome" className="rounded-lg border border-border p-3">
        <h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-muted-foreground">Extracted outcome</h3>
        {o ? (
          <dl className="grid grid-cols-[7rem_1fr] gap-x-3 gap-y-1 text-sm">
            <dt className="text-muted-foreground">Action</dt>
            <dd className="font-medium">{OUTCOME_LABEL[o.action]}</dd>
            <dt className="text-muted-foreground">Status</dt>
            <dd>
              <Badge variant={o.status === "written" ? "success" : o.status === "rejected" ? "danger" : o.status === "pending_tms" ? "warning" : "muted"}>{o.status}</Badge>
            </dd>
            {o.date ? (
              <>
                <dt className="text-muted-foreground">Date / slot</dt>
                <dd>
                  {formatDay(o.date)} {o.slot ? `· ${SLOT_LABEL[o.slot]}` : ""}
                </dd>
              </>
            ) : null}
            {o.line1 || o.pincode ? (
              <>
                <dt className="text-muted-foreground">Address</dt>
                <dd>{[o.line1, o.landmark, o.city, o.pincode].filter(Boolean).join(", ")}</dd>
              </>
            ) : null}
            {o.payment_link ? (
              <>
                <dt className="text-muted-foreground">Payment link</dt>
                <dd className="truncate">
                  <a className="text-primary underline" href={o.payment_link} target="_blank" rel="noopener noreferrer">
                    {o.payment_link}
                  </a>
                </dd>
              </>
            ) : null}
          </dl>
        ) : (
          <p className="text-sm text-muted-foreground">Nothing extracted yet.</p>
        )}
      </section>

      <section aria-label="TMS writes">
        <h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-muted-foreground">Write ledger</h3>
        {detail.writes.length ? (
          <ul className="flex flex-col gap-2">
            {detail.writes.map((w) => (
              <li key={w.id} className="rounded-lg border border-border p-3 text-sm">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{OUTCOME_LABEL[w.action]}</span>
                  <WriteStatusBadge status={w.status} />
                  <Badge variant="muted">
                    {w.attempts} attempt{w.attempts === 1 ? "" : "s"}
                  </Badge>
                  <span className="ml-auto text-xs text-muted-foreground">{format(new Date(w.updated_at), "d MMM HH:mm:ss")}</span>
                </div>
                <CourierNote write={w} />
                {w.idempotency_key ? <div className="mt-1.5 break-all font-mono text-[11px] text-muted-foreground">key {w.idempotency_key}</div> : null}
                {Object.keys(w.payload).length ? <div className="mt-1 break-all font-mono text-[11px]">{JSON.stringify(w.payload)}</div> : null}
                {w.last_error ? <div className="mt-1 text-xs text-amber-700 dark:text-amber-400">{w.last_error}</div> : null}
                {w.status === "AWAITING_APPROVAL" ? (
                  <Button size="sm" className="mt-2" onClick={() => onApprove(w.id)} disabled={approving || !canApprove}>
                    Approve write
                  </Button>
                ) : null}
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-muted-foreground">No writes.</p>
        )}
      </section>
    </div>
  );
}
