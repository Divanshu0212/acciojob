import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { Message } from "@/api/types";
import { ChatView } from "@/pages/chat/ChatView";
import { PayCard } from "@/pages/chat/PayCard";

const base = { channel: "webchat" as const, sender: "agent" as const, direction: "out" as const };

describe("ChatView chips", () => {
  it("sends the chip value (not the label) when tapped, only for the latest message", async () => {
    const messages: Message[] = [
      { ...base, id: "m-1", text: "old", created_at: "2026-12-22T04:00:00Z", chips: [{ label: "Old chip", value: "old" }] },
      { ...base, id: "m-2", direction: "in", sender: "customer", text: "hi", created_at: "2026-12-22T04:01:00Z" },
      {
        ...base,
        id: "m-3",
        text: "हम कब डिलीवर करें?",
        language: "hi",
        created_at: "2026-12-22T04:02:00Z",
        chips: [
          { label: "कल (बुध)", value: "DAY:2026-12-23" },
          { label: "शाम", value: "evening" },
        ],
      },
    ];
    const onSend = vi.fn();
    render(<ChatView brand="ChaiCraft" lang="hi" messages={messages} typing={false} onSend={onSend} />);
    await userEvent.click(screen.getByRole("button", { name: "कल (बुध)" }));
    expect(onSend).toHaveBeenCalledWith("DAY:2026-12-23");
    expect(screen.queryByRole("button", { name: "Old chip" })).not.toBeInTheDocument();
  });

  it("shows the typing indicator and sends composer text", async () => {
    const onSend = vi.fn();
    render(<ChatView brand="ChaiCraft" lang="en" messages={[]} typing onSend={onSend} />);
    expect(screen.getAllByText("typing…").length).toBeGreaterThan(0);
    await userEvent.type(screen.getByLabelText("Type a message"), "Tomorrow evening{enter}");
    expect(onSend).toHaveBeenCalledWith("Tomorrow evening");
  });
});

describe("PayCard", () => {
  it("renders a localized pay link that opens in a new tab", () => {
    render(<PayCard card={{ type: "payment_link", url: "https://pay.example.test/l/abc", amount_inr: 1499 }} lang="hi" />);
    const link = screen.getByRole("link");
    expect(link).toHaveAttribute("href", "https://pay.example.test/l/abc");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link.getAttribute("rel")).toContain("noopener");
    expect(link).toHaveTextContent("सुरक्षित रूप से भुगतान करें");
    expect(screen.getByTestId("pay-card")).toHaveTextContent("1,499");
  });

  it("falls back to English labels", () => {
    render(<PayCard card={{ type: "payment_link", url: "https://x.test", amount_inr: 299 }} />);
    expect(screen.getByRole("link")).toHaveTextContent(/Pay ₹299 securely/);
  });
});
