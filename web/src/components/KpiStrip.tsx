import { useKpis } from "@/api/hooks";
import { formatDuration, formatINR, formatNumber, formatPct } from "@/lib/utils";
import { Kpi } from "./Kpi";

export function KpiStrip() {
  const { data: k } = useKpis();
  return (
    <section aria-label="Live KPIs" className="grid grid-cols-3 gap-2 xl:grid-cols-6">
      <Kpi label="Contacted" value={formatNumber(k?.contacted)} sub={k ? `${formatNumber(k.replied)} replied` : undefined} />
      <Kpi label="Reply rate" value={formatPct(k?.reply_rate)} />
      <Kpi label="Rescued" value={formatPct(k?.rescued_pct)} sub={k ? `${formatNumber(k.rescued)} ${k.rescued === 1 ? "shipment" : "shipments"}` : undefined} tone={k?.rescued ? "good" : undefined} />
      <Kpi label="Median TTR" value={formatDuration(k?.median_ttr_s)} sub={k?.p90_ttr_s ? `P90 ${formatDuration(k.p90_ttr_s)}` : undefined} />
      <Kpi label="Takeover" value={formatPct(k?.takeover_pct)} />
      <Kpi
        label="₹ / rescue"
        value={formatINR(k?.cost_per_rescue_inr, true)}
        sub={k?.cost_per_rescue_inr == null ? "no rescue yet" : "target ₹10"}
        tone={k?.cost_per_rescue_inr != null ? (k.cost_per_rescue_inr <= 10 ? "good" : "warn") : undefined}
      />
    </section>
  );
}
