package engine_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Whatever a customer says to agree with the read-back books it, once.
func TestAgreementBooksTheReadBackOnce(t *testing.T) {
	for _, yes := range []string{"no issues", "great, works for me", "badhiya", "कोई दिक्कत नहीं", "அப்படியே பண்ணுங்க", "super"} {
		h := onFriday(t)
		awb, id := startConv(h, "CUSTOMER_NOT_REACHABLE")
		h.Send(id, "tomorrow evening")
		assert.Zero(t, h.WriteEvents(awb), "%q: nothing is booked before the yes", yes)
		h.Send(id, yes)
		assertBooked(t, h, awb, "2026-12-26", "evening")
	}
}

// Agreement words inside another message book nothing.
func TestAgreementWordInAComplaintBooksNothing(t *testing.T) {
	for _, text := range []string{"great, still not delivered", "good service", "that does not work for me", "is that good"} {
		h := onFriday(t)
		awb, id := startConv(h, "CUSTOMER_NOT_REACHABLE")
		h.Send(id, "tomorrow evening")
		h.Send(id, text)
		assert.Zero(t, h.WriteEvents(awb), "%q", text)
	}
}
