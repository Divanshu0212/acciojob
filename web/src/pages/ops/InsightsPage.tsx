import { Ghost, Lightbulb, MapPin } from "lucide-react";
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { useInsights } from "@/api/hooks";
import { AXIS, ChartFrame, GRID, LegendItem, SERIES, TOOLTIP } from "@/components/charts";
import { ErrorBox, Loading, PageHeader } from "@/components/states";
import { cn, formatINR, formatNumber, formatPct } from "@/lib/utils";

const hh = (h: number) => `${String(h).padStart(2, "0")}:00`;

export default function InsightsPage() {
  const q = useInsights();
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorBox error={q.error} />;
  const d = q.data;
  const maxShare = Math.max(0.01, ...d.ghost.by_hour.map((h) => (h.ndrs ? h.disputed / h.ndrs : 0)));
  return (
    <div className="flex flex-col gap-4">
      <PageHeader title="Insights" description="Ghost-attempt radar and RTO prevention: fix the cause, not just the symptom." />

      <section aria-label="Disputed share by hour" className="rounded-xl border border-border bg-card p-3">
        <h2 className="flex items-center gap-1.5 text-sm font-semibold">
          <Ghost className="size-4 text-violet-600" aria-hidden /> Ghost-attempt heatmap (IST hour of the logged attempt)
        </h2>
        <p className="text-xs text-muted-foreground">Darker = larger share of attempts the customer disputed (“nobody came / no call”).</p>
        <div className="mt-3 overflow-x-auto">
          <div className="grid min-w-[560px] grid-cols-[repeat(24,minmax(0,1fr))] gap-0.5">
            {d.ghost.by_hour.map((h) => {
              const share = h.ndrs ? h.disputed / h.ndrs : 0;
              return (
                <div key={h.hour} className="flex flex-col items-center gap-1">
                  <div
                    className="h-10 w-full rounded-sm"
                    style={{ background: `color-mix(in oklab, var(--color-chart-1) ${Math.round(8 + (share / maxShare) * 92)}%, var(--color-card))` }}
                    title={`${hh(h.hour)}: ${h.disputed}/${h.ndrs} disputed (${formatPct(share)})`}
                    role="img"
                    aria-label={`${hh(h.hour)}: ${formatPct(share)} disputed`}
                  />
                  <span className={cn("text-[10px] text-muted-foreground", h.hour % 3 !== 0 && "invisible")}>{h.hour}</span>
                </div>
              );
            })}
          </div>
        </div>
      </section>

      <ChartFrame
        title="NDRs vs disputed attempts by hour"
        description="Night attempts (22:00–06:00) are disputed far more often"
        height={260}
        legend={
          <span className="flex gap-3">
            <LegendItem color={SERIES[0]} label="NDRs" />
            <LegendItem color={SERIES[1]} label="Disputed" />
          </span>
        }
      >
        <ResponsiveContainer>
          <BarChart data={d.ghost.by_hour.map((h) => ({ ...h, label: hh(h.hour) }))} margin={{ top: 8, right: 8 }} barGap={2}>
            <CartesianGrid {...GRID} />
            <XAxis dataKey="hour" {...AXIS} interval={2} />
            <YAxis width={32} {...AXIS} />
            <Tooltip {...TOOLTIP} labelFormatter={(h) => hh(Number(h))} />
            <Bar dataKey="ndrs" name="NDRs" fill={SERIES[0]} radius={[3, 3, 0, 0]} isAnimationActive={false} />
            <Bar dataKey="disputed" name="Disputed" fill={SERIES[1]} radius={[3, 3, 0, 0]} isAnimationActive={false} />
          </BarChart>
        </ResponsiveContainer>
      </ChartFrame>

      <div className="grid gap-3 lg:grid-cols-2">
        <section aria-label="Ghost attempts by pincode" className="min-w-0 rounded-xl border border-border bg-card p-3">
          <h2 className="mb-2 text-sm font-semibold">Pincodes to raise with the courier</h2>
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="text-left text-[11px] uppercase tracking-wide text-muted-foreground">
                <tr>
                  <th className="py-1 pr-2 font-medium">Pincode</th>
                  <th className="py-1 pr-2 font-medium">City</th>
                  <th className="py-1 pr-2 text-right font-medium">NDRs</th>
                  <th className="py-1 pr-2 text-right font-medium">Night share</th>
                  <th className="py-1 text-right font-medium">Disputed</th>
                </tr>
              </thead>
              <tbody className="tabular-nums">
                {d.ghost.by_pincode.map((p) => (
                  <tr key={p.pincode} className="border-t border-border">
                    <td className="py-1.5 pr-2 font-mono">{p.pincode}</td>
                    <td className="py-1.5 pr-2">{p.city}</td>
                    <td className="py-1.5 pr-2 text-right">{formatNumber(p.ndrs)}</td>
                    <td className={cn("py-1.5 pr-2 text-right", p.night_share >= 0.4 && "font-semibold text-amber-700 dark:text-amber-400")}>{formatPct(p.night_share)}</td>
                    <td className="py-1.5 text-right">{formatNumber(p.disputed)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
        <section aria-label="Address hotspots" className="min-w-0 rounded-xl border border-border bg-card p-3">
          <h2 className="mb-2 flex items-center gap-1.5 text-sm font-semibold">
            <MapPin className="size-4" aria-hidden /> Address hotspots
          </h2>
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="text-left text-[11px] uppercase tracking-wide text-muted-foreground">
                <tr>
                  <th className="py-1 pr-2 font-medium">Pincode</th>
                  <th className="py-1 pr-2 font-medium">City</th>
                  <th className="py-1 pr-2 text-right font-medium">Address NDRs</th>
                  <th className="py-1 text-right font-medium">Needed landmark</th>
                </tr>
              </thead>
              <tbody className="tabular-nums">
                {d.address_hotspots.map((p) => (
                  <tr key={p.pincode} className="border-t border-border">
                    <td className="py-1.5 pr-2 font-mono">{p.pincode}</td>
                    <td className="py-1.5 pr-2">{p.city}</td>
                    <td className="py-1.5 pr-2 text-right">{formatNumber(p.address_ndrs)}</td>
                    <td className="py-1.5 text-right">
                      {formatNumber(p.landmark_needed)} <span className="text-muted-foreground">({formatPct(p.address_ndrs ? p.landmark_needed / p.address_ndrs : 0)})</span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      </div>

      <section aria-label="Recommendations" className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
        {d.recommendations.map((r) => (
          <article key={r.title} className="flex flex-col gap-1.5 rounded-xl border border-border bg-card p-4">
            <Lightbulb className="size-5 text-amber-500" aria-hidden />
            <h3 className="text-sm font-semibold">{r.title}</h3>
            <p className="text-sm text-muted-foreground">{r.detail}</p>
            {r.impact_inr ? <p className="mt-auto pt-1 text-sm font-medium text-emerald-700 dark:text-emerald-400">≈ {formatINR(r.impact_inr)} / month RTO avoided</p> : null}
          </article>
        ))}
      </section>
    </div>
  );
}
