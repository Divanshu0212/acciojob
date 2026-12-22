import { format, isSameDay } from "date-fns";
import { CreditCard, Phone } from "lucide-react";
import { useEffect, useRef } from "react";
import type { Message } from "@/api/types";
import { Tooltip } from "@/components/ui/tooltip";
import { cn, formatINR } from "@/lib/utils";
import { scriptLang } from "@/pages/chat/i18n";

const SENDER_LABEL: Record<Message["sender"], string> = { agent: "Agent", customer: "Customer", ops: "Ops", system: "System" };

/** `replying`: the reply box is open, which leaves less room for the list. */
export function Transcript({ messages, replying = false }: { messages: Message[]; replying?: boolean }) {
  // Only the box around the list moves: scrollIntoView would also scroll the
  // page, and the shipment header would open half hidden.
  const list = useRef<HTMLOListElement>(null);
  useEffect(() => {
    const box = list.current?.parentElement;
    if (box) box.scrollTop = box.scrollHeight;
  }, [messages.length, replying]);
  if (!messages.length) return <p className="p-4 text-sm text-muted-foreground">No messages yet (queued).</p>;
  return (
    <ol ref={list} className="flex flex-col gap-2 p-3" aria-label="Transcript">
      {messages.map((m, i) => {
        const d = new Date(m.created_at);
        const prev = messages[i - 1];
        const customer = m.direction === "in";
        return (
          <li key={m.id} className="flex flex-col">
            {!prev || !isSameDay(new Date(prev.created_at), d) ? (
              <div className="my-1 self-center rounded-full bg-muted px-2.5 py-0.5 text-[11px] text-muted-foreground">{format(d, "EEE d MMM")}</div>
            ) : null}
            <div className={cn("flex", customer ? "justify-start" : "justify-end")}>
              <div
                className={cn(
                  "max-w-[88%] rounded-lg border px-3 py-2 text-sm",
                  customer && "border-border bg-card",
                  m.sender === "agent" && "border-primary/20 bg-primary/5",
                  m.sender === "ops" && "border-fuchsia-500/30 bg-fuchsia-500/5",
                  m.sender === "system" && "border-dashed border-border bg-muted",
                )}
              >
                <div className="mb-0.5 flex items-center gap-1.5 text-[11px] font-semibold text-muted-foreground">
                  {m.channel === "voice" ? (
                    <Tooltip content="Voice call">
                      <Phone className="size-3 text-primary" aria-label="Voice" />
                    </Tooltip>
                  ) : null}
                  <span>
                    {SENDER_LABEL[m.sender]}
                    {m.sender === "ops" && m.sender_name ? ` · ${m.sender_name}` : ""}
                  </span>
                  {m.template_id ? (
                    <Tooltip content={`Template: ${m.template_id}`}>
                      <span tabIndex={0} className="rounded bg-muted px-1 font-mono text-[10px] font-normal">
                        tpl
                      </span>
                    </Tooltip>
                  ) : null}
                  <time className="ml-auto font-normal" dateTime={m.created_at}>
                    {format(d, "HH:mm")}
                  </time>
                </div>
                <p className="whitespace-pre-wrap break-words" lang={scriptLang(m.text, m.language)}>
                  {m.text}
                </p>
                {m.chips?.length ? (
                  <div className="mt-1.5 flex flex-wrap gap-1" aria-label="Chips offered">
                    {m.chips.map((c) => (
                      <span key={c.value} lang={scriptLang(c.label)} className="rounded-full border border-border bg-card px-2 py-0.5 text-[11px]">
                        {c.label}
                      </span>
                    ))}
                  </div>
                ) : null}
                {m.card ? (
                  <a href={m.card.url} target="_blank" rel="noopener noreferrer" className="mt-1.5 inline-flex items-center gap-1 text-xs font-medium text-primary underline">
                    <CreditCard className="size-3.5" aria-hidden /> Payment link {formatINR(m.card.amount_inr)}
                  </a>
                ) : null}
              </div>
            </div>
          </li>
        );
      })}
    </ol>
  );
}
