import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import { applyOpsEvent, applyQueueUpdate, keys, matchesFilters, mergeChatMessages, upsertInList, type ListData } from "@/api/cache";
import type { ConversationDetail, ConversationSummary, Kpis, Message, Metrics } from "@/api/types";

const summary = (over: Partial<ConversationSummary> = {}): ConversationSummary => ({
  id: "c-1",
  ndr_event_id: "n-1",
  view: "in_progress",
  awb: "DLV46F80000001",
  brand: "ChaiCraft",
  reason_code: "CUSTOMER_NOT_REACHABLE",
  courier_remark: "Call not answered",
  language: "hi",
  state: "OPENED",
  owner: "agent",
  outcome: null,
  cod_amount: 499,
  attempt_no: 1,
  priority: 10,
  flags: [],
  attempted_at: "2026-12-22T04:00:00Z",
  opened_at: "2026-12-22T04:03:00Z",
  last_message_at: null,
  last_message_preview: null,
  sla_due_at: null,
  resolved_at: null,
  chat_url: "/c/c-1?t=x",
  ...over,
});
const list = (items: ConversationSummary[]): ListData => ({ pages: [{ items, next_cursor: null, total: items.length }], pageParams: [null] });
const waiting = (id: string, priority: number, over: Partial<ConversationSummary> = {}) =>
  summary({
    id,
    ndr_event_id: id,
    view: "waiting",
    state: "QUEUED",
    priority,
    opened_at: null,
    chat_url: "",
    queue: { contact_at: "2026-12-22T04:00:00Z", source: "poll", ghost_signals: [], language_known: true, starting: false, start_failed: false },
    ...over,
  });
const ids = (d: ListData | undefined) => d!.pages.flatMap((p) => p.items.map((i) => i.id));
const msg = (over: Partial<Message> = {}): Message => ({
  id: "m-1",
  direction: "out",
  sender: "agent",
  text: "नमस्ते",
  channel: "webchat",
  created_at: "2026-12-22T04:05:00Z",
  ...over,
});
const detail = (): ConversationDetail => ({
  conversation: { ...summary(), customer_name: "Test Kumar", phone_masked: "98XXXXXX01", address: "House 1, Delhi 110092", items: "Tea" },
  messages: [],
  timeline: [],
  writes: [],
  trace: [],
});

describe("matchesFilters / upsertInList", () => {
  it("matches state lists, flags, rescued outcome alias and AWB search", () => {
    const s = summary({ state: "RESOLVED", flags: ["ghost_attempt"], outcome: { action: "reattempt", status: "written" } });
    expect(matchesFilters(s, { state: "RESOLVED" })).toBe(true);
    expect(matchesFilters(s, { flag: "ghost_attempt", outcome: "rescued" })).toBe(true);
    expect(matchesFilters(s, { outcome: "rto" })).toBe(false);
    expect(matchesFilters(s, { q: "dlv46" })).toBe(true); // AWB prefix, like the server
    expect(matchesFilters(s, { q: "0001" })).toBe(false);
    expect(matchesFilters(s, { view: "needs_human" })).toBe(false);
    expect(matchesFilters(summary({ resolved_at: "2026-12-22T19:00:00Z" }), { resolved_from: "2026-12-23" })).toBe(true); // 00:30 IST
    expect(matchesFilters(s, { resolved_from: "2026-12-23" })).toBe(false);
    expect(matchesFilters(s, { q: "zzz" })).toBe(false);
  });

  it("replaces an existing row, inserts new matching rows and drops rows that stop matching", () => {
    const data = list([summary()]);
    const replaced = upsertInList(data, summary({ state: "COLLECTING" }), {})!;
    expect(replaced.pages[0].items[0].state).toBe("COLLECTING");

    const inserted = upsertInList(data, summary({ id: "c-2", priority: 99 }), {})!;
    expect(ids(inserted)).toEqual(["c-2", "c-1"]);
    expect(inserted.pages[0].total).toBe(2);

    const filtered = list([summary({ flags: ["needs_human"] })]);
    const dropped = upsertInList(filtered, summary({ flags: [] }), { flag: "needs_human" })!;
    expect(dropped.pages[0].items).toHaveLength(0);

    const ignored = upsertInList(list([]), summary({ id: "c-9", language: "ta" }), { language: "hi" })!;
    expect(ignored.pages[0].items).toHaveLength(0);
  });
});

describe("waiting queue", () => {
  const paged = (next: string | null): ListData => ({
    pages: [
      { items: [waiting("n-9", 900), waiting("n-7", 700)], next_cursor: "x", total: 4 },
      { items: [waiting("n-5", 500), waiting("n-3", 300)], next_cursor: next, total: 4 },
    ],
    pageParams: [null, "x"],
  });

  it("puts new NDRs where the server's order has them", () => {
    const u = { added: [waiting("n-8", 800), waiting("n-4", 400), waiting("n-1", 100)], starting: [], stopped: [] };
    const all = applyQueueUpdate(paged(null), u, {})!;
    expect(ids(all)).toEqual(["n-9", "n-8", "n-7", "n-5", "n-4", "n-3", "n-1"]);
    expect(all.pages[0].total).toBe(7);
    // More rows on the server: the last one belongs to a page not loaded yet.
    const partial = applyQueueUpdate(paged("y"), u, {})!;
    expect(ids(partial)).toEqual(["n-9", "n-8", "n-7", "n-5", "n-4", "n-3"]);
    expect(applyQueueUpdate(paged(null), u, { view: "done" })!.pages[0].total).toBe(4);
  });

  it("replaces a waiting NDR by the conversation started from it", () => {
    const conv = summary({ id: "c-7", ndr_event_id: "n-7", priority: 700 });
    const all = upsertInList(paged(null), conv, {})!;
    expect(ids(all)).toEqual(["n-9", "c-7", "n-5", "n-3"]);
    expect(all.pages[0].total).toBe(4);
    const tab = upsertInList(paged(null), conv, { view: "waiting" })!;
    expect(ids(tab)).toEqual(["n-9", "n-5", "n-3"]);
    expect(tab.pages[0].total).toBe(3);
  });

  it("marks requested starts, frees failed ones and removes NDRs that left", () => {
    const row = (d: ListData, id: string) => d.pages.flatMap((p) => p.items).find((i) => i.id === id);
    const started = applyQueueUpdate(paged(null), { added: [], starting: ["n-9", "n-5"], stopped: [] }, {})!;
    expect(row(started, "n-9")!.queue!.starting).toBe(true);
    const after = applyQueueUpdate(started, { added: [], starting: [], stopped: [{ id: "n-9", reason: "tms_unavailable", removed: false }, { id: "n-5", reason: "closed_in_tms", removed: true }] }, {})!;
    expect(row(after, "n-9")!.queue).toMatchObject({ starting: false, start_failed: false });
    expect(ids(after)).toEqual(["n-9", "n-7", "n-3"]);
    expect(after.pages[0].total).toBe(3);
  });

  it("keeps the chosen order for live rows", () => {
    const a = summary({ id: "c-a", sla_due_at: "2026-12-22T05:00:00Z" });
    const b = summary({ id: "c-b", sla_due_at: "2026-12-22T07:00:00Z" });
    const c = summary({ id: "c-c", sla_due_at: null });
    const d = upsertInList(list([a, b, c]), summary({ id: "c-d", sla_due_at: "2026-12-22T06:00:00Z", priority: 1 }), { sort: "sla" });
    expect(ids(d)).toEqual(["c-a", "c-d", "c-b", "c-c"]);
  });
});

describe("applyOpsEvent", () => {
  it("folds conversation.updated into every list and the open detail", () => {
    const qc = new QueryClient();
    qc.setQueryData(keys.conversations({}), list([summary()]));
    qc.setQueryData(keys.conversations({ flag: "needs_human" }), list([]));
    qc.setQueryData(keys.conversation("c-1"), detail());
    applyOpsEvent(qc, { type: "conversation.updated", data: summary({ state: "HANDED_TO_OPS", flags: ["needs_human"] }) });
    expect(qc.getQueryData<ListData>(keys.conversations({}))!.pages[0].items[0].state).toBe("HANDED_TO_OPS");
    expect(qc.getQueryData<ListData>(keys.conversations({ flag: "needs_human" }))!.pages[0].items).toHaveLength(1);
    expect(qc.getQueryData<ConversationDetail>(keys.conversation("c-1"))!.conversation.state).toBe("HANDED_TO_OPS");
    expect(qc.getQueryData<ConversationDetail>(keys.conversation("c-1"))!.conversation.customer_name).toBe("Test Kumar");
  });

  it("appends messages once (dedupe by id) and updates the list preview", () => {
    const qc = new QueryClient();
    qc.setQueryData(keys.conversations({}), list([summary()]));
    qc.setQueryData(keys.conversation("c-1"), detail());
    const ev = { type: "message.created" as const, data: { conversation_id: "c-1", message: msg() } };
    applyOpsEvent(qc, ev);
    applyOpsEvent(qc, ev);
    expect(qc.getQueryData<ConversationDetail>(keys.conversation("c-1"))!.messages).toHaveLength(1);
    expect(qc.getQueryData<ListData>(keys.conversations({}))!.pages[0].items[0].last_message_preview).toBe("नमस्ते");
  });

  it("appends timeline events in time order", () => {
    const qc = new QueryClient();
    qc.setQueryData(keys.conversation("c-1"), detail());
    applyOpsEvent(qc, { type: "timeline.appended", data: { conversation_id: "c-1", event: { id: 2, at: "2026-12-22T05:00:00Z", actor: "tms", type: "tms.write.succeeded", payload: {} } } });
    applyOpsEvent(qc, { type: "timeline.appended", data: { conversation_id: "c-1", event: { id: 1, at: "2026-12-22T04:00:00Z", actor: "agent", type: "message.out", payload: {} } } });
    expect(qc.getQueryData<ConversationDetail>(keys.conversation("c-1"))!.timeline.map((e) => e.id)).toEqual([1, 2]);
  });

  it("metrics.tick updates live KPIs and cached metrics", () => {
    const qc = new QueryClient();
    const k = { contacted: 10, rescued_pct: 0.5 } as Kpis;
    qc.setQueryData<Metrics>(keys.metrics({}), { kpis: { contacted: 1 } as Kpis, by_reason: [], by_language: [], by_brand: [], funnel: [], ttr_histogram: [] });
    applyOpsEvent(qc, { type: "metrics.tick", data: k });
    expect(qc.getQueryData(keys.kpis)).toEqual(k);
    expect(qc.getQueryData<Metrics>(keys.metrics({}))!.kpis.contacted).toBe(10);
  });
});

describe("mergeChatMessages", () => {
  it("replaces the optimistic bubble with the confirmed inbound message and dedupes", () => {
    const optimistic = { ...msg({ id: "tmp-1", direction: "in", sender: "customer", text: "kal shaam", created_at: "2026-12-22T04:06:00Z" }), pending: "sending" as const };
    const confirmed = msg({ id: "m-9", direction: "in", sender: "customer", text: "kal shaam", created_at: "2026-12-22T04:06:01Z" });
    const reply = msg({ id: "m-10", text: "ठीक है", created_at: "2026-12-22T04:06:02Z" });
    const out = mergeChatMessages([msg(), optimistic], [confirmed, reply, reply]);
    expect(out.map((m) => m.id)).toEqual(["m-1", "m-9", "m-10"]);
    expect(out[1].pending).toBeUndefined();
  });
});
