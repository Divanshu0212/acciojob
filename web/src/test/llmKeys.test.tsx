import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { LLMResilience } from "@/api/types";
import { LLMKeysCard } from "@/pages/ops/ResiliencePage";

describe("LLM keys card", () => {
  it("shows fingerprint, provider, state, budgets and cooldown", () => {
    const now = Date.parse("2026-12-22T10:00:00Z");
    const llm: LLMResilience = {
      mode: "fallback",
      chain: ["gemini", "groq"],
      keys: [
        { fp: "a1b2c3d4", provider: "gemini", state: "cooling", cooldown_until: "2026-12-22T10:00:42Z", requests_1m: 3, requests_24h: 120, rpm_limit: 10, rpd_limit: 0, errors: 2, last_error_code: "429" },
        { fp: "e5f60718", provider: "groq", state: "ready", cooldown_until: null, requests_1m: 1, requests_24h: 5, rpm_limit: 25, rpd_limit: 1000, errors: 0, last_error_code: "" },
      ],
    };
    render(<LLMKeysCard llm={llm} now={now} />);
    const card = screen.getByRole("region", { name: "LLM keys" });
    expect(card).toHaveTextContent("gemini → groq");
    expect(card).toHaveTextContent("1/2 ready");
    expect(screen.getByText("a1b2c3d4")).toBeInTheDocument();
    expect(screen.getByText("cooling")).toBeInTheDocument();
    expect(screen.getByText("3/10")).toBeInTheDocument();
    expect(screen.getByText("5/1000")).toBeInTheDocument();
    expect(screen.getByText("42s")).toBeInTheDocument();
    expect(screen.getByText("429 ×2")).toBeInTheDocument();
  });
});
