import { useQuery } from "@tanstack/react-query";
import { PhoneIncoming } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useParams, useSearchParams } from "react-router";
import { api, ApiError } from "@/api/client";
import { keys, mergeChatMessages, type PendingMessage } from "@/api/cache";
import { useEventStream } from "@/api/sse";
import type { CallEvent, CallTurnResponse, ChatConversationResponse, ConvState, Lang, Message, MessagesResponse } from "@/api/types";
import { Loading } from "@/components/states";
import { uid } from "@/lib/utils";
import { CallScreen } from "./CallScreen";
import { ChatView } from "./ChatView";
import { t as tr } from "./i18n";

const CHAT_EVENTS = ["message", "state", "call"];

export default function ChatPage() {
  const { id = "" } = useParams();
  const [sp] = useSearchParams();
  const token = sp.get("t") ?? "";
  const base = `/api/chat/conversations/${encodeURIComponent(id)}`;
  const q = `?t=${encodeURIComponent(token)}`;

  const conv = useQuery<ChatConversationResponse, ApiError>({
    queryKey: keys.chat(id, token),
    queryFn: () => api.get<ChatConversationResponse>(base + q),
    staleTime: Infinity,
  });

  const [messages, setMessages] = useState<PendingMessage[]>([]);
  const [inFlight, setInFlight] = useState(0);
  const [state, setState] = useState<ConvState | null>(null);
  const [call, setCall] = useState<CallEvent | null>(null);

  useEffect(() => {
    if (conv.data) {
      setMessages((cur) => mergeChatMessages(cur, conv.data.messages));
      setState(conv.data.conversation.state);
    }
  }, [conv.data]);

  const lang: Lang = conv.data?.conversation.language ?? "en";
  const brand = conv.data?.conversation.brand ?? "Dellivery";

  useEffect(() => {
    document.title = `${brand} · Dellivery`;
    document.documentElement.lang = lang === "hi" ? "hi" : lang === "ta" ? "ta" : "en";
  }, [brand, lang]);

  const onEvent = useCallback((type: string, data: unknown) => {
    if (type === "message") setMessages((cur) => mergeChatMessages(cur, [data as Message]));
    else if (type === "state") setState((data as { state: ConvState }).state);
    else if (type === "call") setCall(data as CallEvent);
  }, []);
  useEventStream(conv.data ? base + "/stream" + q : null, CHAT_EVENTS, onEvent);

  const send = useCallback(
    async (text: string, existing?: PendingMessage) => {
      const client_msg_id = existing?.client_msg_id ?? uid("cm-");
      const optimistic: PendingMessage = existing
        ? { ...existing, pending: "sending" }
        : {
            id: `tmp-${client_msg_id}`,
            client_msg_id,
            direction: "in",
            sender: "customer",
            text,
            channel: "webchat",
            created_at: new Date().toISOString(),
            pending: "sending",
          };
      setMessages((cur) => (existing ? cur.map((m) => (m.id === existing.id ? optimistic : m)) : [...cur, optimistic]));
      setInFlight((n) => n + 1);
      try {
        const res = await api.post<MessagesResponse>(`${base}/messages${q}`, { text, client_msg_id });
        setMessages((cur) =>
          mergeChatMessages(
            cur.map((m) => (m.id === optimistic.id ? { ...m, pending: "sent" } : m)),
            res.messages,
          ),
        );
      } catch {
        setMessages((cur) => cur.map((m) => (m.id === optimistic.id ? { ...m, pending: "failed" } : m)));
      } finally {
        setInFlight((n) => n - 1);
      }
    },
    [base, q],
  );

  const onTurn = useCallback(
    async (transcript: string, language: Lang) => {
      const res = await api.post<CallTurnResponse>(`${base}/call/${encodeURIComponent(call!.call_id)}/turn${q}`, { transcript, language });
      setMessages((cur) => mergeChatMessages(cur, res.messages));
      return res;
    },
    [base, q, call],
  );

  const devActions = useMemo(
    () =>
      import.meta.env.VITE_MOCK === "1" ? (
        <button
          type="button"
          onClick={() => void import("@/mocks/server").then((m) => m.simulateCall(id))}
          className="inline-flex items-center gap-1 rounded-full bg-white/15 px-2.5 py-1 text-xs font-medium hover:bg-white/25"
          title="Mock mode only"
        >
          <PhoneIncoming className="size-3.5" aria-hidden /> Simulate call
        </button>
      ) : null,
    [id],
  );

  if (conv.isPending) return <Loading />;
  if (conv.isError) {
    return (
      <div className="grid h-dvh place-items-center bg-wa-wall p-6 text-center text-wa-text">
        <p role="alert">{conv.error.status === 403 || conv.error.status === 404 ? tr("en", "linkError") : conv.error.message}</p>
      </div>
    );
  }

  const closed = state === "OPTED_OUT";
  return (
    <>
      <ChatView
        brand={brand}
        lang={lang}
        messages={messages}
        typing={inFlight > 0}
        onSend={(text) => void send(text)}
        onRetry={(m) => void send(m.text, m)}
        disabled={closed}
        devActions={devActions}
      />
      {call ? <CallScreen key={call.call_id} call={call} brand={brand} onTurn={onTurn} onClose={() => setCall(null)} /> : null}
    </>
  );
}
