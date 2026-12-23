import type { Breakdown, Kpis, Metrics } from "@/api/types";
import { db, type MockConv } from "./db";

const RESCUE = new Set(["reattempt", "address_update", "prepaid"]);

function isRescued(c: MockConv) {
  return !!c.summary.outcome && RESCUE.has(c.summary.outcome.action) && c.summary.outcome.status === "written";
}

export function computeKpis(convs: MockConv[] = [...db.convs.values()]): Kpis {
  const contacted = convs.filter((c) => c.summary.opened_at).length;
  const replied = convs.filter((c) => c.messages.some((m) => m.direction === "in")).length;
  const resolved = convs.filter((c) => c.summary.resolved_at).length;
  const rescued = convs.filter(isRescued).length;
  const rto = convs.filter((c) => c.summary.outcome?.action === "rto" && c.summary.outcome.status === "written").length;
  const ttrs = convs
    .filter((c) => c.summary.resolved_at && c.summary.opened_at)
    .map((c) => (Date.parse(c.summary.resolved_at!) - Date.parse(c.summary.opened_at!)) / 1000)
    .sort((a, b) => a - b);
  const q = (p: number) => (ttrs.length ? ttrs[Math.min(ttrs.length - 1, Math.floor(p * ttrs.length))] : null);
  const takeovers = convs.filter((c) => c.timeline.some((e) => e.type === "takeover.started")).length;
  const optouts = convs.filter((c) => c.summary.state === "OPTED_OUT").length;
  const outMsgs = convs.reduce((n, c) => n + c.messages.filter((m) => m.direction === "out").length, 0);
  const turns = convs.reduce((n, c) => n + c.trace.length, 0);
  const llmTurns = convs.reduce((n, c) => n + c.trace.filter((t) => t.llm).length, 0);
  const llmCost = llmTurns * 0.06;
  const cost = outMsgs * 0.136 + llmCost;
  return {
    contacted,
    replied,
    reply_rate: contacted ? replied / contacted : 0,
    resolved,
    rescued,
    rescued_pct: contacted ? rescued / contacted : 0,
    rto_confirmed: rto,
    median_ttr_s: q(0.5),
    p90_ttr_s: q(0.9),
    takeover_pct: contacted ? takeovers / contacted : 0,
    optout_pct: contacted ? optouts / contacted : 0,
    cost_total_inr: Math.round(cost * 100) / 100,
    llm_cost_inr: Math.round(llmCost * 100) / 100,
    cost_per_rescue_inr: rescued ? Math.round((cost / rescued) * 100) / 100 : null,
    rto_cost_avoided_inr: rescued * 175,
    llm_turn_share: turns ? llmTurns / turns : 0,
    reattempt_success: null,
    reattempt_results: 0,
    reattempts_waiting: rescued,
  };
}

function breakdown(convs: MockConv[], key: (c: MockConv) => string): Breakdown[] {
  const groups = new Map<string, MockConv[]>();
  for (const c of convs) {
    const k = key(c);
    groups.set(k, [...(groups.get(k) ?? []), c]);
  }
  return [...groups.entries()]
    .map(([k, cs]) => {
      const contacted = cs.filter((c) => c.summary.opened_at).length;
      const rescued = cs.filter(isRescued).length;
      return { key: k, contacted, resolved: cs.filter((c) => c.summary.resolved_at).length, rescued, rescued_pct: contacted ? rescued / contacted : 0 };
    })
    .sort((a, b) => b.contacted - a.contacted);
}

export function computeMetrics(brand?: string): Metrics {
  const convs = [...db.convs.values()].filter((c) => !brand || c.summary.brand === brand);
  const kpis = computeKpis(convs);
  const confirmed = convs.filter((c) => c.summary.outcome && c.summary.outcome.status !== "proposed").length;
  const written = convs.filter((c) => c.summary.outcome?.status === "written").length;
  const buckets = [60, 120, 300, 600, 1200, 1800, 3600, 7200];
  const hist = buckets.map((b) => ({ bucket_s: b, count: 0 }));
  for (const c of convs) {
    if (!c.summary.resolved_at || !c.summary.opened_at) continue;
    const s = (Date.parse(c.summary.resolved_at) - Date.parse(c.summary.opened_at)) / 1000;
    const i = buckets.findIndex((b) => s <= b);
    hist[i === -1 ? hist.length - 1 : i].count += 1;
  }
  return {
    kpis,
    by_reason: breakdown(convs, (c) => c.summary.reason_code),
    by_language: breakdown(convs, (c) => c.summary.language),
    by_brand: breakdown(convs, (c) => c.summary.brand),
    funnel: [
      { stage: "ndr", count: convs.length },
      { stage: "contacted", count: kpis.contacted },
      { stage: "replied", count: kpis.replied },
      { stage: "confirmed", count: confirmed },
      { stage: "written", count: written },
    ],
    ttr_histogram: hist,
  };
}
