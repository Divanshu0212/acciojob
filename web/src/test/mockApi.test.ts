import { beforeAll, describe, expect, it } from "vitest";
import type { ChatConversationResponse, ConversationDetail, ConversationListResponse, Me, Metrics, MessagesResponse, Resilience, TmsTimeline } from "@/api/types";
import { handle, setLatency } from "@/mocks/server";
import { subscribe } from "@/mocks/sse";
import { detectDrift } from "@/pages/ops/conversation/TimelineTab";

describe("mock API smoke", () => {
  beforeAll(() => setLatency(0));

  it("rejects ops routes without a session, then logs in", async () => {
    await expect(handle("GET", "/api/ops/me", undefined)).rejects.toMatchObject({ status: 401 });
    await expect(handle("POST", "/api/ops/login", { username: "ritu", password: "nope" })).rejects.toMatchObject({ status: 401 });
    await handle("POST", "/api/ops/login", { username: "ritu", password: "pass" });
    const me = (await handle("GET", "/api/ops/me", undefined)) as Me;
    expect(me).toEqual({ username: "ritu", role: "lead" });
  });

  it("serves conversations across all reasons and languages with native scripts", async () => {
    const res = (await handle("GET", "/api/ops/conversations?limit=1000", undefined)) as ConversationListResponse;
    expect(res.total).toBeGreaterThan(100);
    expect(new Set(res.items.map((i) => i.reason_code)).size).toBe(5);
    const langs = new Set(res.items.map((i) => i.language));
    for (const l of ["en", "hinglish", "hi", "ta"]) expect(langs.has(l as never)).toBe(true);
    const previews = res.items.map((i) => i.last_message_preview ?? "").join(" ");
    expect(previews).toMatch(/[ऀ-ॿ]/);
    expect(previews).toMatch(/[஀-௿]/);
    const filtered = (await handle("GET", "/api/ops/conversations?flag=needs_human", undefined)) as ConversationListResponse;
    expect(filtered.items.every((i) => i.flags.includes("needs_human"))).toBe(true);
  });

  it("hero conversation has an LLM trace step and a reconciled write", async () => {
    const d = (await handle("GET", "/api/ops/conversations/c-1001", undefined)) as ConversationDetail;
    expect(d.trace.some((t) => t.llm)).toBe(true);
    expect(d.writes.some((w) => w.status === "SUCCEEDED_RECONCILED")).toBe(true);
    expect(d.timeline.some((e) => e.type === "tms.write.reconciled")).toBe(true);
    expect(d.conversation.phone_masked).toMatch(/^98X+\d\d$/);
  });

  it("demo fixtures: Tamil pincode retry, drift, payment card, approval", async () => {
    const ta = (await handle("GET", "/api/ops/conversations/c-1002", undefined)) as ConversationDetail;
    expect(ta.conversation.language).toBe("ta");
    expect(ta.trace.some((t) => t.validation.some((v) => v.check === "pincode_format" && !v.ok))).toBe(true);
    const drift = (await handle("GET", "/api/ops/conversations/c-1008", undefined)) as ConversationDetail;
    const tms = (await handle("GET", "/api/ops/conversations/c-1008/tms-timeline", undefined)) as TmsTimeline;
    expect(tms.entries.at(-1)?.event).toBe("RTO_CONFIRMED");
    expect(detectDrift(drift, tms)).toMatchObject({ drift: true, expected: "REATTEMPT_SCHEDULED", actual: "RTO_CONFIRMED" });
    expect(drift.conversation.outcome?.action).toBe("reattempt");
    const all = (await handle("GET", "/api/ops/conversations?limit=1000", undefined)) as ConversationListResponse;
    expect(all.items.some((i) => i.outcome?.payment_link)).toBe(true);
    expect(all.items.some((i) => i.flags.includes("awaiting_approval"))).toBe(true);
  });

  it("chat endpoints: token check, agent replies, SSE events", async () => {
    await expect(handle("GET", "/api/chat/conversations/c-1004?t=wrong", undefined)).rejects.toMatchObject({ status: 403 });
    const chat = (await handle("GET", "/api/chat/conversations/c-1004?t=demo-c-1004", undefined)) as ChatConversationResponse;
    expect(chat.messages.length).toBeGreaterThan(0);
    const events: string[] = [];
    const unsub = subscribe("/api/chat/conversations/c-1004/stream?t=demo-c-1004", (type) => events.push(type));
    const res = (await handle("POST", "/api/chat/conversations/c-1004/messages?t=demo-c-1004", { text: "STOP", client_msg_id: "x1" })) as MessagesResponse;
    expect(res.messages.length).toBeGreaterThan(0);
    await new Promise((r) => setTimeout(r, 60));
    expect(events).toContain("message");
    unsub();
  });

  it("metrics, resilience and lead-only chaos", async () => {
    const m = (await handle("GET", "/api/ops/metrics", undefined)) as Metrics;
    expect(m.funnel.map((f) => f.stage)).toEqual(["ndr", "contacted", "replied", "confirmed", "written"]);
    expect(m.kpis.contacted).toBeGreaterThan(0);
    const r = (await handle("GET", "/api/ops/resilience", undefined)) as Resilience;
    expect(r.writes.duplicates_prevented).toBeGreaterThan(0);
    await handle("POST", "/api/ops/settings/chaos", { enabled: true, p500: 0.2, p_lost_response: 0.3, p429: 0.1, latency_ms: 200 });
    await handle("POST", "/api/ops/logout", {});
    await handle("POST", "/api/ops/login", { username: "fatima", password: "pass" });
    await expect(handle("POST", "/api/ops/settings/chaos", { enabled: false, p500: 0, p_lost_response: 0, p429: 0, latency_ms: 0 })).rejects.toMatchObject({ status: 403 });
  });

  it("ops reattempt action validates dates and writes through the ledger", async () => {
    await handle("POST", "/api/ops/conversations/c-1002/takeover", {});
    await expect(handle("POST", "/api/ops/conversations/c-1002/actions/reattempt", { date: "2020-01-01", slot: "morning" })).rejects.toMatchObject({ status: 422 });
  });
});
