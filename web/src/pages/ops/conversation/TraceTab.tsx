import { format } from "date-fns";
import { Check, Cpu, X } from "lucide-react";
import type { TraceStep } from "@/api/types";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "@/components/ui/accordion";
import { Badge } from "@/components/ui/badge";
import { cn, formatINR } from "@/lib/utils";
import { scriptLang } from "@/pages/chat/i18n";

const DECISION_TONE: Record<string, string> = {
  ASK: "bg-sky-500/15 text-sky-700 dark:text-sky-300",
  CONFIRM: "bg-indigo-500/15 text-indigo-700 dark:text-indigo-300",
  WRITE: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300",
  CLOSE: "bg-zinc-500/15 text-zinc-700 dark:text-zinc-300",
  REDIRECT: "bg-cyan-500/15 text-cyan-700 dark:text-cyan-300",
  REFUSE_PROMISE: "bg-rose-500/15 text-rose-700 dark:text-rose-300",
  HANDOFF: "bg-orange-500/20 text-orange-800 dark:text-orange-300",
};

function Section({ n, title, children }: { n: number; title: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[1.25rem_1fr] gap-2">
      <span className="mt-0.5 grid size-5 place-items-center rounded-full bg-muted text-[10px] font-semibold text-muted-foreground" aria-hidden>
        {n}
      </span>
      <div className="min-w-0">
        <div className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">{title}</div>
        {children}
      </div>
    </div>
  );
}

export function TraceStepView({ step }: { step: TraceStep }) {
  const r = step.rules;
  return (
    <div className="flex flex-col gap-3">
      <Section n={1} title="Masked text (what the models saw)">
        <p className="rounded-md bg-muted px-2 py-1.5 font-mono text-xs" lang={scriptLang(step.masked_text)}>
          {step.masked_text}
        </p>
      </Section>
      <Section n={2} title="Rules NLU">
        <div className="flex flex-wrap gap-1 text-xs">
          {r.intents.map((i) => (
            <Badge key={i} variant="outline">
              intent:{i}
            </Badge>
          ))}
          {r.date ? <Badge variant="outline">date:{r.date}</Badge> : null}
          {r.slot ? <Badge variant="outline">slot:{r.slot}</Badge> : null}
          {r.address
            ? Object.entries(r.address).map(([k, v]) => (
                <Badge key={k} variant="outline">
                  {k}:{v}
                </Badge>
              ))
            : null}
          {r.reasons.map((x) => (
            <Badge key={x} variant="muted">
              {x}
            </Badge>
          ))}
          {!r.intents.length && !r.date && !r.slot && !r.address && !r.reasons.length ? <span className="text-muted-foreground">No rule hits</span> : null}
        </div>
      </Section>
      <Section n={3} title="LLM fallback">
        {step.llm ? (
          <div className="flex flex-col gap-1">
            <div className="flex flex-wrap items-center gap-1.5 text-xs">
              <Badge variant="default">
                <Cpu className="size-3" aria-hidden /> {step.llm.provider}/{step.llm.model}
              </Badge>
              <Badge variant={step.llm.confidence >= 0.7 ? "success" : "warning"}>conf {step.llm.confidence.toFixed(2)}</Badge>
              <Badge variant="muted">{step.llm.latency_ms} ms</Badge>
              <Badge variant="muted">{formatINR(step.llm.cost_inr, true)}</Badge>
            </div>
            <pre className="max-h-56 overflow-auto rounded-md bg-muted p-2 font-mono text-[11px] leading-relaxed">{JSON.stringify(step.llm.json, null, 2)}</pre>
          </div>
        ) : (
          <p className="text-xs text-muted-foreground">Rules were confident; no LLM call (₹0).</p>
        )}
      </Section>
      <Section n={4} title="Validation">
        {step.validation.length ? (
          <ul className="flex flex-col gap-0.5 text-xs">
            {step.validation.map((v, i) => (
              <li key={i} className="flex items-start gap-1.5">
                {v.ok ? (
                  <Check className="mt-0.5 size-3.5 shrink-0 text-emerald-600" aria-label="passed" />
                ) : (
                  <X className="mt-0.5 size-3.5 shrink-0 text-red-600" aria-label="failed" />
                )}
                <span className="font-mono">{v.check}</span>
                {v.detail ? <span className="text-muted-foreground">— {v.detail}</span> : null}
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-xs text-muted-foreground">No checks needed for this turn.</p>
        )}
      </Section>
      <Section n={5} title="Decision">
        <div className="flex flex-wrap items-center gap-1.5 text-xs">
          <Badge className={DECISION_TONE[step.decision] ?? ""}>{step.decision}</Badge>
          {step.template_id ? <span className="font-mono text-muted-foreground">template {step.template_id}</span> : null}
        </div>
      </Section>
      <Section n={6} title="TMS calls">
        {step.tms_calls.length ? (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="text-muted-foreground">
                <tr>
                  <th className="pr-2 font-medium">Call</th>
                  <th className="pr-2 font-medium">Status</th>
                  <th className="pr-2 font-medium">Try</th>
                  <th className="font-medium">Idempotency key</th>
                </tr>
              </thead>
              <tbody className="font-mono">
                {step.tms_calls.map((c, i) => (
                  <tr key={i}>
                    <td className="pr-2">
                      {c.method} {c.path}
                    </td>
                    <td className={cn("pr-2", c.status === 0 || c.status >= 500 ? "text-red-600 dark:text-red-400" : c.status >= 400 ? "text-amber-700 dark:text-amber-400" : "text-emerald-700 dark:text-emerald-400")}>
                      {c.status === 0 ? "lost" : c.status}
                    </td>
                    <td className="pr-2">{c.attempt}</td>
                    <td className="break-all text-muted-foreground">{c.idempotency_key ?? "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className="text-xs text-muted-foreground">None.</p>
        )}
      </Section>
    </div>
  );
}

export function TraceTab({ trace }: { trace: TraceStep[] }) {
  if (!trace.length) return <p className="text-sm text-muted-foreground">No customer turns yet.</p>;
  const lastValue = trace.at(-1)!.message_id;
  return (
    <Accordion type="multiple" defaultValue={[lastValue]} className="rounded-lg border border-border px-3">
      {trace.map((s, i) => (
        <AccordionItem key={s.message_id} value={s.message_id}>
          <AccordionTrigger>
            <span className="flex min-w-0 items-center gap-2">
              <span className="font-mono text-[11px] text-muted-foreground">#{i + 1}</span>
              <span className="font-mono text-[11px] text-muted-foreground">{format(new Date(s.at), "HH:mm")}</span>
              <Badge className={DECISION_TONE[s.decision] ?? ""}>{s.decision}</Badge>
              {s.llm ? <Badge variant="default">LLM</Badge> : <Badge variant="muted">rules</Badge>}
              {s.validation.some((v) => !v.ok) ? <Badge variant="danger">check failed</Badge> : null}
              <span className="truncate text-xs font-normal text-muted-foreground" lang={scriptLang(s.masked_text)}>
                {s.masked_text}
              </span>
            </span>
          </AccordionTrigger>
          <AccordionContent>
            <TraceStepView step={s} />
          </AccordionContent>
        </AccordionItem>
      ))}
    </Accordion>
  );
}
