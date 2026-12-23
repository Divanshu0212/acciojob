import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { ConversationSummary } from "@/api/types";
import { finalReason, shownFlags } from "@/lib/locks";
import { QuickActions } from "@/pages/ops/conversation/ActionDialogs";

type C = Pick<ConversationSummary, "state" | "flags" | "outcome" | "owner">;
const conv = (over: Partial<C>): C => ({ state: "HUMAN", owner: "human", flags: [], outcome: null, ...over }) as C;
const outcome = (action: string, status: string) => ({ action, status }) as ConversationSummary["outcome"];

describe("a final order", () => {
  it("is one with a booked return, an opt-out or a write that waits for the TMS", () => {
    expect(finalReason(conv({ outcome: outcome("rto", "written") }))).toMatch(/return is booked/);
    expect(finalReason(conv({ state: "OPTED_OUT" }))).toMatch(/opted out/);
    expect(finalReason(conv({ flags: ["tms_pending"] }))).toMatch(/waiting for the TMS/);
  });

  it("is not one that a person may still correct", () => {
    expect(finalReason(conv({}))).toBe("");
    expect(finalReason(conv({ outcome: outcome("rto", "rejected") }))).toBe("");
    expect(finalReason(conv({ outcome: outcome("reattempt", "written") }))).toBe("");
  });

  const actions = (locked: string) => (
    <QuickActions onAction={() => {}} pending={false} error={null} defaultCity="" allowed={null} reset={() => {}} locked={locked} reschedule={{ date: "2026-12-24" }} />
  );
  it("offers no action, says why, and opens no dialog from a link", () => {
    render(actions("The return is booked."));
    const all = screen.getAllByRole("button");
    expect(all).toHaveLength(4);
    all.forEach((b) => expect(b).toBeDisabled());
    expect(screen.getByRole("group", { name: "Quick actions" })).toHaveAccessibleDescription("The return is booked.");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("does not lock an open order", () => {
    render(actions(""));
    expect(screen.getByRole("dialog", { name: "Reschedule delivery" })).toBeInTheDocument();
  });
});

describe("the needs-human flag", () => {
  it("goes away once a person has the order", () => {
    expect(shownFlags(conv({ flags: ["needs_human", "high_value"] }))).toEqual(["high_value"]);
    expect(shownFlags(conv({ owner: "agent", flags: ["needs_human"] }))).toEqual(["needs_human"]);
  });
});
