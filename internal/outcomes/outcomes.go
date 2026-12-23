// Package outcomes finds out whether the re-attempts we booked were
// delivered, for the "re-attempt success" metric. Once the booked day is
// over it reads the shipment (GET only, lowest priority lane) and looks at
// what the TMS recorded after our booking.
//
// The sandbox has never been seen reporting a delivery, so EventDelivered is
// our assumption about the real TMS: one constant to change. Until a result
// is known the console says so and shows no percentage.
package outcomes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

const (
	// Every booking without a result is looked up at most once per recheck,
	// for giveUpDays after the booked day.
	recheck    = 12 * time.Hour
	giveUpDays = 7
	batch      = 20 // per run: 20 reads are under one minute of the TMS quota
)

// Result reads the outcome of the booking tagged noteTag from s: "" while
// the TMS reports nothing after it.
func Result(s tms.Shipment, noteTag string) (result string, at time.Time) {
	booked := -1
	for i, e := range s.Timeline {
		if e.Event == tms.EventReattemptScheduled && noteTag != "" && strings.Contains(e.Detail, noteTag) {
			booked = i
		}
	}
	if booked < 0 {
		return "", time.Time{} // not our booking: say nothing about it
	}
	for _, e := range s.Timeline[booked+1:] {
		switch e.Event {
		case tms.EventDelivered:
			return store.DeliveryDelivered, e.At
		case tms.EventDeliveryFailed:
			return store.DeliveryFailed, e.At
		case tms.EventRTOConfirmed:
			return store.DeliveryReturned, e.At
		}
	}
	return "", time.Time{}
}

// Checker looks up the bookings that are due.
type Checker struct {
	Store *store.Store
	// Shipment reads one shipment with the tenant's key, on lane P2.
	Shipment func(ctx context.Context, tenantID, awb string) (tms.Shipment, error)
	Clock    clock.Clock
}

// Check does one round and returns how many results it learned. A shipment
// that cannot be read is tried again on the next run.
func (c *Checker) Check(ctx context.Context) (found int, err error) {
	now := c.Clock.Now()
	day := func(d int) string { return now.In(clock.IST).AddDate(0, 0, d).Format(time.DateOnly) }
	due, err := store.ListDueDeliveries(ctx, c.Store.Pool, day(-giveUpDays), day(0), now.Add(-recheck), batch)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, d := range due {
		s, err := c.Shipment(ctx, d.TenantID, d.AWB)
		if err != nil {
			errs = append(errs, fmt.Errorf("outcomes: %s: %w", d.AWB, err))
			if ctx.Err() != nil {
				break
			}
			continue
		}
		res, at := Result(s, d.NoteTag)
		changed, err := store.SaveDeliveryResult(ctx, c.Store.Pool, d.WriteID, res, at, now)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !changed {
			continue
		}
		found++
		conv := d.ConversationID
		if _, err := store.Append(ctx, c.Store.Pool, store.Event{ConversationID: &conv, AWB: d.AWB, At: now, Actor: store.ActorTMS,
			Type: "delivery.result", Payload: map[string]any{"result": res, "booked_for": d.Day}}); err != nil {
			errs = append(errs, err)
		}
	}
	return found, errors.Join(errs...)
}
