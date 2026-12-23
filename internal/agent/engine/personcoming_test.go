package engine_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// "We're connecting you to our team" holds until someone takes over: an
// unclear or off-topic message gets the same promise again, not "I didn't
// understand". A real request is still handled.
func TestPersonComingIsNotTakenBack(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	last := func(text string) string {
		require.Len(t, h.Send(id, text), 1, "one answer to %q", text)
		v, err := h.Engine.View(t.Context(), id)
		require.NoError(t, err)
		return v.Messages[len(v.Messages)-1].TemplateID
	}

	assert.Equal(t, string(templates.HandoffHuman), last("cancel "+n.AWB[:3]+"X9Y8Z7W6 of my neighbour"))
	for _, text := range []string{"yes", "hmm", "who won the cricket match?", "yes"} {
		assert.Equal(t, string(templates.HandedToOps), last(text), text)
	}
	v, err := h.Engine.View(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, store.StateHuman, v.Conversation.State)
	handoffs := 0
	for _, ev := range v.Timeline {
		if ev.Type == "handoff.ops" {
			handoffs++
		}
	}
	assert.Equal(t, 1, handoffs, "still the first handoff")
	assert.Zero(t, h.WriteEvents(n.AWB))

	assert.Equal(t, string(templates.ReattemptConfirm), last("send it tomorrow evening"))
	last("yes")
	assert.Equal(t, 1, h.WriteEvents(n.AWB))
}
