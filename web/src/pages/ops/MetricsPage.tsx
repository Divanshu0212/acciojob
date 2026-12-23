import { useState } from "react";
import { Bar, BarChart, CartesianGrid, LabelList, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { useBrands, useMetrics, useSettings } from "@/api/hooks";
import type { Breakdown, Kpis } from "@/api/types";
import { AXIS, ChartFrame, GRID, SERIES, TOOLTIP } from "@/components/charts";
import { Kpi } from "@/components/Kpi";
import { ErrorBox, Loading, PageHeader } from "@/components/states";
import { Input, Label, Select } from "@/components/ui/input";
import { LANG_LABEL, REASON_LABEL } from "@/lib/labels";
import { formatDuration, formatINR, formatNumber, formatPct } from "@/lib/utils";
import type { Lang, ReasonCode } from "@/api/types";

const STAGE_LABEL = { ndr: "NDRs", contacted: "Contacted", replied: "Replied", confirmed: "Confirmed", written: "Written to TMS" } as const;

function bucketLabel(s: number) {
  return s < 60 ? `≤${s}s` : s < 3600 ? `≤${s / 60}m` : `≤${s / 3600}h`;
}

export default function MetricsPage() {
  const [brand, setBrand] = useState("");
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const brands = useBrands();
  const m = useMetrics({ brand: brand || undefined, from: from || undefined, to: to || undefined });

  return (
    <div className="flex flex-col gap-4">
      <PageHeader title="Metrics" description="Outcomes, speed and cost of the rescue desk.">
        <div className="flex flex-col gap-1">
          <Label htmlFor="m-brand">Brand</Label>
          <Select id="m-brand" value={brand} onChange={(e) => setBrand(e.target.value)} className="w-40">
            <option value="">All brands</option>
            {brands.data?.map((b) => (
              <option key={b.brand}>{b.brand}</option>
            ))}
          </Select>
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor="m-from">From</Label>
          <Input id="m-from" type="date" value={from} onChange={(e) => setFrom(e.target.value)} className="w-40" />
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor="m-to">To</Label>
          <Input id="m-to" type="date" value={to} onChange={(e) => setTo(e.target.value)} className="w-40" />
        </div>
      </PageHeader>
      {m.isPending ? <Loading /> : m.isError ? <ErrorBox error={m.error} /> : <MetricsBody data={m.data} />}
    </div>
  );
}

/** "12 rescues × ₹175 per return", from the configured RTO cost. */
function useAvoidedText(k: Kpis): string {
  const { data } = useSettings();
  if (!k.rescued) return "no rescue yet";
  return `${formatNumber(k.rescued)} ${k.rescued === 1 ? "rescue" : "rescues"} × ${data ? formatINR(data.rto_cost_inr) : "cost"} per return`;
}

/** Where the re-attempt figure comes from, or why there is none. */
function reattemptText(k: Kpis): string {
  if (k.reattempt_results) return `${formatNumber(k.reattempt_results)} with a result, ${formatNumber(k.reattempts_waiting)} waiting`;
  return k.reattempts_waiting ? `${formatNumber(k.reattempts_waiting)} booked, no delivery result yet` : "nothing booked yet";
}

function KpiGrid({ k }: { k: Kpis }) {
  const avoided = useAvoidedText(k);
  return (
    <section aria-label="KPIs" className="grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-6">
      <Kpi label="Contacted" value={formatNumber(k.contacted)} />
      <Kpi label="Reply rate" value={formatPct(k.reply_rate)} sub={`${formatNumber(k.replied)} replied`} />
      <Kpi label="Resolved" value={formatNumber(k.resolved)} />
      <Kpi label="Rescued" value={formatPct(k.rescued_pct)} sub={`${formatNumber(k.rescued)} ${k.rescued === 1 ? "shipment" : "shipments"}`} tone={k.rescued ? "good" : undefined} />
      <Kpi label="Re-attempt success" value={formatPct(k.reattempt_success)} sub={reattemptText(k)} />
      <Kpi label="RTO confirmed" value={formatNumber(k.rto_confirmed)} sub={k.contacted ? formatPct(k.rto_confirmed / k.contacted) : undefined} />
      <Kpi label="Median TTR" value={formatDuration(k.median_ttr_s)} />
      <Kpi label="P90 TTR" value={formatDuration(k.p90_ttr_s)} />
      <Kpi label="Takeover" value={formatPct(k.takeover_pct)} />
      <Kpi label="Opt-out" value={formatPct(k.optout_pct, 1)} />
      <Kpi label="Cost per rescue" value={formatINR(k.cost_per_rescue_inr, true)} sub={k.cost_per_rescue_inr == null ? "no rescue yet" : "LLM and messages"} />
      <Kpi label="RTO cost avoided (est.)" value={formatINR(k.rto_cost_avoided_inr)} sub={avoided} tone={k.rescued ? "good" : undefined} />
    </section>
  );
}

function CostPanel({ k }: { k: Kpis }) {
  const per = k.cost_per_rescue_inr;
  const max = Math.max(15, (per ?? 0) * 1.3);
  const avoided = useAvoidedText(k);
  const { data: settings } = useSettings();
  return (
    <section aria-label="Cost" className="rounded-xl border border-border bg-card p-3">
      <h2 className="text-sm font-semibold">Cost meter</h2>
      <p className="text-xs text-muted-foreground">
        LLM tokens at the provider&apos;s paid price (calls on a free key are billed ₹0), plus a modelled WhatsApp fee
        {settings ? ` of ₹${settings.msg_cost_inr}` : ""} per message sent.
      </p>
      {settings?.llm.prices?.length ? (
        <ul className="mt-1 text-xs text-muted-foreground" aria-label="LLM prices">
          {settings.llm.prices.map((p) => (
            <li key={p.model}>
              <span className="font-mono">{p.model}</span>: {formatINR(p.input_inr, true)} in, {formatINR(p.output_inr, true)} out per million tokens
            </li>
          ))}
        </ul>
      ) : null}
      <div className="mt-3 grid gap-3 sm:grid-cols-4">
        <Kpi
          label="Total spend"
          value={formatINR(k.cost_total_inr, true)}
          sub={`LLM ${formatINR(k.llm_cost_inr, true)} + messages ${formatINR(k.cost_total_inr - k.llm_cost_inr, true)}`}
        />
        <Kpi label="₹ per rescue" value={formatINR(per, true)} tone={per == null ? undefined : per <= 10 ? "good" : "warn"} sub={per == null ? "no rescue yet" : "target ≤ ₹10"} />
        <Kpi label="RTO cost avoided (est.)" value={formatINR(k.rto_cost_avoided_inr)} tone={k.rescued ? "good" : undefined} sub={k.rescued && k.cost_total_inr ? `${Math.round(k.rto_cost_avoided_inr / k.cost_total_inr)}× the spend` : avoided} />
        <Kpi label="LLM turn share" value={k.replied ? formatPct(k.llm_turn_share) : "—"} sub={k.replied ? `${formatPct(1 - k.llm_turn_share)} answered by rules` : "no customer turn yet"} />
      </div>
      <div className="mt-4">
        <div className="mb-1 flex justify-between text-xs text-muted-foreground">
          <span>₹ per rescue vs ₹10 target</span>
          <span className="tabular-nums">{formatINR(per, true)}</span>
        </div>
        <div
          className="relative h-3 rounded-full bg-muted"
          role="meter"
          aria-valuemin={0}
          aria-valuemax={max}
          aria-valuenow={per ?? 0}
          aria-label="Cost per rescue in rupees"
        >
          <div className="h-full rounded-full" style={{ width: `${Math.min(100, ((per ?? 0) / max) * 100)}%`, background: per != null && per <= 10 ? "var(--color-chart-3)" : "var(--color-chart-2)" }} />
          <div className="absolute -top-1 h-5 w-0.5 bg-foreground" style={{ left: `${(10 / max) * 100}%` }} aria-hidden />
          <span className="absolute -top-5 -translate-x-1/2 text-[10px] font-semibold" style={{ left: `${(10 / max) * 100}%` }}>
            ₹10
          </span>
        </div>
      </div>
    </section>
  );
}

function BreakdownTable({ title, rows, label }: { title: string; rows: Breakdown[]; label: (k: string) => string }) {
  return (
    <section aria-label={title} className="min-w-0 rounded-xl border border-border bg-card p-3">
      <h2 className="mb-2 text-sm font-semibold">{title}</h2>
      <div className="overflow-x-auto">
        <table className="w-full text-sm xl:text-[13px] 2xl:text-sm">
          <thead className="text-left text-[11px] uppercase tracking-wide text-muted-foreground">
            <tr>
              <th className="py-1 pr-2 font-medium">{title.replace("By ", "")}</th>
              <th className="py-1 pr-2 text-right font-medium">Contacted</th>
              <th className="py-1 pr-2 text-right font-medium">Resolved</th>
              <th className="py-1 pr-2 text-right font-medium">Rescued</th>
              <th className="py-1 text-right font-medium">Rescued %</th>
            </tr>
          </thead>
          <tbody className="tabular-nums">
            {rows.map((r) => (
              <tr key={r.key} className="border-t border-border">
                <td className="py-1.5 pr-2">{label(r.key)}</td>
                <td className="py-1.5 pr-2 text-right">{formatNumber(r.contacted)}</td>
                <td className="py-1.5 pr-2 text-right">{formatNumber(r.resolved)}</td>
                <td className="py-1.5 pr-2 text-right">{formatNumber(r.rescued)}</td>
                <td className="py-1.5 text-right">
                  <span className="inline-flex items-center gap-2">
                    <span className="hidden h-1.5 w-16 overflow-hidden rounded-full bg-muted sm:inline-block xl:hidden 2xl:inline-block" aria-hidden>
                      <span className="block h-full rounded-full" style={{ width: `${r.rescued_pct * 100}%`, background: SERIES[0] }} />
                    </span>
                    {formatPct(r.rescued_pct)}
                  </span>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function MetricsBody({ data }: { data: NonNullable<ReturnType<typeof useMetrics>["data"]> }) {
  const funnel = data.funnel.map((f) => ({ ...f, label: STAGE_LABEL[f.stage] }));
  const hist = data.ttr_histogram.map((h) => ({ ...h, label: bucketLabel(h.bucket_s) }));
  return (
    <>
      <KpiGrid k={data.kpis} />
      <div className="grid gap-3 lg:grid-cols-2">
        <ChartFrame title="Rescue funnel" description="From NDR to a confirmed TMS write">
          <ResponsiveContainer>
            <BarChart data={funnel} layout="vertical" margin={{ left: 8, right: 40 }}>
              <CartesianGrid {...GRID} horizontal={false} vertical />
              <XAxis type="number" {...AXIS} />
              <YAxis type="category" dataKey="label" width={104} {...AXIS} />
              <Tooltip {...TOOLTIP} formatter={(v) => [formatNumber(Number(v)), "Shipments"]} />
              <Bar dataKey="count" fill={SERIES[0]} radius={[0, 4, 4, 0]} barSize={22} isAnimationActive={false}>
                <LabelList dataKey="count" position="right" fontSize={11} fill="var(--color-foreground)" />
              </Bar>
            </BarChart>
          </ResponsiveContainer>
        </ChartFrame>
        <ChartFrame title="Time to resolve" description={data.kpis.resolved ? "First message to confirmed write" : "Nothing resolved in this period yet"}>
          <ResponsiveContainer>
            <BarChart data={hist} margin={{ top: 8, right: 8 }}>
              <CartesianGrid {...GRID} />
              <XAxis dataKey="label" {...AXIS} />
              <YAxis allowDecimals={false} width={32} {...AXIS} />
              <Tooltip {...TOOLTIP} formatter={(v) => [formatNumber(Number(v)), "Conversations"]} />
              <Bar dataKey="count" fill={SERIES[0]} radius={[4, 4, 0, 0]} isAnimationActive={false} />
            </BarChart>
          </ResponsiveContainer>
        </ChartFrame>
      </div>
      <CostPanel k={data.kpis} />
      <div className="grid gap-3 xl:grid-cols-3">
        <BreakdownTable title="By reason" rows={data.by_reason} label={(k) => REASON_LABEL[k as ReasonCode] ?? k} />
        <BreakdownTable title="By language" rows={data.by_language} label={(k) => LANG_LABEL[k as Lang] ?? k} />
        <BreakdownTable title="By brand" rows={data.by_brand} label={(k) => k} />
      </div>
    </>
  );
}
