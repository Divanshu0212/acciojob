import { describe, expect, it } from "vitest";
import type { ConversationSummary, QueueStatus } from "@/api/types";
import { factorsShort, formatAge, formatDue, intakeText, skippedText, waitingNote } from "@/pages/ops/queue/text";

describe("Queue text", () => {
  const now = Date.parse("2026-12-22T10:00:00Z");
  it("keeps ages and deadlines short enough for one line", () => {
    expect(formatAge("2026-12-22T09:59:25Z", now)).toBe("35s");
    expect(formatAge("2026-12-22T07:00:00Z", now)).toBe("3h");
    expect(formatAge("2026-12-19T07:00:00Z", now)).toBe("3d");
    expect(formatDue("2026-12-22T10:12:05Z", now)).toBe("12:05");
    expect(formatDue("2026-12-22T07:50:00Z", now)).toBe("−2h 10m");
    expect(formatDue("2026-12-19T06:00:00Z", now)).toBe("−3d 4h");
  });

  it("explains the rank and what is known about the attempt", () => {
    expect(factorsShort({ cod_inr: 1649, rescue_odds: 0.75, attempt_weight: 1.17 })).toBe("₹1,649 × 75% × 1.17");
    expect(factorsShort({ cod_inr: 500, rescue_odds: 0.25, attempt_weight: 1 })).toBe("₹500 × 25%");
    const row = { courier_remark: "Door locked", attempted_at: "2026-12-21T20:44:00Z", queue: { ghost_signals: ["night_attempt"] } } as ConversationSummary;
    expect(waitingNote(row)).toBe("Courier: Door locked · attempt logged at 02:14, at night");
  });

  it("describes the intake as it is configured", () => {
    const st = (over: Partial<QueueStatus["intake"]>, open = true): QueueStatus => ({
      counts: { waiting: 1, scheduled: 0, in_progress: 0, needs_human: 0, done: 0, not_contacted_cod_inr: 1 },
      starting: 0,
      skipped: {},
      intake: { enabled: true, autostart: false, starts_per_min: 6, ...over },
      window: { open, hours: "08:00-21:00", opens_at: "2026-12-23T02:30:00Z" },
    });
    expect(intakeText(st({}))).toMatch(/nobody is contacted until you start them/);
    expect(intakeText(st({ autostart: true }))).toMatch(/up to 6 a minute/);
    expect(intakeText(st({ autostart: true }, false))).toMatch(/at 08:00 IST/);
    expect(intakeText(st({ enabled: false }))).toMatch(/intake is off/);
    expect(skippedText({})).toBeNull();
    expect(skippedText({ closed_in_tms: 2, opted_out: 1 })).toMatch(/2 already closed in the TMS, 1 opted out/);
  });
});
