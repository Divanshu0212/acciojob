import { useEffect, useRef, useState } from "react";

export type StreamStatus = "connecting" | "open" | "reconnecting" | "closed";
export type StreamHandler = (type: string, data: unknown, id: string | null) => void;

export interface StreamOptions {
  url: string;
  events: string[];
  onEvent: StreamHandler;
  onStatus?: (s: StreamStatus) => void;
  /** Factory override (tests / mock mode). */
  createEventSource?: (url: string) => EventSource;
}

/**
 * Opens an SSE stream. The browser's EventSource reconnects on its own and
 * replays `Last-Event-ID` as a header. When the connection is closed for good
 * (e.g. a 502 from the proxy), we reconnect with exponential backoff and pass
 * the last seen id as the `last_event_id` query parameter, because a new
 * EventSource cannot set request headers.
 */
export function openStream(opts: StreamOptions): () => void {
  if (import.meta.env.VITE_MOCK === "1" && !opts.createEventSource) {
    let closed = false;
    let unsub: (() => void) | null = null;
    opts.onStatus?.("connecting");
    void import("../mocks/sse").then((m) => {
      if (closed) return;
      unsub = m.subscribe(opts.url, (type, data, id) => {
        if (opts.events.includes(type)) opts.onEvent(type, data, id);
      });
      opts.onStatus?.("open");
    });
    return () => {
      closed = true;
      unsub?.();
      opts.onStatus?.("closed");
    };
  }

  const make = opts.createEventSource ?? ((u: string) => new EventSource(u, { withCredentials: true }));
  let es: EventSource | null = null;
  let lastId: string | null = null;
  let attempt = 0;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let stopped = false;

  const connect = () => {
    if (stopped) return;
    let url = opts.url;
    if (lastId) url += (url.includes("?") ? "&" : "?") + "last_event_id=" + encodeURIComponent(lastId);
    es = make(url);
    opts.onStatus?.(attempt === 0 ? "connecting" : "reconnecting");
    es.onopen = () => {
      attempt = 0;
      opts.onStatus?.("open");
    };
    es.onerror = () => {
      if (!es || es.readyState !== 2 /* CLOSED */) {
        opts.onStatus?.("reconnecting");
        return;
      }
      es.close();
      attempt += 1;
      const delay = Math.min(30_000, 500 * 2 ** Math.min(attempt, 6));
      opts.onStatus?.("reconnecting");
      timer = setTimeout(connect, delay);
    };
    for (const name of opts.events) {
      es.addEventListener(name, (ev) => {
        const me = ev as MessageEvent<string>;
        if (me.lastEventId) lastId = me.lastEventId;
        let data: unknown;
        try {
          data = JSON.parse(me.data);
        } catch {
          return;
        }
        opts.onEvent(name, data, me.lastEventId || null);
      });
    }
  };
  connect();

  return () => {
    stopped = true;
    if (timer) clearTimeout(timer);
    es?.close();
    opts.onStatus?.("closed");
  };
}

/** React hook around openStream; the handler may change between renders. */
export function useEventStream(url: string | null, events: string[], onEvent: StreamHandler): StreamStatus {
  const [status, setStatus] = useState<StreamStatus>("connecting");
  const handler = useRef(onEvent);
  useEffect(() => {
    handler.current = onEvent;
  });
  const eventsKey = events.join(",");
  useEffect(() => {
    if (!url) return;
    return openStream({
      url,
      events: eventsKey.split(","),
      onEvent: (t, d, id) => handler.current(t, d, id),
      onStatus: setStatus,
    });
  }, [url, eventsKey]);
  return status;
}
