import { configure, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, describe, expect, it, vi } from "vitest";

// Render every route of the real app in mock mode (no network).
vi.stubEnv("VITE_MOCK", "1");
// These tests lazy-load whole pages: wait for the result, not for a time a busy CI runner may miss.
vi.setConfig({ testTimeout: 30_000 });
configure({ asyncUtilTimeout: 10_000 });

let App: typeof import("@/App").App;

beforeAll(async () => {
  const server = await import("@/mocks/server");
  server.setLatency(0);
  await server.handle("POST", "/api/ops/login", { username: "ritu", password: "pass" });
  App = (await import("@/App")).App;
  window.matchMedia ??= ((q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, onchange: null, dispatchEvent: () => false })) as typeof window.matchMedia;
  Element.prototype.scrollIntoView ??= () => {};
  // jsdom has no layout: give the virtualized table a height so rows render.
  Object.defineProperty(HTMLElement.prototype, "clientHeight", { configurable: true, value: 800 });
  Object.defineProperty(HTMLElement.prototype, "clientWidth", { configurable: true, value: 1200 });
});

async function visit(path: string) {
  window.history.pushState({}, "", path);
  return render(<App />);
}

describe("routes render in mock mode", () => {
  it("queue", async () => {
    await visit("/ops");
    expect(await screen.findByRole("table", { name: "Conversation queue" })).toBeInTheDocument();
    expect(await screen.findByText(/^\d+ of \d+$/)).toBeInTheDocument();
    const tabs = screen.getByRole("group", { name: "Queue tabs" });
    await waitFor(() => expect(within(tabs).getByRole("button", { name: /^Waiting \d+$/ })).toBeInTheDocument());
  });

  it("starts a waiting NDR and links to its conversation", async () => {
    await visit("/ops?tab=waiting");
    const table = await screen.findByRole("table", { name: "Conversation queue" });
    const starts = await within(table).findAllByRole("button", { name: /^Start conversation for/ });
    const awb = starts[0].getAttribute("aria-label")!.replace("Start conversation for ", "");
    expect(within(table).getAllByText(/ × \d+%/).length).toBeGreaterThan(0); // why the row ranks here
    await userEvent.click(starts[0]);
    const open = await screen.findByRole("link", { name: "Open conversation" });
    expect(open.getAttribute("href")).toMatch(/^\/ops\/c\/c-/);
    expect(screen.getByRole("link", { name: /Customer chat/ }).getAttribute("href")).toMatch(/^\/c\/c-\d+\?t=/);
    await waitFor(() => expect(within(table).queryByText(awb)).not.toBeInTheDocument());
  });

  it("shows the handoff card as soon as someone takes over", async () => {
    await visit("/ops/c/c-1002");
    await userEvent.click(await screen.findByRole("button", { name: "Take over" }));
    const card = await screen.findByRole("region", { name: "Handoff card" });
    await within(card).findByText("Suggested reply");
    await userEvent.click(within(card).getByRole("button", { name: "Use" }));
    expect((screen.getByLabelText("Reply to customer") as HTMLTextAreaElement).value).not.toBe("");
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
    expect(await screen.findByRole("region", { name: "Handoff card" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Hand back/ })).toBeInTheDocument();
  });

  it("one click from the conversation to the report, which then checks the TMS", async () => {
    await visit("/ops/c/c-1008");
    await userEvent.click(await screen.findByRole("link", { name: "What happened?" }));
    expect(await screen.findByRole("heading", { name: "What happened?" })).toBeInTheDocument();
    const result = screen.getByRole("region", { name: "Result" });
    await waitFor(() => expect(within(result).getByText("Not fixed yet")).toBeInTheDocument()); // the mock TMS shows a return
    expect(window.location.pathname).toBe("/ops/c/c-1008/incident");
  });

  it("a rescheduling link opens the dialog on that day once somebody has taken over", async () => {
    const days = (await import("@/lib/dates")).validReattemptDates();
    await visit(`/ops/c/c-1003?reschedule=${days[1]}&slot=evening`);
    const dialog = await screen.findByRole("dialog", { name: "Reschedule delivery" });
    expect(within(dialog).getAllByRole("radio").find((r) => r.getAttribute("aria-checked") === "true")).toHaveAttribute("data-date", days[1]);
    expect(within(dialog).getByLabelText("Slot")).toHaveValue("evening");
    expect(window.location.search).toBe(""); // Back and reload do not open it again
  });

  it.each([
    ["/ops/metrics", /Rescue funnel/],
    ["/ops/resilience", /Duplicate writes prevented/],
    ["/ops/insights", /Disputed attempts by hour/],
    ["/ops/brands", /Autonomy dial/],
    ["/ops/settings", /Agent is ON globally/],
    ["/ops/privacy/c-1001", /PII canary PASS/],
  ])("%s", async (path, text) => {
    await visit(path);
    await waitFor(() => expect(screen.getAllByText(text).length).toBeGreaterThan(0));
  });

  it("customer chat renders messages in native script", async () => {
    await visit("/c/c-1001?t=demo-c-1001");
    expect(await screen.findByRole("log", { name: "Conversation" })).toBeInTheDocument();
    expect(screen.getAllByText(/[ऀ-ॿ]/).length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: /Simulate call/ })).toBeInTheDocument();
  });
});
