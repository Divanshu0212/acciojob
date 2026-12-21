import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { validReattemptDates } from "@/lib/dates";
import { RescheduleForm } from "@/pages/ops/conversation/ActionDialogs";

const isSunday = (d: string) => new Date(d + "T00:00:00Z").getUTCDay() === 0;

describe("validReattemptDates", () => {
  it("offers today..+3 and skips Sunday", () => {
    // Friday 25 Dec 2026, 10:00 IST
    expect(validReattemptDates(new Date("2026-12-25T04:30:00Z"))).toEqual(["2026-12-25", "2026-12-26", "2026-12-28"]);
  });
  it("uses the IST calendar day (UTC Saturday night is already Sunday in IST)", () => {
    const d = validReattemptDates(new Date("2026-12-26T20:00:00Z"));
    expect(d[0]).toBe("2026-12-28");
    expect(d.some(isSunday)).toBe(false);
  });
  it("never includes a Sunday over a whole week of start days", () => {
    for (let i = 0; i < 7; i++) {
      const dates = validReattemptDates(new Date(Date.UTC(2026, 11, 21 + i, 6)));
      expect(dates.some(isSunday)).toBe(false);
      expect(dates.length).toBeGreaterThanOrEqual(3);
    }
  });
});

describe("RescheduleForm", () => {
  it("renders only valid day options and submits date + slot", async () => {
    const onSubmit = vi.fn();
    render(<RescheduleForm now={new Date("2026-12-25T04:30:00Z")} onSubmit={onSubmit} />);
    const days = screen.getAllByRole("radio");
    expect(days.map((d) => d.getAttribute("data-date"))).toEqual(["2026-12-25", "2026-12-26", "2026-12-28"]);
    await userEvent.click(days[2]);
    await userEvent.selectOptions(screen.getByLabelText("Slot"), "evening");
    await userEvent.click(screen.getByRole("button", { name: "Schedule re-attempt" }));
    expect(onSubmit).toHaveBeenCalledWith({ date: "2026-12-28", slot: "evening" });
  });
});
