// Fake SSE bus for mock mode: same event names and payloads as the backend.
import type { OpsStreamEvent } from "@/api/types";
import { CHIP, SAMPLE_REPLY, l4 } from "./strings";
import { activeCalls, customerTurn, db, rand, seed, setEmitter, startConversation, publish } from "./db";
import { computeKpis } from "./metrics";

type Listener = (type: string, data: unknown, id: string | null) => void;
const listeners = new Map<string, Set<Listener>>();
let seq = 1;
let timers: ReturnType<typeof setInterval>[] = [];

function dispatch(channel: string, type: string, data: unknown) {
  const ls = listeners.get(channel);
  if (!ls) return;
  const id = String(seq++);
  // deliver async, like a network
  setTimeout(() => ls.forEach((l) => l(type, structuredClone(data), id)), 30);
}

setEmitter({
  ops: (e: OpsStreamEvent) => dispatch("ops", e.type, e.data),
  chat: (convId, type, data) => dispatch(`chat:${convId}`, type, data),
});

// Mock state lives in each tab. So that "Call customer" in an ops tab can ring
// the customer chat open in another tab, call events are bridged across tabs.
const bridge: BroadcastChannel | null = typeof BroadcastChannel !== "undefined" ? new BroadcastChannel("dellivery-mock") : null;
if (bridge) {
  bridge.onmessage = (e: MessageEvent<{ convId: string; data: { call_id: string } }>) => {
    activeCalls.set(e.data.data.call_id, e.data.convId);
    dispatch(`chat:${e.data.convId}`, "call", e.data.data);
  };
}

export function emitChat(convId: string, type: string, data: unknown) {
  dispatch(`chat:${convId}`, type, data);
  if (type === "call") bridge?.postMessage({ convId, data });
}

function channelOf(url: string): string | null {
  const path = url.split("?")[0];
  if (path === "/api/ops/stream") return "ops";
  const m = path.match(/^\/api\/chat\/conversations\/([^/]+)\/stream$/);
  return m ? `chat:${decodeURIComponent(m[1])}` : null;
}

export function subscribe(url: string, cb: Listener): () => void {
  const ch = channelOf(url);
  if (!ch) return () => {};
  seed();
  if (!listeners.has(ch)) listeners.set(ch, new Set());
  listeners.get(ch)!.add(cb);
  if (ch === "ops") startTicker();
  return () => {
    listeners.get(ch)?.delete(cb);
    if (ch === "ops" && !listeners.get("ops")?.size) stopTicker();
  };
}

/** One step of simulated customer activity on a random live conversation. */
export function simulateActivity(now = new Date()) {
  const live = db.order
    .map((id) => db.convs.get(id)!)
    .filter((c) => ["QUEUED", "OPENED", "REMINDED", "COLLECTING", "CONFIRMING"].includes(c.summary.state) && c.summary.owner === "agent");
  if (!live.length) return;
  const c = live[Math.floor(rand() * live.length)];
  const lg = l4(c.summary.language);
  if (c.summary.state === "QUEUED") {
    startConversation(c, now);
    publish(c);
    return;
  }
  const chips = Object.entries(c.chipMap);
  let text: string;
  if (c.summary.state === "CONFIRMING") text = CHIP.yes[lg];
  else if (c.summary.state === "COLLECTING" && chips.length) text = chips[Math.floor(rand() * chips.length)][0];
  else if (c.summary.reason_code === "ADDRESS_ISSUE" && c.summary.state === "COLLECTING")
    text = SAMPLE_REPLY.ADDRESS_ISSUE[lg].replace(/\b(\d{5})\b/, (m) => (m.startsWith("6") ? "600040" : "110092"));
  else text = SAMPLE_REPLY[c.summary.reason_code][lg];
  customerTurn(c, text, now);
}

function resilienceTick() {
  const r = db.resilience;
  const chaos = db.settings.chaos;
  const n = 3 + Math.floor(rand() * 5);
  for (let i = 0; i < n; i++) {
    const roll = rand();
    let status = 200;
    if (chaos.enabled) {
      if (roll < chaos.p500) status = 500;
      else if (roll < chaos.p500 + chaos.p429) status = 429;
      else if (roll < chaos.p500 + chaos.p429 + chaos.p_lost_response) status = 0;
    } else if (roll < 0.02) status = 429;
    else if (roll < 0.03) status = 503;
    const attempt = status === 200 ? 1 : 1 + Math.floor(rand() * 2);
    const key = status === 0 ? "error" : String(status);
    r.calls.by_status[key] = (r.calls.by_status[key] ?? 0) + 1;
    r.calls.total += 1;
    if (status !== 200) r.calls.retries += 1;
    if (status === 0 && rand() < 0.6) {
      r.writes.reconciled += 1;
      r.writes.duplicates_prevented += 1;
    }
    const isWrite = rand() < 0.3;
    r.recent.unshift({
      at: new Date().toISOString(),
      method: isWrite ? "POST" : "GET",
      path: isWrite ? `/v1/shipments/DLV46F8${900100 + Math.floor(rand() * 9000)}/reattempt` : `/v1/ndr?awb=DLV46F8${900100 + Math.floor(rand() * 9000)}`,
      status,
      attempt,
      latency_ms: Math.round(80 + rand() * 300 + (chaos.enabled ? chaos.latency_ms : 0)),
    });
  }
  r.recent = r.recent.slice(0, 50);
  for (const k of r.keys) {
    k.tokens = Math.max(0, Math.min(k.burst, k.tokens + Math.round(rand() * 2 - 1 - (chaos.enabled ? 0.5 : 0))));
    k.waiting = { p0: rand() < 0.2 ? 1 : 0, p1: Math.floor(rand() * 3), p2: Math.floor(rand() * (chaos.enabled ? 12 : 5)) };
    const fails = chaos.enabled ? chaos.p500 + chaos.p429 : 0;
    k.breaker = fails > 0.4 ? "open" : fails > 0.2 ? (rand() < 0.5 ? "half-open" : "closed") : "closed";
    k.paused_until = k.tokens === 0 ? new Date(Date.now() + 12_000).toISOString() : null;
  }
  r.chaos = db.settings.chaos;
  dispatch("ops", "resilience.tick", r);
}

function startTicker() {
  if (timers.length) return;
  timers = [
    setInterval(() => simulateActivity(), 4000),
    setInterval(() => dispatch("ops", "metrics.tick", computeKpis()), 10_000),
    setInterval(resilienceTick, 5000),
  ];
}
function stopTicker() {
  timers.forEach(clearInterval);
  timers = [];
}
