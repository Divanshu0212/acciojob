import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/api/client";
import type { Incident, IncidentStep } from "@/api/types";
import { formatIST } from "@/lib/dates";
import IncidentPage from "@/pages/ops/conversation/IncidentPage";

vi.mock("@/api/client", async (orig) => ({ ...(await orig<typeof import("@/api/client")>()), api: { get: vi.fn(), post: vi.fn() } }));
const get = vi.mocked(api.get);
const post = vi.mocked(api.post);

const step = (kind: IncidentStep["kind"], over: Partial<IncidentStep> = {}): IncidentStep => ({ kind, at: "2026-12-22T19:10:00Z", who: "Agent", title: `title ${kind}`, wrong: false, ...over });

function report(over: Partial<Incident> = {}): Incident {
  return {
    conversation_id: "c1",
    awb: "AWB1",
    brand: "Brand A",
    generated_at: "2026-12-22T19:30:00Z",
    verdict: "open",
    headline: "headline",
    summary: "summary",
    steps: [step("asked", { who: "Customer", quote: "परसों शाम को" }), step("read_back", { value: "Wed 23 Dec, evening", wrong: true })],
    mismatch: { asked: "Thu 24 Dec", unclear: false, confirmed: "Wed 23 Dec, evening", text: "why it matters" },
    cause: { code: "misread", trigger: "several_days", title: "cause title", evidence: [{ at: null, text: "evidence" }], also: [] },
    others: {
      state: "compared", text: "what was compared", checked: 37, count: 1, open: 1, from: "2026-12-15T19:30:00Z", to: "2026-12-22T19:30:00Z", capped: false,
      items: [{ conversation_id: "c2", awb: "AWB2", brand: "Brand B", at: "2026-12-21T05:00:00Z", verdict: "open", text: "peer" }],
      related_text: "", related_count: 0, related: [],
    },
    next: {
      action: "reschedule", text: "do this", can_reschedule: true, valid_days: [{ date: "2026-12-24", slots: ["morning", "evening"] }],
      suggested_date: "2026-12-24", suggested_slot: "evening", engineering: "follow up", message_id: "m1",
    },
    tms: { state: "same", read_at: "2026-12-22T19:30:00Z", text: "tms text" },
    share_text: "text for the email",
    ...over,
  };
}

function serve(first: Incident, afterTms?: Incident, owner: "agent" | "human" = "agent") {
  get.mockImplementation((path: string) => {
    if (path.endsWith("/incident")) return Promise.resolve(first);
    if (path.endsWith("/incident?tms=read")) return afterTms ? Promise.resolve(afterTms) : Promise.reject(new Error("down"));
    return Promise.resolve({ conversation: { owner }, messages: [], timeline: [], writes: [], trace: [] });
  });
}

const Where = () => <output data-testid="where">{useLocation().pathname + useLocation().search}</output>;

function open() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/ops/c/c1/incident"]}>
        <Routes>
          <Route path="/ops/c/:id/incident" element={<IncidentPage />} />
          <Route path="/ops/c/:id" element={<Where />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const requests = (suffix: string) => get.mock.calls.filter(([p]) => p.endsWith(suffix)).length;

beforeEach(() => {
  vi.clearAllMocks();
});

describe("incident report", () => {
  it("shows a yes to something else than what was asked", async () => {
    serve(report());
    open();
    const box = await screen.findByRole("region", { name: "Asked and confirmed" });
    expect(within(box).getByText("Thu 24 Dec")).toBeInTheDocument();
    expect(within(box).getByText("Wed 23 Dec, evening")).toBeInTheDocument();
    expect(screen.getByText("“परसों शाम को”")).toHaveAttribute("lang", "hi");
    expect(screen.getByText("not what they asked")).toBeInTheDocument();
  });

  it("has no such box when both match", async () => {
    serve(report({ mismatch: null }));
    open();
    await screen.findByRole("region", { name: "Result" });
    expect(screen.queryByRole("region", { name: "Asked and confirmed" })).not.toBeInTheDocument();
  });

  it("links the other shipments to their own reports", async () => {
    serve(report());
    open();
    const others = await screen.findByRole("region", { name: "Who else is affected" });
    expect(others).toHaveTextContent("1 of the 37 others we checked; 1 not settled yet.");
    expect(within(others).getByRole("link", { name: /AWB2/ })).toHaveAttribute("href", "/ops/c/c2/incident");
  });

  it("says so when none of those checked is affected, and claims no count when nothing was compared", async () => {
    const none = report().others;
    serve(report({ others: { ...none, count: 0, open: 0, items: [] } }));
    const { unmount } = open();
    expect(await screen.findByRole("region", { name: "Who else is affected" })).toHaveTextContent("None of the 37 others we checked.");
    unmount();
    serve(report({ others: { ...none, state: "not_possible", checked: 0, count: 0, items: [], text: "cannot tell" } }));
    open();
    const others = await screen.findByRole("region", { name: "Who else is affected" });
    expect(others).toHaveTextContent("cannot tell");
    expect(others).not.toHaveTextContent("checked");
  });

  it("reads the TMS once when it has not been read, and takes that answer", async () => {
    serve(report({ tms: { state: "not_read", read_at: null, text: "not yet" } }), report({ headline: "the TMS differs", tms: { state: "differs", read_at: "2026-12-22T19:31:00Z", text: "shows Friday" } }));
    open();
    expect(await screen.findByText("the TMS differs")).toBeInTheDocument();
    expect(requests("/incident")).toBe(1);
    expect(requests("?tms=read")).toBe(1);
  });

  it("does not ask the TMS again when the server already had its answer", async () => {
    serve(report());
    open();
    await screen.findByText("headline");
    expect(requests("?tms=read")).toBe(0);
  });

  it("keeps the report when the TMS check fails", async () => {
    serve(report({ tms: { state: "not_read", read_at: null, text: "not yet" } }));
    open();
    expect(await screen.findByText("The TMS could not be checked.")).toBeInTheDocument();
    expect(screen.getByText("headline")).toBeInTheDocument();
  });

  it("copies the server's text, or shows it when the browser refuses", async () => {
    serve(report());
    const user = userEvent.setup();
    open();
    await user.click(await screen.findByRole("button", { name: "Copy for email" }));
    expect(await screen.findByRole("button", { name: "Copied" })).toBeInTheDocument();
    expect(await navigator.clipboard.readText()).toBe("text for the email");

    vi.spyOn(navigator.clipboard, "writeText").mockRejectedValueOnce(new Error("denied"));
    await user.click(screen.getByRole("button", { name: "Copied" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.getByText("text for the email")).toBeVisible();
  });

  it("takes over and goes to the reschedule dialog with the suggested day", async () => {
    serve(report());
    post.mockResolvedValue({ id: "c1", owner: "human", flags: [] });
    open();
    await userEvent.click(await screen.findByRole("button", { name: "Take over and reschedule" }));
    expect(await screen.findByTestId("where")).toHaveTextContent("/ops/c/c1?reschedule=2026-12-24&slot=evening");
    expect(post).toHaveBeenCalledWith("/api/ops/conversations/c1/takeover", {});
  });

  it("does not take over again when a person already has it", async () => {
    serve(report(), undefined, "human");
    open();
    await userEvent.click(await screen.findByRole("button", { name: "Reschedule" }));
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("reschedule=2026-12-24"));
    expect(post).not.toHaveBeenCalled();
  });

  it("offers no reschedule when nothing is wrong or it cannot be done", async () => {
    serve(report({ verdict: "ok" }));
    const { unmount } = open();
    await screen.findByText("headline");
    expect(screen.queryByRole("button", { name: /reschedule/i })).not.toBeInTheDocument();
    unmount();
    serve(report({ next: { ...report().next, can_reschedule: false, valid_days: [] } }));
    open();
    await screen.findByText("headline");
    expect(screen.queryByRole("button", { name: /reschedule/i })).not.toBeInTheDocument();
  });

  it("writes times in IST whatever the browser's zone is", () => {
    expect(formatIST("2026-12-22T19:10:00Z")).toBe("Wed 23 Dec, 00:40");
  });
});
