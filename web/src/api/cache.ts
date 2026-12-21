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
  Resilience,
  TimelineEvent,
} from "./types";
import { markChanged } from "./changes";

export const keys = {
  me: ["me"] as const,
  conversations: (f: ConversationFilters) => ["conversations", f] as const,
  conversationsAll: ["conversations"] as const,
  conversation: (id: string) => ["conversation", id] as const,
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
  if (f.q) {
    const q = f.q.trim().toLowerCase();
    if (q && !s.awb.toLowerCase().includes(q)) return false;
  }
  return true;
}

/** Replace a summary in a paged list, insert it at the top if new and matching, drop it if it no longer matches. */
export function upsertInList(
  data: ListData | undefined,
  s: ConversationSummary,
  f: ConversationFilters,
): ListData | undefined {
  if (!data) return data;
  const matches = matchesFilters(s, f);
  let found = false;
  const pages = data.pages.map((p) => {
    const idx = p.items.findIndex((i) => i.id === s.id);
    if (idx === -1) return p;
    found = true;
    const items = matches ? p.items.map((i) => (i.id === s.id ? s : i)) : p.items.filter((i) => i.id !== s.id);
    return { ...p, items, total: matches ? p.total : Math.max(0, p.total - 1) };
  });
  if (!found && matches && pages.length > 0) {
    pages[0] = { ...pages[0], items: [s, ...pages[0].items], total: pages[0].total + 1 };
  }
  return { ...data, pages };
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

export function appendMessage<T extends { messages: Message[] }>(d: T | undefined, m: Message): T | undefined {
  if (!d) return d;
  if (d.messages.some((x) => x.id === m.id)) return d;
  const messages = [...d.messages, m].sort((a, b) => a.created_at.localeCompare(b.created_at));
  return { ...d, messages };
}

export function appendTimeline(d: ConversationDetail | undefined, ev: TimelineEvent) {
  if (!d) return d;
  if (d.timeline.some((x) => x.id === ev.id)) return d;
  return { ...d, timeline: [...d.timeline, ev].sort((a, b) => a.at.localeCompare(b.at) || a.id - b.id) };
}

export function applyKpis(m: Metrics | undefined, k: Kpis): Metrics | undefined {
  return m ? { ...m, kpis: k } : m;
}

export function applyOpsEvent(qc: QueryClient, ev: OpsStreamEvent): void {
  switch (ev.type) {
    case "conversation.updated": {
      const s = ev.data;
      for (const [key] of qc.getQueriesData<ListData>({ queryKey: keys.conversationsAll })) {
        const f = (key[1] ?? {}) as ConversationFilters;
        qc.setQueryData<ListData>(key, (d) => upsertInList(d, s, f));
      }
      qc.setQueryData<ConversationDetail>(keys.conversation(s.id), (d) => mergeSummaryIntoDetail(d, s));
      markChanged(s.id);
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
  out = out.sort((a, b) => a.created_at.localeCompare(b.created_at));
  return out;
}
