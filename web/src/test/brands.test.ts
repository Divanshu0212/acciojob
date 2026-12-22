import { describe, expect, it } from "vitest";
import type { BrandConfig } from "@/api/types";
import { effectiveDelays, validateBrand } from "@/pages/ops/BrandsPage";

describe("Brand delays", () => {
  const brand = (reminder_delay_s: number, handoff_delay_s: number) =>
    ({ languages: ["en"], quiet_hours: { start: "21:00", end: "08:00" }, max_amendments: 1, escalate_if_cod_above: null, ops_contact: "Desk", reminder_delay_s, handoff_delay_s }) as BrandConfig;
  const def = { reminder_delay_s: 7200, handoff_delay_s: 14400 };

  it("treats 0 as the default and can be saved", () => {
    expect(validateBrand(brand(0, 0))).toEqual([]);
    expect(effectiveDelays(brand(0, 0), def)).toEqual({ reminder: 7200, handoff: 14400 });
    expect(effectiveDelays(brand(60, 0), def)).toEqual({ reminder: 60, handoff: 14400 });
    expect(effectiveDelays(brand(20000, 0), def)).toEqual({ reminder: 20000, handoff: 40000 });
  });
  it("still refuses delays that make no sense", () => {
    expect(validateBrand(brand(10, 0))).toHaveLength(1);
    expect(validateBrand(brand(120, 60))).toHaveLength(1);
  });
});
