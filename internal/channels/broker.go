// Package channels is the outbound side of every conversation: the send
// gateway (the last gate before a customer sees anything) and an in-process
// event broker that the ops SSE stream subscribes to.
package channels

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// Event types (docs/api-contract.md, ops SSE).
const (
	EventConversationUpdated = "conversation.updated"
	EventMessageCreated      = "message.created"
	EventTimelineAppended    = "timeline.appended"
)

// Event is one published change. Data is a JSON-marshallable value:
// store.Conversation for conversation.updated, MessageEvent for
// message.created, TimelineEvent for timeline.appended. Data never
// carries unmasked PII beyond what the console already shows.
type Event struct {
	Type           string    `json:"type"`
	ConversationID string    `json:"conversation_id"`
	Brand          string    `json:"brand,omitempty"`
	At             time.Time `json:"at"`
	Data           any       `json:"data"`
}

// Filter selects events for a subscriber (nil = all).
type Filter func(Event) bool

type subscriber struct {
	ch     chan Event
	filter Filter
}

// Broker is an in-process pub/sub. Publish never blocks: a subscriber
// whose buffer is full misses the event (counted in Dropped), which the SSE
// client recovers from by refetching.
type Broker struct {
	mu      sync.RWMutex
	subs    map[uint64]*subscriber
	next    uint64
	buffer  int
	dropped atomic.Uint64
}

// NewBroker returns a broker whose subscribers get a buffer of size buffer
// (default 256).
func NewBroker(buffer int) *Broker {
	if buffer <= 0 {
		buffer = 256
	}
	return &Broker{subs: map[uint64]*subscriber{}, buffer: buffer}
}

// Publish fans e out to every matching subscriber.
func (b *Broker) Publish(e Event) {
	if b == nil {
		return
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, s := range b.subs {
		if s.filter != nil && !s.filter(e) {
			continue
		}
		select {
		case s.ch <- e:
		default:
			b.dropped.Add(1)
		}
	}
}

// Subscribe returns a channel of events matching filter. The channel is
// closed when ctx ends.
func (b *Broker) Subscribe(ctx context.Context, filter Filter) <-chan Event {
	s := &subscriber{ch: make(chan Event, b.buffer), filter: filter}
	b.mu.Lock()
	id := b.next
	b.next++
	b.subs[id] = s
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		delete(b.subs, id)
		close(s.ch)
		b.mu.Unlock()
	}()
	return s.ch
}

// Subscribers is the current subscriber count.
func (b *Broker) Subscribers() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

// Dropped is how many deliveries were skipped because a buffer was full.
func (b *Broker) Dropped() uint64 { return b.dropped.Load() }

// ForConversation is a Filter for one conversation's events.
func ForConversation(id string) Filter {
	return func(e Event) bool { return e.ConversationID == id }
}
