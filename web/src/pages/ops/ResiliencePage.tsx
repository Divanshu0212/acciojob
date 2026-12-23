import { format } from "date-fns";
import { Flame, ShieldCheck } from "lucide-react";
import { useEffect, useState } from "react";
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { useChaos, useMe, useReconcile, useResilience } from "@/api/hooks";
import type { BreakerState, Chaos, LLMKeyState, LLMResilience, ResilienceKey } from "@/api/types";
import { AXIS, ChartFrame, GRID, SERIES, TOOLTIP } from "@/components/charts";
import { Kpi } from "@/components/Kpi";
import { ErrorBox, Loading, PageHeader } from "@/components/states";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/input";
import { Slider } from "@/components/ui/slider";
import { Switch } from "@/components/ui/switch";
import { useNow } from "@/lib/useNow";
import { cn, formatNumber } from "@/lib/utils";

export function BreakerBadge({ state }: { state: BreakerState }) {
  return (
    <Badge variant={state === "closed" ? "success" : state === "half-open" ? "warning" : "danger"}>
      breaker {state}
    </Badge>
  );
}

function KeyCard({ k, now }: { k: ResilienceKey; now: number }) {
  const free = Math.floor(k.tokens + 0.001);
  const pct = k.burst ? Math.max(0, Math.min(1, k.tokens / k.burst)) : 0;
  const paused = k.paused_until ? Math.max(0, Math.round((Date.parse(k.paused_until) - now) / 1000)) : 0;
  const lanes = [
    { lane: "P0 eval/live", n: k.waiting.p0 },
    { lane: "P1 writes", n: k.waiting.p1 },
    { lane: "P2 background", n: k.waiting.p2 },
  ];
  const maxLane = Math.max(5, ...lanes.map((l) => l.n));
  return (
    <div className="min-w-0 rounded-xl border border-border bg-card p-3">
      <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
        <span className="text-sm">
          <span className="font-mono">{k.key_fp}</span> <span className="text-xs text-muted-foreground">up to {k.rpm} requests a minute</span>
        </span>
        <BreakerBadge state={k.breaker} />
      </div>
      <div className="mt-3 flex items-center gap-4">
        <svg viewBox="0 0 100 60" className="w-28 shrink-0" role="img" aria-label={`${free} of ${k.burst} requests free to send right now, refilled at ${k.rpm} a minute`}>
          <path d="M8 50 A42 42 0 0 1 92 50" fill="none" stroke="var(--color-muted)" strokeWidth="9" strokeLinecap="round" />
          <path
            d="M8 50 A42 42 0 0 1 92 50"
            fill="none"
            stroke={pct < 0.2 ? "var(--color-chart-2)" : SERIES[0]}
            strokeWidth="9"
            strokeLinecap="round"
            pathLength={100}
            strokeDasharray={`${pct * 100} 100`}
          />
          <text x="50" y="46" textAnchor="middle" fontSize="16" fontWeight="600" fill="var(--color-foreground)">
            {free}
          </text>
          <text x="50" y="56" textAnchor="middle" fontSize="7" fill="var(--color-muted-foreground)">
            of {k.burst} ready
          </text>
        </svg>
        <ul className="flex min-w-0 flex-1 flex-col gap-1.5" aria-label="Lane queue depth">
          {lanes.map((l) => (
            <li key={l.lane} className="grid grid-cols-[minmax(0,6.5rem)_minmax(0,1fr)_1.5rem] items-center gap-2 text-xs">
              <span className="text-muted-foreground">{l.lane}</span>
              <span className="h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
                <span className="block h-full rounded-full" style={{ width: `${(l.n / maxLane) * 100}%`, background: SERIES[0] }} />
              </span>
              <span className="text-right tabular-nums">{l.n}</span>
            </li>
          ))}
        </ul>
      </div>
      {paused ? <p className="mt-2 text-xs text-amber-700 dark:text-amber-400">429 back-off: paused {paused}s</p> : null}
    </div>
  );
}

const LLM_STATE: Record<LLMKeyState, { label: string; variant: "success" | "warning" | "danger" | "muted" }> = {
  ready: { label: "ready", variant: "success" },
  cooling: { label: "cooling", variant: "warning" },
  daily_exhausted: { label: "daily limit", variant: "danger" },
  disabled: { label: "disabled", variant: "muted" },
};

function limit(n: number, max: number) {
  return max > 0 ? `${n}/${max}` : `${n}`;
}

export function LLMKeysCard({ llm, now }: { llm: LLMResilience; now: number }) {
  const ready = llm.keys.filter((k) => k.state === "ready").length;
  return (
    <section aria-label="LLM keys" className="min-w-0 rounded-xl border border-border bg-card p-3">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <h2 className="text-sm font-semibold">LLM keys</h2>
        <span className="text-xs text-muted-foreground">
          mode {llm.mode} · chain {llm.chain.length ? llm.chain.join(" → ") : "none (rules only)"} · {ready}/{llm.keys.length} ready
        </span>
      </div>
      {llm.keys.length ? (
        <div className="overflow-x-auto">
          <table className="w-full text-left font-mono text-xs">
            <thead className="text-muted-foreground">
              <tr>
                <th className="py-1 pr-2 font-medium">Key</th>
                <th className="py-1 pr-2 font-medium">Provider</th>
                <th className="py-1 pr-2 font-medium">State</th>
                <th className="py-1 pr-2 text-right font-medium">Req/min</th>
                <th className="py-1 pr-2 text-right font-medium">Req/day</th>
                <th className="py-1 pr-2 text-right font-medium">Cooldown</th>
                <th className="py-1 text-right font-medium">Last error</th>
              </tr>
            </thead>
            <tbody>
              {llm.keys.map((k) => {
                const st = LLM_STATE[k.state] ?? { label: k.state, variant: "muted" as const };
                const cd = k.cooldown_until ? Math.max(0, Math.round((Date.parse(k.cooldown_until) - now) / 1000)) : 0;
                return (
                  <tr key={`${k.provider}-${k.fp}`} className="border-t border-border">
                    <td className="py-1 pr-2">{k.fp}</td>
                    <td className="py-1 pr-2">{k.provider}</td>
                    <td className="py-1 pr-2">
                      <Badge variant={st.variant}>{st.label}</Badge>
                    </td>
                    <td className="py-1 pr-2 text-right tabular-nums">{limit(k.requests_1m, k.rpm_limit)}</td>
                    <td className="py-1 pr-2 text-right tabular-nums">{limit(k.requests_24h, k.rpd_limit)}</td>
                    <td className="py-1 pr-2 text-right tabular-nums">{cd ? `${cd}s` : "—"}</td>
                    <td className="py-1 text-right">{k.last_error_code ? `${k.last_error_code} ×${k.errors}` : "—"}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      ) : (
        <p className="text-xs text-muted-foreground">No pooled LLM keys configured.</p>
      )}
    </section>
  );
}

function ChaosPanel({ chaos }: { chaos: Chaos }) {
  const me = useMe();
  const save = useChaos();
  const lead = me.data?.role === "lead";
  const [draft, setDraft] = useState<Chaos>(chaos);
  const [dirty, setDirty] = useState(false);
  useEffect(() => {
    if (!dirty) setDraft(chaos);
  }, [chaos, dirty]);
  const upd = (patch: Partial<Chaos>) => {
    setDraft((d) => ({ ...d, ...patch }));
    setDirty(true);
  };
  const apply = (next: Chaos) => save.mutate(next, { onSuccess: () => setDirty(false) });

  const sliders: { key: keyof Chaos; label: string; max: number; step: number; fmt: (n: number) => string }[] = [
    { key: "p500", label: "5xx errors", max: 1, step: 0.05, fmt: (n) => `${Math.round(n * 100)}%` },
    { key: "p_lost_response", label: "Lost responses (write applied, reply dropped)", max: 1, step: 0.05, fmt: (n) => `${Math.round(n * 100)}%` },
    { key: "p429", label: "429 rate limits", max: 1, step: 0.05, fmt: (n) => `${Math.round(n * 100)}%` },
    { key: "latency_ms", label: "Added latency", max: 5000, step: 50, fmt: (n) => `${n} ms` },
  ];

  return (
    <section aria-label="Chaos switch" className={cn("rounded-xl border p-4", draft.enabled ? "border-orange-500/50 bg-orange-500/5" : "border-border bg-card")}>
      <div className="flex flex-wrap items-center gap-3">
        <Flame className={cn("size-5", draft.enabled ? "text-orange-600" : "text-muted-foreground")} aria-hidden />
        <div className="flex-1">
          <h2 className="text-sm font-semibold">Chaos switch</h2>
          <p className="text-xs text-muted-foreground">Injects faults between us and the TMS, to see how the write ledger copes. Eval conversations are left alone unless CHAOS_INCLUDE_EVAL is set.</p>
        </div>
        <div className="flex items-center gap-2">
          <Label htmlFor="chaos-on" className="text-sm text-foreground">
            {draft.enabled ? "Enabled" : "Disabled"}
          </Label>
          <Switch id="chaos-on" checked={draft.enabled} disabled={!lead || save.isPending} onCheckedChange={(v) => apply({ ...draft, enabled: v })} />
        </div>
      </div>
      <div className="mt-4 grid gap-4 sm:grid-cols-2">
        {sliders.map((s) => (
          <div key={s.key} className="flex flex-col gap-2">
            <div className="flex justify-between text-xs">
              <span id={`lbl-${s.key}`}>{s.label}</span>
              <span className="font-mono tabular-nums">{s.fmt(draft[s.key] as number)}</span>
            </div>
            <Slider
              aria-label={s.label}
              disabled={!lead}
              min={0}
              max={s.max}
              step={s.step}
              value={[draft[s.key] as number]}
              onValueChange={([v]) => upd({ [s.key]: v } as Partial<Chaos>)}
            />
          </div>
        ))}
      </div>
      <div className="mt-4 flex flex-wrap items-center gap-2">
        {lead ? (
          <Button size="sm" onClick={() => apply(draft)} disabled={!dirty || save.isPending}>
            Apply settings
          </Button>
        ) : (
          <span className="text-xs text-muted-foreground">Only a lead can change chaos settings.</span>
        )}
        {save.isError ? (
          <span role="alert" className="text-xs text-red-600 dark:text-red-400">
            {save.error.message}
          </span>
        ) : null}
      </div>
    </section>
  );
}

/** Open writes and a button to settle them now (the job runs every 30 s anyway). */
function OpenWrites({ pending }: { pending: number }) {
  const run = useReconcile();
  if (!pending && !run.data) return null;
  const d = run.data;
  return (
    <section aria-label="Open writes" className="flex flex-wrap items-center gap-3 rounded-xl border border-amber-500/40 bg-amber-500/5 p-3">
      <p className="min-w-0 flex-1 text-sm">
        {pending ? `${formatNumber(pending)} ${pending === 1 ? "write is" : "writes are"} still open.` : "No write is open."}{" "}
        <span className="text-muted-foreground">
          {d
            ? d.settled
              ? `Settled ${d.settled}: ${d.succeeded} booked, ${d.failed} handed to the desk.`
              : "Nothing could be settled yet: the TMS did not answer, or another run is on it."
            : "We read each shipment back first and send again only what is missing. This also runs by itself every 30 seconds."}
        </span>
      </p>
      <Button size="sm" variant="outline" disabled={run.isPending || !pending} onClick={() => run.mutate()}>
        {run.isPending ? "Checking the TMS…" : "Settle now"}
      </Button>
      {run.isError ? (
        <span role="alert" className="text-xs text-red-600 dark:text-red-400">
          {run.error.message}
        </span>
      ) : null}
    </section>
  );
}

export default function ResiliencePage() {
  const r = useResilience();
  const now = useNow(1000);
  if (r.isPending) return <Loading />;
  if (r.isError) return <ErrorBox error={r.error} />;
  const d = r.data;
  const byStatus = Object.entries(d.calls.by_status)
    .map(([status, count]) => ({ status: status === "0" || status === "error" ? "lost" : status, count }))
    .sort((a, b) => a.status.localeCompare(b.status));
  return (
    <div className="flex flex-col gap-4">
      <PageHeader title="Resilience" description="Rate limits, retries, circuit breaker and the write ledger. Refreshed every 5 seconds." />
      <div className="grid gap-3 lg:grid-cols-[2fr_3fr]">
        <section aria-label="Duplicate writes prevented" className="flex flex-col justify-center rounded-xl border border-emerald-500/30 bg-emerald-500/5 p-5">
          <div className="flex items-center gap-2 text-sm font-medium text-emerald-800 dark:text-emerald-300">
            <ShieldCheck className="size-5" aria-hidden /> Duplicate writes prevented
          </div>
          <div className="mt-1 text-6xl font-bold tabular-nums tracking-tight" aria-live="polite">
            {formatNumber(d.writes.duplicates_prevented)}
          </div>
          <p className="mt-1 text-xs text-muted-foreground">
            {d.writes.duplicates_prevented
              ? "Writes whose answer got lost and that a read-back found already applied, so they were not sent again."
              : "None so far. When the answer to a write gets lost, we read the shipment back before sending anything again."}
          </p>
        </section>
        <section aria-label="Write counters" className="grid grid-cols-2 gap-2 sm:grid-cols-4">
          <Kpi label="Succeeded" value={formatNumber(d.writes.succeeded)} tone={d.writes.succeeded ? "good" : undefined} />
          <Kpi label="Reconciled" value={formatNumber(d.writes.reconciled)} sub="lost response → read-back" />
          <Kpi label="Pending" value={formatNumber(d.writes.pending)} tone={d.writes.pending ? "warn" : undefined} />
          <Kpi label="Rejected" value={formatNumber(d.writes.rejected)} tone={d.writes.rejected ? "bad" : undefined} />
          <Kpi label="TMS calls (24h)" value={formatNumber(d.calls.total)} />
          <Kpi label="Retries" value={formatNumber(d.calls.retries)} />
          <Kpi label="Retry rate" value={d.calls.total ? `${((d.calls.retries / d.calls.total) * 100).toFixed(1)}%` : "—"} />
          <Kpi label="Keys" value={d.keys.length} />
        </section>
      </div>

      <OpenWrites pending={d.writes.pending} />

      <section aria-label="API keys" className="grid gap-3 md:grid-cols-2">
        {d.keys.map((k) => (
          <KeyCard key={k.key_fp} k={k} now={now} />
        ))}
      </section>

      {d.llm ? <LLMKeysCard llm={d.llm} now={now} /> : null}

      <ChaosPanel chaos={d.chaos} />

      <div className="grid gap-3 xl:grid-cols-2">
        <ChartFrame title="TMS calls by status" description="Last 24 hours (lost = no answer came back)">
          <ResponsiveContainer>
            <BarChart data={byStatus} margin={{ top: 8, right: 8 }}>
              <CartesianGrid {...GRID} />
              <XAxis dataKey="status" {...AXIS} />
              <YAxis width={44} {...AXIS} />
              <Tooltip {...TOOLTIP} formatter={(v) => [formatNumber(Number(v)), "Calls"]} />
              <Bar dataKey="count" fill={SERIES[0]} radius={[4, 4, 0, 0]} isAnimationActive={false} />
            </BarChart>
          </ResponsiveContainer>
        </ChartFrame>
        <section aria-label="Recent calls" className="min-w-0 rounded-xl border border-border bg-card p-3">
          <h2 className="mb-2 text-sm font-semibold">Recent TMS calls</h2>
          <div className="max-h-60 overflow-auto">
            <table className="w-full text-left font-mono text-xs">
              <thead className="sticky top-0 bg-card text-muted-foreground">
                <tr>
                  <th className="py-1 pr-2 font-medium">Time</th>
                  <th className="py-1 pr-2 font-medium">Call</th>
                  <th className="py-1 pr-2 font-medium">Status</th>
                  <th className="py-1 pr-2 font-medium">Try</th>
                  <th className="py-1 text-right font-medium">ms</th>
                </tr>
              </thead>
              <tbody>
                {d.recent.map((c, i) => (
                  <tr key={i} className="border-t border-border">
                    <td className="py-1 pr-2 text-muted-foreground">{format(new Date(c.at), "HH:mm:ss")}</td>
                    <td className="max-w-[16rem] truncate py-1 pr-2" title={`${c.method} ${c.path}`}>
                      {c.method} {c.path}
                    </td>
                    <td className={cn("py-1 pr-2", c.status === 0 || c.status >= 500 ? "text-red-600 dark:text-red-400" : c.status >= 400 ? "text-amber-700 dark:text-amber-400" : "text-emerald-700 dark:text-emerald-400")}>
                      {c.status === 0 ? "lost" : c.status}
                    </td>
                    <td className="py-1 pr-2">{c.attempt}</td>
                    <td className="py-1 text-right tabular-nums">{c.latency_ms}</td>
                  </tr>
                ))}
                {!d.recent.length ? (
                  <tr>
                    <td colSpan={5} className="py-3 text-muted-foreground">
                      No calls yet.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        </section>
      </div>
    </div>
  );
}
