// Pure functions that fold SSE events into TanStack Query cache entries, plus
// the dispatcher that applies an ops stream event to a QueryClient.
import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import type {
  ConversationDetail,
  ConversationFilters,
  ConversationListResponse,
  ConversationSummary,
  Kpis,
  Message,
  Metrics,
  OpsStreamEvent,
  QueueUpdate,
  Resilience,
  TimelineEvent,
} from "./types";
import { markChanged } from "./changes";
import { istDate } from "@/lib/dates";

export const keys = {
  me: ["me"] as const,
  conversations: (f: ConversationFilters) => ["conversations", f] as const,
  conversationsAll: ["conversations"] as const,
  conversation: (id: string) => ["conversation", id] as const,
  tmsTimeline: (id: string) => ["tms-timeline", id] as const,
  handoff: (id: string) => ["handoff", id] as const,
  incident: (id: string) => ["incident", id] as const,
  incidentTms: (id: string) => ["incident", id, "tms"] as const,
  queueStatus: (f: ConversationFilters) => ["queue-status", f] as const,
  queueStatusAll: ["queue-status"] as const,
  metrics: (p: Record<string, string | undefined>) => ["metrics", p] as const,
  kpis: ["kpis"] as const,
  resilience: ["resilience"] as const,
  insights: ["insights"] as const,
  brands: ["brands"] as const,
  brand: (b: string) => ["brand", b] as const,
  settings: ["settings"] as const,
  privacy: (id: string) => ["privacy", id] as const,
  chat: (id: string, t: string) => ["chat", id, t] as const,
};

export type ListData = InfiniteData<ConversationListResponse, string | null>;

const RESCUE_ACTIONS = new Set(["reattempt", "address_update", "prepaid"]);

/** Client-side mirror of the server's list filters (used for live inserts). */
export function matchesFilters(s: ConversationSummary, f: ConversationFilters): boolean {
  if (f.view && s.view !== f.view) return false;
  if (f.state && !f.state.split(",").includes(s.state)) return false;
  if (f.reason && s.reason_code !== f.reason) return false;
  if (f.language && s.language !== f.language) return false;
  if (f.brand && s.brand !== f.brand) return false;
  if (f.flag && !s.flags.includes(f.flag as ConversationSummary["flags"][number])) return false;
  if (f.outcome) {
    const a = s.outcome?.action ?? "none";
    if (f.outcome === "rescued") {
      if (!RESCUE_ACTIONS.has(a)) return false;
    } else if (a !== f.outcome) return false;
  }
  if (f.resolved_from && !(s.resolved_at && istDate(new Date(s.resolved_at)) >= f.resolved_from)) return false;
  if (f.q) {
    const q = f.q.trim().toLowerCase();
    if (q && !s.awb.toLowerCase().startsWith(q)) return false;
  }
  return true;
}

const time = (t: string | null | undefined) => (t ? Date.parse(t) : null);

/** Mirror of the server's sort keys: rows are ordered by this, highest first. */
export function sortKey(s: ConversationSummary, sort: ConversationFilters["sort"]): number {
  switch (sort) {
    case "sla":
      return -(time(s.sla_due_at) ?? Number.MAX_SAFE_INTEGER);
    case "oldest":
      return -(time(s.attempted_at) ?? 0);
    case "recent":
      return time(s.last_message_at) ?? time(s.opened_at) ?? time(s.attempted_at) ?? 0;
    default:
      return s.priority;
  }
}

/** Put a row where the server's order has it; rows that belong on a page not loaded yet are left out. */
function insertSorted(pages: ConversationListResponse[], s: ConversationSummary, sort: ConversationFilters["sort"]) {
  const k = sortKey(s, sort);
  for (let p = 0; p < pages.length; p++) {
    const at = pages[p].items.findIndex((i) => sortKey(i, sort) < k);
    if (at !== -1) {
      pages[p] = { ...pages[p], items: [...pages[p].items.slice(0, at), s, ...pages[p].items.slice(at)] };
      return;
    }
  }
  const last = pages.length - 1;
  if (last >= 0 && !pages[last].next_cursor) pages[last] = { ...pages[last], items: [...pages[last].items, s] };
}

/**
 * Apply one changed row to a paged list: it moves to its sorted place, is
 * dropped if it no longer matches, and a conversation replaces the waiting
 * NDR it was started from.
 */
export function upsertInList(data: ListData | undefined, s: ConversationSummary, f: ConversationFilters): ListData | undefined {
  if (!data) return data;
  const same = (i: ConversationSummary) => i.id === s.id || (!!i.queue && !s.queue && i.id === s.ndr_event_id);
  let removed = 0;
  const pages = data.pages.map((p) => {
    const items = p.items.filter((i) => !same(i));
    removed += p.items.length - items.length;
    return items.length === p.items.length ? p : { ...p, items };
  });
  const matches = matchesFilters(s, f);
  if (matches) insertSorted(pages, s, f.sort);
  const delta = (matches ? 1 : 0) - removed;
  return { ...data, pages: delta ? pages.map((p) => ({ ...p, total: Math.max(0, p.total + delta) })) : pages };
}

/** Fold a queue.updated event into a paged list. */
export function applyQueueUpdate(data: ListData | undefined, u: QueueUpdate, f: ConversationFilters): ListData | undefined {
  if (!data) return data;
  let out: ListData | undefined = data;
  for (const s of u.added) out = upsertInList(out, s, f);
  const starting = new Set(u.starting);
  const stopped = new Map(u.stopped.map((x) => [x.id, x]));
  if (!out || (!starting.size && !stopped.size)) return out;
  let gone = 0;
  const pages = out.pages.map((p) => {
    const items = p.items.flatMap((i) => {
      if (!i.queue) return [i];
      const stop = stopped.get(i.id);
      if (stop?.removed) {
        gone += 1;
        return [];
      }
      if (stop) return [{ ...i, queue: { ...i.queue, starting: false, start_failed: i.queue.start_failed || stop.reason === "start_failed" } }];
      return starting.has(i.id) ? [{ ...i, queue: { ...i.queue, starting: true } }] : [i];
    });
    return { ...p, items };
  });
  return { ...out, pages: gone ? pages.map((p) => ({ ...p, total: Math.max(0, p.total - gone) })) : pages };
}

export function patchListItem(
  data: ListData | undefined,
  id: string,
  patch: Partial<ConversationSummary>,
): ListData | undefined {
  if (!data) return data;
  return {
    ...data,
    pages: data.pages.map((p) => ({
      ...p,
      items: p.items.map((i) => (i.id === id ? { ...i, ...patch } : i)),
    })),
  };
}

export function mergeSummaryIntoDetail(d: ConversationDetail | undefined, s: ConversationSummary) {
  if (!d || d.conversation.id !== s.id) return d;
  return { ...d, conversation: { ...d.conversation, ...s } };
}

/** Oldest first. Timestamps are compared as times: servers may write different offsets. */
export const byTime = (a: string, b: string) => Date.parse(a) - Date.parse(b);

export function appendMessage<T extends { messages: Message[] }>(d: T | undefined, m: Message): T | undefined {
  if (!d) return d;
  if (d.messages.some((x) => x.id === m.id)) return d;
  const messages = [...d.messages, m].sort((a, b) => byTime(a.created_at, b.created_at));
  return { ...d, messages };
}

export function appendTimeline(d: ConversationDetail | undefined, ev: TimelineEvent) {
  if (!d) return d;
  if (d.timeline.some((x) => x.id === ev.id)) return d;
  return { ...d, timeline: [...d.timeline, ev].sort((a, b) => byTime(a.at, b.at) || a.id - b.id) };
}

export function applyKpis(m: Metrics | undefined, k: Kpis): Metrics | undefined {
  return m ? { ...m, kpis: k } : m;
}

// Refetches that follow live events are batched: a burst of events (a page of
// 50 new NDRs, one customer turn) costs one request.
const REFRESH_DELAY_MS = 600;
const pendingRefresh = new WeakMap<QueryClient, Map<string, ReturnType<typeof setTimeout>>>();

function refreshSoon(qc: QueryClient, queryKey: readonly unknown[]) {
  let timers = pendingRefresh.get(qc);
  if (!timers) pendingRefresh.set(qc, (timers = new Map()));
  const k = JSON.stringify(queryKey);
  if (timers.has(k)) return;
  timers.set(
    k,
    setTimeout(() => {
      timers.delete(k);
      void qc.invalidateQueries({ queryKey });
    }, REFRESH_DELAY_MS),
  );
}

export function applyOpsEvent(qc: QueryClient, ev: OpsStreamEvent): void {
  switch (ev.type) {
    case "queue.updated": {
      for (const [key] of qc.getQueriesData<ListData>({ queryKey: keys.conversationsAll })) {
        const f = (key[1] ?? {}) as ConversationFilters;
        qc.setQueryData<ListData>(key, (d) => applyQueueUpdate(d, ev.data, f));
      }
      ev.data.added.forEach((s) => markChanged(s.id));
      refreshSoon(qc, keys.queueStatusAll);
      return;
    }
    case "conversation.updated": {
      const s = ev.data;
      for (const [key] of qc.getQueriesData<ListData>({ queryKey: keys.conversationsAll })) {
        const f = (key[1] ?? {}) as ConversationFilters;
        qc.setQueryData<ListData>(key, (d) => upsertInList(d, s, f));
      }
      qc.setQueryData<ConversationDetail>(keys.conversation(s.id), (d) => mergeSummaryIntoDetail(d, s));
      markChanged(s.id);
      // The Decision Trace, the write ledger and the handoff card change with
      // the conversation but are not part of the event.
      refreshSoon(qc, keys.conversation(s.id));
      refreshSoon(qc, keys.handoff(s.id));
      refreshSoon(qc, keys.queueStatusAll);
      return;
    }
    case "message.created": {
      const { conversation_id, message } = ev.data;
      qc.setQueryData<ConversationDetail>(keys.conversation(conversation_id), (d) => appendMessage(d, message));
      for (const [key] of qc.getQueriesData<ListData>({ queryKey: keys.conversationsAll })) {
        qc.setQueryData<ListData>(key, (d) =>
          patchListItem(d, conversation_id, {
            last_message_at: message.created_at,
            last_message_preview: message.text.slice(0, 120),
          }),
        );
      }
      markChanged(conversation_id);
      return;
    }
    case "timeline.appended": {
      const { conversation_id, event } = ev.data;
      qc.setQueryData<ConversationDetail>(keys.conversation(conversation_id), (d) => appendTimeline(d, event));
      if (event.type.startsWith("tms.write.")) refreshSoon(qc, keys.tmsTimeline(conversation_id));
      return;
    }
    case "metrics.tick": {
      qc.setQueryData<Kpis>(keys.kpis, ev.data);
      for (const [key] of qc.getQueriesData<Metrics>({ queryKey: ["metrics"] })) {
        qc.setQueryData<Metrics>(key, (m) => applyKpis(m, ev.data));
      }
      return;
    }
    case "resilience.tick": {
      qc.setQueryData<Resilience>(keys.resilience, ev.data);
      return;
    }
  }
}

// ---------- customer chat ----------

export interface PendingMessage extends Message {
  pending?: "sending" | "sent" | "failed";
  client_msg_id?: string;
}

/**
 * Merge server messages into the chat transcript. A confirmed inbound
 * customer message replaces the oldest optimistic bubble with the same text
 * (the contract's Message has no client_msg_id echo).
 */
export function mergeChatMessages(current: PendingMessage[], incoming: Message[]): PendingMessage[] {
  let out = [...current];
  for (const m of incoming) {
    if (out.some((x) => x.id === m.id)) continue;
    if (m.direction === "in") {
      const idx = out.findIndex((x) => x.pending && x.text === m.text);
      if (idx !== -1) {
        out[idx] = { ...m };
        continue;
      }
    }
    out.push(m);
  }
  out = out.sort((a, b) => byTime(a.created_at, b.created_at));
  return out;
}
