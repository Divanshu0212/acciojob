import { format, isSameDay, isToday, isYesterday } from "date-fns";
import { BadgeCheck, Check, CheckCheck, Clock, Phone, SendHorizontal, AlertCircle } from "lucide-react";
import { useEffect, useRef, useState, type FormEvent } from "react";
import type { Lang } from "@/api/types";
import type { PendingMessage } from "@/api/cache";
import { cn } from "@/lib/utils";
import { PayCard } from "./PayCard";
import { scriptLang, t } from "./i18n";

export interface ChatViewProps {
  brand: string;
  lang: Lang;
  messages: PendingMessage[];
  typing: boolean;
  onSend: (text: string) => void;
  onRetry?: (m: PendingMessage) => void;
  disabled?: boolean;
  devActions?: React.ReactNode;
}

function dayLabel(d: Date, lang: Lang) {
  if (isToday(d)) return t(lang, "today");
  if (isYesterday(d)) return t(lang, "yesterday");
  return format(d, "d MMMM yyyy");
}

function Ticks({ m, read }: { m: PendingMessage; read: boolean }) {
  if (m.pending === "sending") return <Clock className="size-3.5 text-wa-meta" aria-label="Sending" />;
  if (m.pending === "failed") return <AlertCircle className="size-3.5 text-red-500" aria-label="Failed" />;
  if (read) return <CheckCheck className="size-4 text-wa-tick" aria-label="Read" />;
  if (m.pending === "sent") return <Check className="size-4 text-wa-meta" aria-label="Sent" />;
  return <CheckCheck className="size-4 text-wa-meta" aria-label="Delivered" />;
}

export function ChatView({ brand, lang, messages, typing, onSend, onRetry, disabled, devActions }: ChatViewProps) {
  const [text, setText] = useState("");
  const endRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    endRef.current?.scrollIntoView?.({ block: "end" });
  }, [messages.length, typing]);

  // Chips are only actionable on the latest message, and only until the customer answers.
  const last = messages.at(-1);
  const activeChipsId = last && last.direction === "out" && last.chips?.length ? last.id : null;
  const lastInIdx = messages.findLastIndex((m) => m.direction === "in");
  const lastReplyIdx = messages.findLastIndex((m) => m.direction === "out");

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const v = text.trim();
    if (!v || disabled) return;
    onSend(v);
    setText("");
  };

  return (
    <div className="mx-auto flex h-dvh max-w-2xl flex-col bg-wa-wall sm:border-x sm:border-black/10">
      <header className="flex shrink-0 items-center gap-3 bg-wa-header px-3 pb-2.5 pt-[max(0.625rem,env(safe-area-inset-top))] text-wa-header-fg shadow">
        <div className="grid size-10 shrink-0 place-items-center rounded-full bg-white/20 text-base font-bold" aria-hidden>
          {brand.slice(0, 1)}
        </div>
        <div className="min-w-0 flex-1">
          <h1 className="flex items-center gap-1.5 truncate text-base font-semibold leading-tight">
            <span className="truncate">{brand}</span>
          </h1>
          <div className="flex items-center gap-1 text-xs text-white/85" aria-live="polite">
            {typing ? (
              <span>{t(lang, "typing")}</span>
            ) : (
              <>
                <span className="inline-flex items-center gap-0.5 rounded-full bg-white/15 px-1.5 py-px font-medium">
                  <BadgeCheck className="size-3.5 text-[#25d366]" aria-hidden />
                  Dellivery
                </span>
                <span className="truncate">{t(lang, "business")}</span>
              </>
            )}
          </div>
        </div>
        {devActions}
        <Phone className="size-5 opacity-70" aria-hidden />
      </header>

      <div className="chat-wallpaper min-h-0 flex-1 overflow-y-auto px-2.5 py-3 sm:px-6" role="log" aria-label="Conversation" aria-live="polite">
        <ol className="flex flex-col gap-1">
          {messages.map((m, i) => {
            const d = new Date(m.created_at);
            const prev = messages[i - 1];
            const newDay = !prev || !isSameDay(new Date(prev.created_at), d);
            const mine = m.direction === "in";
            const sameAsPrev = prev && prev.direction === m.direction && !newDay;
            const read = mine && i < lastReplyIdx;
            return (
              <li key={m.id} className="flex flex-col">
                {newDay ? (
                  <div className="my-2 self-center rounded-lg bg-white/90 px-3 py-1 text-[11px] font-medium uppercase text-wa-meta shadow-sm dark:bg-[#182229]">
                    {dayLabel(d, lang)}
                  </div>
                ) : null}
                {m.sender === "system" ? (
                  <div className="my-1 self-center rounded-lg bg-[#fff5c4] px-3 py-1 text-center text-xs text-[#54656f] dark:bg-[#182229] dark:text-wa-meta">{m.text}</div>
                ) : (
                  <div className={cn("flex", mine ? "justify-end" : "justify-start", !sameAsPrev && "mt-1.5")}>
                    <div
                      lang={scriptLang(m.text, m.language)}
                      className={cn(
                        "relative max-w-[85%] rounded-lg px-2.5 pb-1.5 pt-1.5 text-[15px] leading-snug text-wa-text shadow-[0_1px_0.5px_rgba(11,20,26,0.13)] sm:max-w-[70%]",
                        mine ? "bg-wa-out" : "bg-wa-in",
                        !sameAsPrev && (mine ? "rounded-tr-none" : "rounded-tl-none"),
                        m.pending === "failed" && "opacity-80",
                      )}
                    >
                      {!sameAsPrev ? (
                        <span
                          aria-hidden
                          className={cn(
                            "absolute top-0 size-0 border-t-[8px]",
                            mine
                              ? "-right-2 border-r-[8px] border-r-transparent border-t-wa-out"
                              : "-left-2 border-l-[8px] border-l-transparent border-t-wa-in",
                          )}
                        />
                      ) : null}
                      {m.sender === "ops" && !mine ? (
                        <div className="mb-0.5 text-xs font-semibold text-wa-green">{m.sender_name ? `${m.sender_name} · ${brand} team` : `${brand} team`}</div>
                      ) : null}
                      {m.channel === "voice" ? (
                        <div className="mb-0.5 flex items-center gap-1 text-[11px] text-wa-meta">
                          <Phone className="size-3" aria-hidden /> Voice
                        </div>
                      ) : null}
                      <span className="whitespace-pre-wrap break-words">{m.text}</span>
                      {m.card?.type === "payment_link" ? <PayCard card={m.card} lang={m.language ?? lang} /> : null}
                      <span className="float-right ml-2 mt-1.5 inline-flex translate-y-0.5 items-center gap-0.5 text-[11px] leading-none text-wa-meta">
                        <time dateTime={m.created_at}>{format(d, "HH:mm")}</time>
                        {mine ? <Ticks m={m} read={read} /> : null}
                      </span>
                    </div>
                  </div>
                )}
                {m.pending === "failed" && onRetry ? (
                  <button type="button" onClick={() => onRetry(m)} className="mt-0.5 self-end text-[11px] text-red-600 underline dark:text-red-400">
                    {t(lang, "sendFailed")}
                  </button>
                ) : null}
                {m.chips?.length && m.id === activeChipsId ? (
                  <div
                    className="mt-1 flex max-w-[85%] flex-wrap gap-1.5 sm:max-w-[70%]"
                    role="group"
                    aria-label="Quick replies"
                  >
                    {m.chips.map((c) => (
                      <button
                        key={c.value + c.label}
                        type="button"
                        lang={scriptLang(c.label, m.language)}
                        disabled={disabled || i < lastInIdx}
                        onClick={() => onSend(c.value)}
                        className="rounded-full bg-wa-chip px-3.5 py-1.5 text-sm font-medium text-wa-chip-fg shadow-[0_1px_0.5px_rgba(11,20,26,0.13)] hover:brightness-95 active:brightness-90 disabled:opacity-50"
                      >
                        {c.label}
                      </button>
                    ))}
                  </div>
                ) : null}
              </li>
            );
          })}
          {typing ? (
            <li className="mt-1.5 flex justify-start" aria-label={t(lang, "typing")}>
              <div className="flex items-center gap-1 rounded-lg rounded-tl-none bg-wa-in px-3 py-3 shadow-sm">
                {[0, 1, 2].map((k) => (
                  <span key={k} className="size-2 animate-typing rounded-full bg-wa-meta" style={{ animationDelay: `${k * 0.18}s` }} />
                ))}
              </div>
            </li>
          ) : null}
        </ol>
        <div ref={endRef} />
      </div>

      <form onSubmit={submit} className="flex shrink-0 items-end gap-2 bg-wa-composer px-2 pb-[max(0.5rem,env(safe-area-inset-bottom))] pt-2">
        <label htmlFor="composer" className="sr-only">
          {t(lang, "placeholder")}
        </label>
        <input
          id="composer"
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder={t(lang, "placeholder")}
          autoComplete="off"
          disabled={disabled}
          lang={lang === "hi" ? "hi" : lang === "ta" ? "ta" : "en"}
          className="h-11 min-w-0 flex-1 rounded-full border-0 bg-white px-4 text-[15px] text-wa-text placeholder:text-wa-meta dark:bg-[#2a3942]"
        />
        <button
          type="submit"
          aria-label={t(lang, "send")}
          disabled={disabled || !text.trim()}
          className="grid size-11 shrink-0 place-items-center rounded-full bg-wa-green text-white disabled:opacity-60"
        >
          <SendHorizontal className="size-5" aria-hidden />
        </button>
      </form>
    </div>
  );
}
