import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { ConversationDetail, TmsTimeline, Write } from "@/api/types";
import { detectDrift } from "@/pages/ops/conversation/TimelineTab";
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
