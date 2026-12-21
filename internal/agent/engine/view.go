package engine

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// View is a conversation with its transcript, timeline and Decision Trace.
type View struct {
	Conversation store.Conversation       `json:"conversation"`
	Outcome      *Outcome                 `json:"outcome"`
	Messages     []store.Message          `json:"messages"`
	Timeline     []channels.TimelineEntry `json:"timeline"`
	Trace        []json.RawMessage        `json:"trace"`
}

// View loads a conversation for the console / eval GET.
func (e *Engine) View(ctx context.Context, convID string) (View, error) {
	c, err := store.GetConversation(ctx, e.st.Pool, convID)
	if errors.Is(err, store.ErrNotFound) {
		return View{}, ErrNotFound
	}
	if err != nil {
		return View{}, err
	}
	ms, err := store.ListMessages(ctx, e.st.Pool, convID)
	if err != nil {
		return View{}, err
	}
	evs, err := store.ListByConversation(ctx, e.st.Pool, convID, 0)
	if err != nil {
		return View{}, err
	}
	v := View{Conversation: c, Messages: ms, Timeline: make([]channels.TimelineEntry, 0, len(evs)), Trace: []json.RawMessage{}}
	if v.Messages == nil {
		v.Messages = []store.Message{}
	}
	if len(c.Outcome) > 0 {
		o := decodeOutcome(c.Outcome)
		v.Outcome = &o
	}
	for _, ev := range evs {
		v.Timeline = append(v.Timeline, channels.StoredToTimeline(ev))
		if ev.Type == "turn.trace" {
			v.Trace = append(v.Trace, ev.Payload)
		}
	}
	return v, nil
}
