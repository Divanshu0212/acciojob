import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { TraceStep } from "@/api/types";
import { checkTone, noLlmText, stepStatus } from "@/lib/trace";
import { TraceTab } from "@/pages/ops/conversation/TraceTab";

const step = (validation: TraceStep["validation"], over: Partial<TraceStep> = {}): TraceStep => ({
  message_id: "m-1",
  at: "2026-12-22T05:00:00Z",
  masked_text: "give me a discount",
  rules: { intents: ["discount_demand"], reasons: [], confident: true },
  validation,
  decision: "REFUSE_PROMISE",
  tms_calls: [],
  ...over,
});

describe("Decision Trace checks", () => {
  it("reads a guard that stepped in as handled, and only real problems as failed", () => {
    expect(checkTone({ check: "promise", ok: false })).toBe("handled");
    expect(checkTone({ check: "human_owned", ok: false })).toBe("handled");
    expect(checkTone({ check: "address_first", ok: false })).toBe("handled");
    expect(checkTone({ check: "booking_wrong", ok: false })).toBe("handled");
    expect(checkTone({ check: "llm", ok: false })).toBe("skipped");
    expect(checkTone({ check: "pincode_tms", ok: false, detail: "skipped (TMS error)" })).toBe("skipped");
    for (const check of ["pincode_format", "date_window", "tms_validation", "tms_write", "some_new_check"]) {
      expect(checkTone({ check, ok: false }), check).toBe("failed");
    }
    expect(stepStatus([{ check: "pincode_tms", ok: true }])).toBeNull();
    expect(stepStatus([{ check: "promise", ok: false }, { check: "pincode_format", ok: false }])?.tone).toBe("failed");
  });

  it("shows a refused discount without the word failed", () => {
    render(<TraceTab trace={[step([{ check: "promise", ok: false, detail: "discount/refund demand refused" }])]} />);
    expect(screen.getByText("promise refused")).toBeInTheDocument();
    expect(screen.getByLabelText("handled")).toBeInTheDocument();
    expect(screen.queryByText("check failed")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("failed")).not.toBeInTheDocument();
  });

  it("says why no LLM was called only as far as the trace tells", () => {
    expect(noLlmText(step([]))).toMatch(/rules were confident/);
    expect(noLlmText(step([], { rules: { intents: [], reasons: [], confident: false } }))).not.toMatch(/confident/);
    expect(noLlmText(step([{ check: "llm", ok: false }], { rules: { intents: [], reasons: [], confident: false } }))).toMatch(/did not answer/);
  });
});
