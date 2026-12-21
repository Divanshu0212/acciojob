package channels

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBrokerFanOutFilterAndClose(t *testing.T) {
	b := NewBroker(2)
	ctx, cancel := context.WithCancel(context.Background())
	all := b.Subscribe(ctx, nil)
	one := b.Subscribe(ctx, ForConversation("c1"))
	require.Eventually(t, func() bool { return b.Subscribers() == 2 }, time.Second, time.Millisecond)

	b.Publish(Event{Type: EventMessageCreated, ConversationID: "c1"})
	b.Publish(Event{Type: EventMessageCreated, ConversationID: "c2"})
	assert.Equal(t, "c1", (<-all).ConversationID)
	assert.Equal(t, "c2", (<-all).ConversationID)
	assert.Equal(t, "c1", (<-one).ConversationID)

	// A full buffer drops instead of blocking the publisher.
	for range 5 {
		b.Publish(Event{Type: EventTimelineAppended, ConversationID: "c3"})
	}
	assert.Positive(t, b.Dropped())

	cancel()
	require.Eventually(t, func() bool { return b.Subscribers() == 0 }, time.Second, time.Millisecond)
	for range all {
	}
	var nilBroker *Broker
	nilBroker.Publish(Event{}) // no panic
}
