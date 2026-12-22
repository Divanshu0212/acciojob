import { AlertTriangle, ArrowLeft, Check, CircleHelp, Clock3, Copy, Loader2, RefreshCw, TriangleAlert } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { useConversation, useIncident, useTakeover } from "@/api/hooks";
import type { Incident, IncidentPeer, IncidentStep, IncidentVerdict } from "@/api/types";
import { ErrorBox, Loading } from "@/components/states";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { formatDay, formatIST } from "@/lib/dates";
import { cn, formatNumber } from "@/lib/utils";
import { scriptLang } from "@/pages/chat/i18n";

const VERDICT: Record<IncidentVerdict, { label: string; badge: "success" | "info" | "danger" | "warning"; box: string; icon: typeof Check; tone: string }> = {
  ok: { label: "No mistake found", badge: "success", box: "border-emerald-500/40 bg-emerald-500/5", icon: Check, tone: "text-emerald-700 dark:text-emerald-400" },
  fixed: { label: "Fixed", badge: "info", box: "border-sky-500/40 bg-sky-500/5", icon: Check, tone: "text-sky-700 dark:text-sky-400" },
  open: { label: "Not fixed yet", badge: "danger", box: "border-red-500/40 bg-red-500/5", icon: TriangleAlert, tone: "text-red-700 dark:text-red-400" },
  check: { label: "Needs a check", badge: "warning", box: "border-amber-500/50 bg-amber-500/5", icon: CircleHelp, tone: "text-amber-700 dark:text-amber-400" },
  waiting: { label: "Not settled yet", badge: "warning", box: "border-amber-500/50 bg-amber-500/5", icon: Clock3, tone: "text-amber-700 dark:text-amber-400" },
};

/** Puts text on the clipboard; false when the browser does not allow it (plain http, denied permission). */
async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="rounded-xl border border-border bg-card p-4">
      <h2 className="mb-2.5 text-base font-semibold">{title}</h2>
      {children}
    </section>
  );
}

function StepRow({ step, day }: { step: IncidentStep; day: boolean }) {
  const customer = step.who === "Customer";
  const [date, time] = formatIST(step.at).split(", ");
  return (
    <>
      {day ? <li className="mt-1 text-xs font-semibold text-muted-foreground first:mt-0">{date}</li> : null}
      <li className={cn("grid gap-x-3 border-l-2 py-2 pl-3 text-sm sm:grid-cols-[3.25rem_minmax(0,1fr)]", step.wrong ? "border-l-red-500 bg-red-500/5" : customer ? "border-l-primary" : "border-l-border")}>
        <time dateTime={step.at} className="text-xs leading-5 text-muted-foreground tabular-nums">
          {time}
        </time>
        <div className="min-w-0">
          <p className="flex flex-wrap items-center gap-x-2">
            <span>
              <span className="text-muted-foreground">
                {step.title}
                {step.value ? ": " : null}
              </span>
              {step.value ? <b className="font-semibold">{step.value}</b> : null}
            </span>
            {step.wrong ? (
              <span className="inline-flex items-center gap-1 text-xs font-semibold text-red-700 dark:text-red-400">
                <AlertTriangle className="size-3.5" aria-hidden /> {step.kind === "objected" ? "no reply" : step.kind === "written" ? "not booked" : "not what they asked"}
              </span>
            ) : null}
          </p>
          {step.quote ? (
            <blockquote lang={scriptLang(step.quote)} className="mt-0.5 break-words">
              “{step.quote}”
            </blockquote>
          ) : null}
          {step.hidden ? <p className="mt-0.5 text-muted-foreground">{step.hidden}</p> : null}
          {step.note ? <p className="mt-0.5 text-muted-foreground">{step.note}</p> : null}
        </div>
      </li>
    </>
  );
}

function Peers({ items, total, label }: { items: IncidentPeer[]; total: number; label: string }) {
  if (!items.length) return null;
  return (
    <>
      <ul aria-label={label} className="mt-2 divide-y divide-border rounded-lg border border-border">
        {items.map((p) => (
          <li key={p.conversation_id}>
            <Link to={`/ops/c/${p.conversation_id}/incident`} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-sm hover:bg-accent">
              <span className="font-mono font-medium text-primary underline-offset-4 hover:underline">{p.awb}</span>
              <span className="text-muted-foreground">{p.brand}</span>
              <span className="min-w-0 basis-full sm:flex-1 sm:basis-0">{p.text}</span>
              <Badge variant={VERDICT[p.verdict].badge}>{VERDICT[p.verdict].label}</Badge>
            </Link>
          </li>
        ))}
      </ul>
      {total > items.length ? <p className="mt-1 text-xs text-muted-foreground">Showing the newest {items.length} of {formatNumber(total)}.</p> : null}
    </>
  );
}

function Others({ others: o }: { others: Incident["others"] }) {
  return (
    <Section title="Who else is affected">
      {o.state === "compared" ? (
        <p className="text-sm">
          {o.checked === 0 ? (
            "There is no other booking from the last 7 days to compare with."
          ) : (
            <>
              <b className="font-semibold">{o.count === 0 ? "None" : formatNumber(o.count)}</b> of the {formatNumber(o.checked)} others we checked
              {o.count === 0 ? "." : o.open > 0 ? `; ${formatNumber(o.open)} not settled yet.` : "; nothing is open there."}
            </>
          )}
        </p>
      ) : null}
      <Peers items={o.items} total={o.count} label="Same cause and trigger" />
      <p className={cn("text-sm text-muted-foreground", o.state === "compared" && "mt-2")}>{o.text}</p>
      {o.related_count > 0 ? (
        <div className="mt-3 border-t border-border pt-3">
          <p className="text-sm">
            <b className="font-semibold">Also worth a look.</b> {o.related_text}
          </p>
          <Peers items={o.related} total={o.related_count} label="Same trigger, different cause" />
        </div>
      ) : null}
    </Section>
  );
}

function NextStep({ r }: { r: Incident }) {
  const nav = useNavigate();
  const conv = useConversation(r.conversation_id);
  const takeover = useTakeover(r.conversation_id);
  const n = r.next;
  const workbench = `/ops/c/${r.conversation_id}`;
  const human = conv.data?.conversation.owner === "human";
  const act = r.verdict === "open" || r.verdict === "check";
  const reschedule = () => {
    const to = `${workbench}?${new URLSearchParams({ reschedule: n.suggested_date ?? "", ...(n.suggested_slot ? { slot: n.suggested_slot } : {}) })}`;
    if (human) void nav(to);
    else takeover.mutate(undefined, { onSuccess: () => void nav(to) });
  };
  return (
    <Section title="What to do now">
      <p className="text-sm">{n.text}</p>
      {act && n.can_reschedule ? (
        <p className="mt-2 text-sm">
          <span className="text-muted-foreground">Days that can still be booked:</span> {n.valid_days.map((d) => formatDay(d.date).replace(",", "")).join(" · ")}
        </p>
      ) : null}
      <div className="mt-3 flex flex-wrap gap-2">
        {act && n.can_reschedule ? (
          <Button onClick={reschedule} disabled={takeover.isPending || conv.isPending}>
            {human ? "Reschedule" : "Take over and reschedule"}
          </Button>
        ) : null}
        <Link to={workbench} className={buttonVariants({ variant: act && n.can_reschedule ? "outline" : "default" })}>
          Open the conversation
        </Link>
      </div>
      {takeover.isError ? (
        <p role="alert" className="mt-2 text-sm text-red-600 dark:text-red-400">
          {takeover.error.message}
        </p>
      ) : null}
      <div className="mt-4 border-t border-border pt-3 text-sm">
        <h3 className="font-semibold">Follow-up for engineering</h3>
        <p className="mt-0.5">{n.engineering}</p>
        <p className="mt-1 font-mono [overflow-wrap:anywhere] text-[11px] text-muted-foreground">
          {[`conversation ${r.conversation_id}`, n.message_id && `message ${n.message_id}`, `cause ${r.cause.code}`, r.cause.trigger && `trigger ${r.cause.trigger}`].filter(Boolean).join(" · ")}
        </p>
      </div>
    </Section>
  );
}

export function IncidentView({ report: r, checkingTms, tmsFailed, onCheckAgain }: { report: Incident; checkingTms: boolean; tmsFailed?: boolean; onCheckAgain: () => void }) {
  const [copied, setCopied] = useState<"" | "yes" | "no">("");
  const v = VERDICT[r.verdict];
  const Icon = v.icon;
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-3">
      <header className="flex flex-wrap items-start gap-x-3 gap-y-2">
        <Link to={`/ops/c/${r.conversation_id}`} className="mt-0.5 rounded-md p-1 text-muted-foreground hover:bg-accent" aria-label="Back to the conversation">
          <ArrowLeft className="size-4" />
        </Link>
        <div className="min-w-0 flex-1 basis-48">
          <h1 className="text-lg font-semibold">What happened?</h1>
          <p className="text-sm text-muted-foreground">
            <span className="font-mono text-foreground">{r.awb}</span> · {r.brand}
          </p>
        </div>
        <Button
          variant="outline"
          onClick={() => {
            void copyText(r.share_text).then((ok) => setCopied(ok ? "yes" : "no"));
          }}
        >
          {copied === "yes" ? <Check /> : <Copy />} {copied === "yes" ? "Copied" : "Copy for email"}
        </Button>
      </header>

      <section aria-label="Result" className={cn("rounded-xl border p-4", v.box)}>
        <Badge variant={v.badge}>{v.label}</Badge>
        <p className="mt-2 flex gap-2 text-lg font-semibold leading-snug">
          <Icon className={cn("mt-1 size-4 shrink-0", v.tone)} aria-hidden />
          <span>{r.headline}</span>
        </p>
        <p className="mt-1 text-sm">{r.summary}</p>
        <p className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted-foreground" role="status">
          {checkingTms ? (
            <>
              <Loader2 className="size-3.5 animate-spin" aria-hidden /> Checking what the TMS shows now…
            </>
          ) : (
            <>
              {tmsFailed ? "The TMS could not be checked." : r.tms.text}
              {r.tms.state === "not_needed" ? null : (
                <Button size="sm" variant="ghost" className="h-7 px-2" onClick={onCheckAgain}>
                  <RefreshCw /> Check again
                </Button>
              )}
            </>
          )}
        </p>
      </section>

      {r.mismatch ? (
        <section aria-label="Asked and confirmed" className="rounded-xl border border-amber-500/50 bg-amber-500/10 p-4">
          <dl className="grid gap-3 text-sm sm:grid-cols-2">
            <div>
              <dt className="text-muted-foreground">{r.mismatch.unclear ? "Their message could mean" : "They asked for"}</dt>
              <dd className="text-base font-semibold">{r.mismatch.asked}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">They said yes to</dt>
              <dd className="text-base font-semibold">{r.mismatch.confirmed}</dd>
            </div>
          </dl>
          <p className="mt-2 text-sm">{r.mismatch.text}</p>
        </section>
      ) : null}

      <Section title="What was said and done">
        {r.steps.length ? (
          <ol className="flex flex-col gap-1">
            {r.steps.map((s, i) => (
              <StepRow key={i} step={s} day={i === 0 || formatIST(r.steps[i - 1].at).split(",")[0] !== formatIST(s.at).split(",")[0]} />
            ))}
          </ol>
        ) : (
          <p className="text-sm text-muted-foreground">The customer has not written anything yet.</p>
        )}
        <p className="mt-2 text-xs text-muted-foreground">Times are in IST. Names, phone numbers and addresses are hidden.</p>
      </Section>

      <Section title="Why">
        <p className="text-sm font-semibold">{r.cause.title}.</p>
        {r.cause.evidence.length ? (
          <ul className="mt-1.5 flex list-disc flex-col gap-1 pl-5 text-sm marker:text-muted-foreground">
            {r.cause.evidence.map((e, i) => (
              <li key={i}>
                {e.text} {e.at ? <span className="whitespace-nowrap text-xs text-muted-foreground">{formatIST(e.at)}</span> : null}
              </li>
            ))}
          </ul>
        ) : null}
        {r.cause.also.length ? (
          <div className="mt-3 text-sm">
            <h3 className="text-muted-foreground">Also true, but not the cause:</h3>
            <ul className="mt-1 flex list-disc flex-col gap-1 pl-5 marker:text-muted-foreground">
              {r.cause.also.map((a) => (
                <li key={a}>{a}</li>
              ))}
            </ul>
          </div>
        ) : null}
      </Section>

      <Others others={r.others} />
      <NextStep r={r} />

      <details className="rounded-xl border border-border bg-card p-4 text-sm" open={copied === "no" || undefined}>
        <summary className="cursor-pointer font-semibold">Text for the email</summary>
        {copied === "no" ? (
          <p role="alert" className="mt-2">
            The browser did not allow copying. Select the text below and copy it.
          </p>
        ) : null}
        <p className="mt-2 text-muted-foreground">Leaves out shipments of other brands, who on our desk did what, and the follow-up for engineering.</p>
        <pre className="mt-2 max-h-96 select-all overflow-auto whitespace-pre-wrap break-words rounded-md bg-muted p-3 font-sans text-sm">{r.share_text}</pre>
      </details>
    </div>
  );
}

export default function IncidentPage() {
  const { id = "" } = useParams();
  // Another shipment's report is another page: no state is carried over.
  return <IncidentLoader key={id} id={id} />;
}

function IncidentLoader({ id }: { id: string }) {
  const q = useIncident(id);
  if (q.report) return <IncidentView report={q.report} checkingTms={q.checkingTms} tmsFailed={!!q.tmsError} onCheckAgain={q.checkAgain} />;
  if (q.error) return <ErrorBox error={q.error} />;
  return <Loading label="Putting the record together…" />;
}
