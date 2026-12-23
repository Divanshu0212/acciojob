import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { ConversationDetail, TmsTimeline, Write } from "@/api/types";
import { detectDrift, mergeTimeline } from "@/pages/ops/conversation/TimelineTab";
import { CourierNote } from "@/pages/ops/conversation/WritesTab";

describe("TMS drift", () => {
  const write = { id: "w", action: "reattempt", status: "SUCCEEDED", updated_at: "2026-12-22T05:00:00.5Z" } as Write;
  const detail = { conversation: { outcome: { action: "reattempt", status: "written" } }, writes: [write], timeline: [] } as unknown as ConversationDetail;
  const tms = (over: Partial<TmsTimeline>): TmsTimeline => ({ entries: [], read_at: "2026-12-22T05:01:00Z", stale: false, ...over });

  it("needs an answer from the TMS that is newer than the write", () => {
    expect(detectDrift(detail, undefined).drift).toBe(false);
    expect(detectDrift(detail, tms({ read_at: null, stale: true })).drift).toBe(false);
    expect(detectDrift(detail, tms({ stale: true })).drift).toBe(false);
    expect(detectDrift(detail, tms({ read_at: "2026-12-22T05:00:00Z" })).drift).toBe(false);
    expect(detectDrift(detail, tms({})).drift).toBe(true);
    expect(detectDrift(detail, tms({ entries: [{ at: "2026-12-22T05:00:01Z", event: "REATTEMPT_SCHEDULED", detail: "" }] })).drift).toBe(false);
    const after = (...events: string[]) => tms({ entries: events.map((event, i) => ({ at: `2026-12-22T05:00:0${i}Z`, event, detail: "" })) });
    expect(detectDrift(detail, after("REATTEMPT_SCHEDULED", "DELIVERED")).drift).toBe(false);
    expect(detectDrift(detail, after("DELIVERY_FAILED", "REATTEMPT_SCHEDULED", "DELIVERY_FAILED")).drift).toBe(false);
    expect(detectDrift(detail, after("DELIVERY_FAILED")).drift).toBe(true);
    expect(detectDrift(detail, after("REATTEMPT_SCHEDULED", "DELIVERED", "RTO_CONFIRMED")).drift).toBe(true);
  });
});

describe("Timeline", () => {
  it("orders our entries and the TMS's by time, whatever offset they are written in", () => {
    const ev = (id: number, at: string, type: string) => ({ id, at, type, actor: "agent", payload: {} });
    const d = {
      conversation: { outcome: null },
      writes: [],
      timeline: [ev(1, "2026-12-22T18:09:37+05:30", "conversation.started"), ev(2, "2026-12-22T18:12:00+05:30", "message.out")],
    } as unknown as ConversationDetail;
    const tms: TmsTimeline = { entries: [{ at: "2026-12-22T12:41:14Z", event: "REATTEMPT_SCHEDULED", detail: "" }], read_at: "2026-12-22T12:45:00Z", stale: false };
    expect(mergeTimeline(d, tms).map((r) => r.type)).toEqual(["conversation.started", "REATTEMPT_SCHEDULED", "message.out"]);
  });
});

describe("Courier note", () => {
  const w = (status: string, courier_note?: string) => ({ id: "w", action: "reattempt", status, courier_note }) as Write;
  it("is worded by whether the write reached the TMS", () => {
    const { rerender, container } = render(<CourierNote write={w("SUCCEEDED_RECONCILED", "Call before coming.")} />);
    expect(container).toHaveTextContent("Courier sees: Call before coming.");
    rerender(<CourierNote write={w("PENDING_RECONCILE", "Call before coming.")} />);
    expect(container).toHaveTextContent("Courier will see: Call before coming.");
    rerender(<CourierNote write={w("REJECTED", "Call before coming.")} />);
    expect(container).toBeEmptyDOMElement();
    rerender(<CourierNote write={w("SUCCEEDED")} />);
    expect(container).toBeEmptyDOMElement();
  });
});
