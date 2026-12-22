package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// courierSees returns what follows "<prefix>ndr-agent:<id> | " in awb's only
// event of the given kind.
func courierSees(t *testing.T, h *enginetest.Harness, awb, event string) string {
	t.Helper()
	var details []string
	for _, e := range h.Fake.Timeline(awb) {
		if e.Event == event {
			details = append(details, e.Detail)
		}
	}
	require.Len(t, details, 1)
	tag, note, ok := strings.Cut(details[0], " | ")
	require.True(t, ok, details[0])
	require.Regexp(t, `(^|: )ndr-agent:[0-9a-f]{12}$`, tag, "the tag comes first")
	return note
}

// The whole story in one conversation: the address was fixed, the customer
// disputes the last attempt, then picks a day.
func TestCourierNoteAfterAddressUpdateAndDispute(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonAddressIssue, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "Nobody came to my house yesterday")
	assert.Nil(t, h.Get(id).Outcome, "a complaint proposes nothing")
	h.Send(id, "My address is 47, Lake View Road, near Durga mandir, pincode 560034")
	h.Send(id, "yes")
	require.Equal(t, 1, h.Events(n.AWB, tms.EventAddressUpdated))
	sh, _ := h.Fake.Shipment(n.AWB)
	assert.Equal(t, "47, Lake View Road", sh.Address.Line1)
	require.Zero(t, h.Events(n.AWB, tms.EventReattemptScheduled))
	h.Send(id, "tomorrow evening")
	require.Zero(t, h.Events(n.AWB, tms.EventReattemptScheduled), "nothing before the yes")
	h.Send(id, "yes")

	note := courierSees(t, h, n.AWB, tms.EventReattemptScheduled)
	assert.Contains(t, note, "Evening slot")
	assert.Contains(t, note, "Address updated")
	assert.Contains(t, note, `Landmark "Durga mandir"`)
	assert.Contains(t, note, "Customer says nobody came last time, please call on arrival")
	assert.NotContains(t, note, "cash", "still cash on delivery: nothing about payment")
	for _, pii := range append(strings.Fields(enginetest.CustomerName), n.Customer.Phone, "47", "Lake View", n.Address.Line1) {
		assert.NotContains(t, note, pii)
	}
}

func TestCourierNoteClaimsNoMoreThanTheCustomerSaid(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})

	t.Run("nobody called", func(t *testing.T) {
		n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
		id, _ := h.Start(n.AWB)
		h.Send(id, "Nobody called me")
		h.Send(id, "tomorrow morning")
		h.Send(id, "yes")
		note := courierSees(t, h, n.AWB, tms.EventReattemptScheduled)
		assert.NotContains(t, note, "nobody came")
		assert.Contains(t, note, "disputes the last attempt, please call on arrival")
	})
	t.Run("address read back but not confirmed", func(t *testing.T) {
		n := h.NewNDR(tms.ReasonAddressIssue, "en")
		id, _ := h.Start(n.AWB)
		h.Send(id, "My address is 47, Lake View Road, near Durga mandir, pincode 560034")
		h.Send(id, "tomorrow evening") // no yes to the address: it is read back once more
		h.Send(id, "tomorrow evening")
		require.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)))
		h.Send(id, "yes")
		require.Zero(t, h.Events(n.AWB, tms.EventAddressUpdated))
		note := courierSees(t, h, n.AWB, tms.EventReattemptScheduled)
		assert.NotContains(t, note, "Address updated")
		assert.NotContains(t, note, "Durga")
	})
	t.Run("landmark names the customer", func(t *testing.T) {
		n := h.NewNDR(tms.ReasonAddressIssue, "en")
		id, _ := h.Start(n.AWB)
		h.Send(id, "My address is 47, Lake View Road, near Testwala bakery, pincode 560034")
		h.Send(id, "yes")
		require.Equal(t, 1, h.Events(n.AWB, tms.EventAddressUpdated))
		h.Send(id, "tomorrow evening")
		h.Send(id, "yes")
		note := courierSees(t, h, n.AWB, tms.EventReattemptScheduled)
		assert.Contains(t, note, "Address updated")
		assert.NotContains(t, note, "Testwala")
	})
}

// "No cash" is the TMS's word, not the customer's: a sent link is not a
// payment, and a payment made after the link is picked up.
func TestCourierNotePayment(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	payOnline := func() (string, string) {
		n := h.NewNDR(tms.ReasonCODNotReady, "en")
		id, _ := h.Start(n.AWB)
		h.Send(id, "I will pay online")
		h.Send(id, "yes")
		require.Equal(t, 1, h.Events(n.AWB, tms.EventPaymentLinkSent))
		return n.AWB, id
	}
	schedule := func(id string) {
		h.Send(id, "tomorrow afternoon")
		h.Send(id, "yes")
	}

	awb, id := payOnline()
	schedule(id)
	note := courierSees(t, h, awb, tms.EventReattemptScheduled)
	assert.Contains(t, note, "Payment link sent, may pay online")
	assert.NotContains(t, note, "No cash")

	awb, id = payOnline()
	h.Fake.SetPaymentMode(awb, "PREPAID")
	schedule(id)
	note = courierSees(t, h, awb, tms.EventReattemptScheduled)
	assert.Contains(t, note, "No cash, paid online")
	assert.NotContains(t, note, "link")
}

// The TMS cannot be read when the note is composed: the write still goes
// through, with what was last known.
func TestCourierNoteNeverBlocksTheWrite(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{TurnDeadline: 6 * time.Second})
	n := h.NewNDR(tms.ReasonCODNotReady, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "I will pay online")
	h.Send(id, "yes")
	h.Send(id, "tomorrow afternoon")
	h.Fake.SetPaymentMode(n.AWB, "PREPAID")
	h.Fake.Chaos().Enqueue(tmsfake.Fault500, tmsfake.Fault500, tmsfake.Fault500) // every try of the payment read
	h.Send(id, "yes")
	note := courierSees(t, h, n.AWB, tms.EventReattemptScheduled)
	assert.Contains(t, note, "Payment link sent, may pay online")
	assert.Equal(t, "RESOLVED", h.Get(id).State)
}

func TestCourierNoteOnReturn(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerRefused, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "I never ordered this")
	require.Zero(t, h.WriteEvents(n.AWB))
	h.Send(id, "yes")
	assert.Contains(t, courierSees(t, h, n.AWB, tms.EventRTOConfirmed), "Customer says not ordered, return to sender")

	// A return confirmed in the console says so, and never repeats free text.
	n = h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ = h.Start(n.AWB)
	_, err := h.Engine.OpsAction(t.Context(), id, "fatima", engine.OpsActionInput{Action: "rto", Reason: "spoke to " + enginetest.CustomerName})
	require.NoError(t, err)
	note := courierSees(t, h, n.AWB, tms.EventRTOConfirmed)
	assert.Contains(t, note, "support team")
	assert.NotContains(t, note, "Zorawar")
}

// Shadow mode: the note is composed when a human approves the write, and it
// is still the customer who confirmed.
func TestCourierNoteOnApprovedWrite(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	setBrand(t, h, n.Brand, func(c *brands.Config) { c.Autonomy = brands.AutonomyApproveWrites })
	id, _ := h.Start(n.AWB)
	h.Send(id, "Nobody came, tomorrow evening please")
	h.Send(id, "yes")
	require.Zero(t, h.WriteEvents(n.AWB))
	_, err := h.Engine.Approve(t.Context(), id, "ritu")
	require.NoError(t, err)
	assert.Contains(t, courierSees(t, h, n.AWB, tms.EventReattemptScheduled), "Customer says nobody came last time")
}
