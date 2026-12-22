package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// Server-sent events (docs/api-contract.md "Ops SSE", chat stream and
// resolved detail #4). One generic Hub per stream:
//
//   - every stored event gets an `id:` of the form "<boot>-<seq>"; the last
//     RingSize events are kept in memory and replayed to a client that
//     reconnects with Last-Event-ID (header) or ?last_event_id= (query);
//     ids from another process lifetime, or older than the ring, cannot be
//     replayed (the client refetches);
//   - periodic ticks (metrics.tick, resilience.tick) are broadcast without
//     an id and are not stored: a reconnecting client gets a fresh one;
//   - a heartbeat comment every 15s keeps proxies from closing the stream;
//   - a subscriber that falls behind (buffer full) is disconnected so it
//     reconnects and replays instead of silently missing events;
//   - streams end on client disconnect and when graceful shutdown begins.

// Defaults.
const (
	DefaultRingSize  = 500
	DefaultHeartbeat = 15 * time.Second
	subscriberBuffer = 256
)

// SSEEvent is one event on a stream.
type SSEEvent struct {
	Seq  uint64 // 0 = not stored, no id line
	Name string
	Key  string // filter key (conversation id)
	Data []byte
}

type sseSub struct {
	ch     chan SSEEvent
	filter func(SSEEvent) bool
	dead   chan struct{}
}

// Hub fans events out to SSE subscribers and keeps a replay ring.
type Hub struct {
	boot      string
	size      int
	Heartbeat time.Duration

	mu   sync.Mutex
	seq  uint64
	ring []SSEEvent // oldest first, at most size
	subs map[*sseSub]struct{}
}

// NewHub returns a hub with a replay ring of size events (0 = 500).
func NewHub(size int) *Hub {
	if size <= 0 {
		size = DefaultRingSize
	}
	return &Hub{boot: strconv.FormatInt(time.Now().UnixNano(), 36), size: size, Heartbeat: DefaultHeartbeat,
		subs: map[*sseSub]struct{}{}}
}

func (h *Hub) id(seq uint64) string { return h.boot + "-" + strconv.FormatUint(seq, 10) }

// Publish stores and delivers a named event. key is what subscriber
// filters match on (the conversation id).
func (h *Hub) Publish(name, key string, data any) {
	h.emit(name, key, data, true)
}

// Broadcast delivers an event without storing it or giving it an id.
func (h *Hub) Broadcast(name, key string, data any) {
	h.emit(name, key, data, false)
}

func (h *Hub) emit(name, key string, data any, store bool) {
	b, err := json.Marshal(data)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ev := SSEEvent{Name: name, Key: key, Data: b}
	if store {
		h.seq++
		ev.Seq = h.seq
		if len(h.ring) >= h.size {
			copy(h.ring, h.ring[1:])
			h.ring = h.ring[:len(h.ring)-1]
		}
		h.ring = append(h.ring, ev)
	}
	for s := range h.subs {
		if s.filter != nil && !s.filter(ev) {
			continue
		}
		select {
		case s.ch <- ev:
		default: // too slow: drop it; it reconnects and replays
			delete(h.subs, s)
			close(s.dead)
		}
	}
}

// Subscribers is the number of connected clients.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// LastID is the id of the newest stored event ("" if none).
func (h *Hub) LastID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.seq == 0 {
		return ""
	}
	return h.id(h.seq)
}

// subscribe registers a subscriber and returns the backlog after lastID
// (atomically, so nothing falls between replay and live delivery).
// replayed=false means lastID was given but could not be honoured.
func (h *Hub) subscribe(filter func(SSEEvent) bool, lastID string) (*sseSub, []SSEEvent, bool) {
	s := &sseSub{ch: make(chan SSEEvent, subscriberBuffer), filter: filter, dead: make(chan struct{})}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subs[s] = struct{}{}
	if lastID == "" {
		return s, nil, true
	}
	boot, seqStr, ok := strings.Cut(lastID, "-")
	seq, err := strconv.ParseUint(seqStr, 10, 64)
	if !ok || err != nil || boot != h.boot || seq > h.seq {
		return s, nil, false
	}
	oldest := h.seq + 1
	if len(h.ring) > 0 {
		oldest = h.ring[0].Seq
	}
	if seq+1 < oldest {
		return s, nil, false
	}
	var backlog []SSEEvent
	for _, ev := range h.ring {
		if ev.Seq > seq && (filter == nil || filter(ev)) {
			backlog = append(backlog, ev)
		}
	}
	return s, backlog, true
}

func (h *Hub) unsubscribe(s *sseSub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[s]; ok {
		delete(h.subs, s)
		close(s.dead)
	}
}

func (h *Hub) write(w http.ResponseWriter, ev SSEEvent) error {
	var b strings.Builder
	if ev.Seq > 0 {
		b.WriteString("id: " + h.id(ev.Seq) + "\n")
	}
	b.WriteString("event: " + ev.Name + "\n")
	for _, line := range strings.Split(string(ev.Data), "\n") {
		b.WriteString("data: " + line + "\n")
	}
	b.WriteString("\n")
	_, err := w.Write([]byte(b.String()))
	return err
}

// Serve streams events matching filter until the client goes away or
// shutdown is cancelled.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, shutdown context.Context, filter func(SSEEvent) bool) {
	rc := http.NewResponseController(w)
	// Long-lived response: lift the server's read/write deadlines for it.
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	lastID := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if q := strings.TrimSpace(r.URL.Query().Get("last_event_id")); q != "" {
		lastID = q
	}
	sub, backlog, replayed := h.subscribe(filter, lastID)
	defer h.unsubscribe(sub)

	hd := w.Header()
	hd.Set("Content-Type", "text/event-stream; charset=utf-8")
	hd.Set("Cache-Control", "no-cache, no-transform")
	hd.Set("Connection", "keep-alive")
	hd.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	head := "retry: 3000\n\n"
	if !replayed {
		head = "retry: 3000\n: replay unavailable, refetch\n\n"
	}
	if _, err := w.Write([]byte(head)); err != nil {
		return
	}
	for _, ev := range backlog {
		if h.write(w, ev) != nil {
			return
		}
	}
	if rc.Flush() != nil {
		return
	}
	if shutdown == nil {
		shutdown = context.Background()
	}
	hb := h.Heartbeat
	if hb <= 0 {
		hb = DefaultHeartbeat
	}
	tick := time.NewTicker(hb)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-shutdown.Done():
			return
		case <-sub.dead:
			return
		case ev := <-sub.ch:
			if h.write(w, ev) != nil {
				return
			}
			// drain what is already queued before flushing
			for n := len(sub.ch); n > 0; n-- {
				if h.write(w, <-sub.ch) != nil {
					return
				}
			}
			if rc.Flush() != nil {
				return
			}
		case <-tick.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}

// ---- Realtime: broker → hubs, plus periodic ticks ------------------------

// Realtime turns engine/broker events into the ops and chat SSE streams.
type Realtime struct {
	Broker *channels.Broker
	Ops    *Hub
	Chat   *Hub
	// Summary renders a conversation for conversation.updated.
	Summary func(ctx context.Context, id string) (ConversationSummary, error)
	// WaitingRows renders waiting NDRs for queue.updated.
	WaitingRows func(ctx context.Context, ids []string) ([]ConversationSummary, error)
	// Kpis / Resilience feed metrics.tick (10s) and resilience.tick (5s).
	// Nil disables the tick. They run only while an ops client is connected.
	Kpis       func(ctx context.Context) (any, error)
	Resilience func(ctx context.Context) (any, error)
	// Shutdown ends every stream when graceful shutdown starts.
	Shutdown context.Context
	Logger   *slog.Logger

	MetricsEvery    time.Duration // default 10s
	ResilienceEvery time.Duration // default 5s
}

// NewRealtime builds a Realtime with fresh hubs.
func NewRealtime(b *channels.Broker, shutdown context.Context, log *slog.Logger) *Realtime {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Realtime{Broker: b, Ops: NewHub(0), Chat: NewHub(0), Shutdown: shutdown, Logger: log}
}

// Run pumps broker events and ticks until ctx ends. Start it once.
func (rt *Realtime) Run(ctx context.Context) {
	events := rt.Broker.Subscribe(ctx, nil)
	me, re := rt.MetricsEvery, rt.ResilienceEvery
	if me <= 0 {
		me = 10 * time.Second
	}
	if re <= 0 {
		re = 5 * time.Second
	}
	mt, rtk := time.NewTicker(me), time.NewTicker(re)
	defer mt.Stop()
	defer rtk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			rt.handle(ctx, ev)
		case <-mt.C:
			rt.tick(ctx, "metrics.tick", rt.Kpis)
		case <-rtk.C:
			rt.tick(ctx, "resilience.tick", rt.Resilience)
		}
	}
}

func (rt *Realtime) tick(ctx context.Context, name string, fn func(context.Context) (any, error)) {
	if fn == nil || rt.Ops.Subscribers() == 0 {
		return
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	v, err := fn(tctx)
	if err != nil {
		rt.Logger.Warn("sse tick", "event", name, "err", err)
		return
	}
	rt.Ops.Broadcast(name, "", v)
}

func (rt *Realtime) handle(ctx context.Context, ev channels.Event) {
	switch ev.Type {
	case channels.EventConversationUpdated:
		if rt.Summary != nil {
			sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			s, err := rt.Summary(sctx, ev.ConversationID)
			cancel()
			if err == nil {
				rt.Ops.Publish(ev.Type, ev.ConversationID, s)
			} else {
				rt.Logger.Warn("sse summary", "conversation_id", ev.ConversationID, "err", err)
			}
		}
		if c, ok := ev.Data.(store.Conversation); ok {
			rt.Chat.Publish("state", ev.ConversationID, map[string]string{"state": c.State})
		}
	case ingest.EventQueueUpdated:
		if q, ok := ev.Data.(ingest.QueueEvent); ok {
			rt.queueUpdated(ctx, q)
		}
	case channels.EventMessageCreated:
		me, ok := ev.Data.(channels.MessageEvent)
		if !ok {
			return
		}
		m := APIMessageFrom(me.Message)
		rt.Ops.Publish(ev.Type, ev.ConversationID, OpsMessageEvent{ConversationID: me.ConversationID, Message: m})
		if me.Message.Status != store.MessageDraft {
			rt.Chat.Publish("message", ev.ConversationID, m)
		}
	case channels.EventTimelineAppended:
		te, ok := ev.Data.(channels.TimelineEvent)
		if !ok || hiddenTimelineType(te.Event.Type) {
			return
		}
		te.Event.At = te.Event.At.UTC()
		rt.Ops.Publish(ev.Type, ev.ConversationID, te)
	}
}

func (rt *Realtime) queueUpdated(ctx context.Context, q ingest.QueueEvent) {
	out := QueueUpdate{Added: []ConversationSummary{}, Starting: q.Starting, Stopped: q.Stopped}
	if len(q.Added) > 0 && rt.WaitingRows != nil {
		sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		rows, err := rt.WaitingRows(sctx, q.Added)
		if err != nil {
			rt.Logger.Warn("sse queue rows", "rows", len(q.Added), "err", err)
			return
		}
		out.Added = rows
	}
	if out.Starting == nil {
		out.Starting = []string{}
	}
	if out.Stopped == nil {
		out.Stopped = []ingest.StartStop{}
	}
	if len(out.Added)+len(out.Starting)+len(out.Stopped) > 0 {
		rt.Ops.Publish(ingest.EventQueueUpdated, "", out)
	}
}

// OpsMessageEvent is message.created's data on the ops stream.
type OpsMessageEvent struct {
	ConversationID string     `json:"conversation_id"`
	Message        APIMessage `json:"message"`
}

// hiddenTimelineType: the Decision Trace is served as `trace`, not as
// timeline rows.
func hiddenTimelineType(t string) bool { return t == "turn.trace" }

// PublishCall sends a `call` event to a conversation's chat stream.
func (rt *Realtime) PublishCall(convID string, ev CallEvent) {
	rt.Chat.Publish("call", convID, ev)
}

// ServeOps is GET /api/ops/stream.
func (rt *Realtime) ServeOps(w http.ResponseWriter, r *http.Request) {
	rt.Ops.Serve(w, r, rt.Shutdown, nil)
}

// ServeChat streams one conversation's chat events.
func (rt *Realtime) ServeChat(w http.ResponseWriter, r *http.Request, convID string) {
	rt.Chat.Serve(w, r, rt.Shutdown, func(e SSEEvent) bool { return e.Key == convID })
}
