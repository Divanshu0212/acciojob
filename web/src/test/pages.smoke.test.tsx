import { render, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";

// Render every route of the real app in mock mode (no network).
vi.stubEnv("VITE_MOCK", "1");

let App: typeof import("@/App").App;

beforeAll(async () => {
  const server = await import("@/mocks/server");
  server.setLatency(0);
  await server.handle("POST", "/api/ops/login", { username: "ritu", password: "pass" });
  App = (await import("@/App")).App;
  window.matchMedia ??= ((q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, onchange: null, dispatchEvent: () => false })) as typeof window.matchMedia;
  Element.prototype.scrollIntoView ??= () => {};
});

async function visit(path: string) {
  window.history.pushState({}, "", path);
  return render(<App />);
}

describe("routes render in mock mode", () => {
  it("queue", async () => {
    await visit("/ops");
    expect(await screen.findByRole("table", { name: "Conversation queue" }, { timeout: 5000 })).toBeInTheDocument();
    expect(await screen.findByText(/of \d+ shipments/, undefined, { timeout: 5000 })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Ghost attempts" })).toBeInTheDocument();
  });

  it("conversation workbench with trace, timeline and writes", async () => {
    await visit("/ops/c/c-1001");
    expect(await screen.findByRole("heading", { name: /DLV46F8/ })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Decision Trace" })).toBeInTheDocument();
    expect(screen.getAllByText("LLM").length).toBeGreaterThan(0);
    expect(screen.getByRole("link", { name: /Open customer chat/ })).toHaveAttribute("href", "/c/c-1001?t=demo-c-1001");
  });

  it("human-owned conversation shows quick actions and handoff card", async () => {
    await visit("/ops/c/c-1003");
    expect(await screen.findByRole("group", { name: "Quick actions" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Handoff card" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Hand back/ })).toBeInTheDocument();
  });

  it.each([
    ["/ops/metrics", /Rescue funnel/],
    ["/ops/resilience", /Duplicate writes prevented/],
    ["/ops/insights", /Ghost-attempt heatmap/],
    ["/ops/brands", /Autonomy dial/],
    ["/ops/settings", /Agent is ON globally/],
    ["/ops/privacy/c-1001", /PII canary PASS/],
  ])("%s", async (path, text) => {
    await visit(path);
    await waitFor(() => expect(screen.getAllByText(text).length).toBeGreaterThan(0), { timeout: 3000 });
  });

  it("customer chat renders messages in native script", async () => {
    await visit("/c/c-1001?t=demo-c-1001");
    expect(await screen.findByRole("log", { name: "Conversation" })).toBeInTheDocument();
    expect(screen.getAllByText(/[ऀ-ॿ]/).length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: /Simulate call/ })).toBeInTheDocument();
  });
});
