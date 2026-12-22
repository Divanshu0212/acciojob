package ingest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

var window = config.ContactWindow{Start: 8 * time.Hour, End: 21 * time.Hour}

func ist(h, m int) time.Time { return time.Date(2026, 12, 22, h, m, 0, 0, clock.IST) }

func TestPriorityFormula(t *testing.T) {
	assert.InDelta(t, 877.5, Priority(1000, tms.ReasonFutureDeliveryRequested, 2), 1e-9) // 1000×0.75×0.9×1.3
	assert.InDelta(t, 750, Priority(1000, "FUTURE_DELIVERY", 1), 1e-9)
	assert.InDelta(t, 250, Priority(1000, tms.ReasonCustomerRefused, 1), 1e-9)
	assert.InDelta(t, 550, Priority(1000, tms.ReasonCustomerNotReachable, 1), 1e-9)
	assert.InDelta(t, 600, Priority(1000, tms.ReasonAddressIssue, 1), 1e-9)
	assert.InDelta(t, 600, Priority(1000, tms.ReasonCODNotReady, 1), 1e-9)
	assert.InDelta(t, 480, Priority(1000, tms.ReasonCODNotReady, 3), 1e-9) // ×0.8, no boost
	assert.InDelta(t, 400, Priority(1000, "SOMETHING_NEW", 1), 1e-9)
	assert.Zero(t, Priority(-5, tms.ReasonAddressIssue, 1))
	// A cheaper 2nd attempt can outrank a pricier 1st attempt.
	assert.Greater(t, Priority(800, tms.ReasonCODNotReady, 2), Priority(900, tms.ReasonCODNotReady, 1))
}

func TestGhostScore(t *testing.T) {
	night := ist(2, 0)
	day := ist(14, 0)
	g, s := Ghost(tms.NDR{ReasonCode: tms.ReasonFutureDeliveryRequested, CourierRemark: "Customer asked to come later", AttemptedAt: night})
	assert.InDelta(t, 0.5, g, 1e-9)
	assert.Equal(t, []string{SignalNightAttempt}, s)

	g, s = Ghost(tms.NDR{ReasonCode: tms.ReasonAddressIssue, CourierRemark: "Phone switched off", AttemptedAt: night})
	assert.InDelta(t, 0.8, g, 1e-9)
	assert.Equal(t, []string{SignalNightAttempt, SignalRemarkMismatch}, s)

	g, s = Ghost(tms.NDR{ReasonCode: tms.ReasonAddressIssue, CourierRemark: "Pincode mismatch", AttemptedAt: day})
	assert.Zero(t, g)
	assert.Empty(t, s)

	assert.True(t, NightAttempt(ist(22, 0)))
	assert.True(t, NightAttempt(ist(5, 59)))
	assert.False(t, NightAttempt(ist(6, 0)))
	assert.False(t, NightAttempt(time.Time{}))
	assert.False(t, RemarkMismatch(tms.ReasonCustomerRefused, "Customer says not ordered"))
	assert.False(t, RemarkMismatch(tms.ReasonCustomerRefused, ""))
	assert.True(t, RemarkMismatch(tms.ReasonCODNotReady, "Address incomplete"))
}

func TestContactableAtQuietHours(t *testing.T) {
	assert.Equal(t, ist(8, 0), ContactableAt(window, ist(2, 0)), "02:00 → 08:00 same day")
	assert.Equal(t, ist(10, 30), ContactableAt(window, ist(10, 30)))
	assert.Equal(t, ist(8, 0).AddDate(0, 0, 1), ContactableAt(window, ist(21, 0)), "21:00 → 08:00 next day")
	assert.Equal(t, ist(8, 0).AddDate(0, 0, 1), ContactableAt(window, ist(23, 30)))
}

func TestContactableMinutes(t *testing.T) {
	assert.InDelta(t, 30, ContactableMinutes(window, ist(8, 0), ist(8, 30)), 1e-9)
	assert.InDelta(t, 30, ContactableMinutes(window, ist(2, 0), ist(8, 30)), 1e-9, "overnight does not count")
	assert.InDelta(t, 60+30, ContactableMinutes(window, ist(20, 0), ist(8, 30).AddDate(0, 0, 1)), 1e-9)
	assert.Zero(t, ContactableMinutes(window, ist(9, 0), ist(8, 0)))
	wrap := config.ContactWindow{Start: 22 * time.Hour, End: 2 * time.Hour}
	assert.InDelta(t, 240, ContactableMinutes(wrap, ist(20, 0), ist(8, 0).AddDate(0, 0, 1)), 1e-9)
}

func TestBudgetSlidingWindow(t *testing.T) {
	fc := clock.NewFake(ist(10, 0))
	b := NewBudget(2, fc)
	assert.True(t, b.Take())
	fc.Advance(30 * time.Second)
	assert.True(t, b.Take())
	assert.False(t, b.Take())
	assert.Zero(t, b.Available())
	fc.Advance(31 * time.Second)
	assert.Equal(t, 1, b.Available())
	assert.True(t, b.Take())
	assert.False(t, b.Take())
}

func TestFirstContactDueSkipsQuietHours(t *testing.T) {
	const sla = 30 * time.Minute
	assert.Equal(t, ist(10, 30), FirstContactDue(window, ist(10, 0), sla).In(clock.IST))
	assert.Equal(t, ist(8, 30), FirstContactDue(window, ist(2, 0), sla).In(clock.IST), "overnight: 08:00 + 30 min")
	assert.Equal(t, ist(8, 20).AddDate(0, 0, 1), FirstContactDue(window, ist(20, 50), sla).In(clock.IST), "10 min tonight, 20 tomorrow")
	assert.Equal(t, ist(21, 0), FirstContactDue(window, ist(20, 30), sla).In(clock.IST))
}
