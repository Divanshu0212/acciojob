package engine_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// "Home by 7, come after that" is read back as an evening, never written
// without the customer's yes.
func TestHomeByATimeIsReadBack(t *testing.T) {
	h := onFriday(t)
	awb, id := startConv(h, "CUSTOMER_NOT_REACHABLE")
	h.Send(id, "I reach home by 7 tomorrow, come after that")
	assert.Zero(t, h.WriteEvents(awb))
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-26", "evening")
}
