package outcomes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/jobs/jobstest"
	"github.com/Divanshu0212/acciojob/internal/metrics"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func TestResultReadsWhatFollowsOurBooking(t *testing.T) {
	at := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
	failed := tms.TimelineEvent{Event: tms.EventDeliveryFailed, At: at.Add(-48 * time.Hour)}
	ours := tms.TimelineEvent{Event: tms.EventReattemptScheduled, Detail: "2026-12-23 evening: ndr-agent:abc"}
	ev := func(name string) tms.TimelineEvent { return tms.TimelineEvent{Event: name, At: at} }
	for name, c := range map[string]struct {
		tl   []tms.TimelineEvent
		want string
	}{
		"only the old failure":    {[]tms.TimelineEvent{failed, ours}, ""},
		"delivered":               {[]tms.TimelineEvent{failed, ours, ev(tms.EventDelivered)}, store.DeliveryDelivered},
		"failed again":            {[]tms.TimelineEvent{failed, ours, ev(tms.EventDeliveryFailed)}, store.DeliveryFailed},
		"the first result counts": {[]tms.TimelineEvent{ours, ev(tms.EventDeliveryFailed), ev(tms.EventDelivered)}, store.DeliveryFailed},
		"returned":                {[]tms.TimelineEvent{failed, ours, ev(tms.EventRTOConfirmed)}, store.DeliveryReturned},
		"an address change":       {[]tms.TimelineEvent{ours, ev(tms.EventAddressUpdated)}, ""},
		"somebody else's booking": {[]tms.TimelineEvent{{Event: tms.EventReattemptScheduled, Detail: "x"}, ev(tms.EventDelivered)}, ""},
	} {
		got, when := Result(tms.Shipment{Timeline: c.tl}, "ndr-agent:abc")
		assert.Equal(t, c.want, got, name)
		if c.want != "" {
			assert.Equal(t, at, when, name)
		}
	}
	got, _ := Result(tms.Shipment{Timeline: []tms.TimelineEvent{ours, ev(tms.EventDelivered)}}, "")
	assert.Empty(t, got, "a booking without a tag matches nothing")
}

func TestCheck(t *testing.T) {
	ctx := context.Background()
	env := jobstest.New(t, jobstest.Options{})
	reads := 0
	var down error
	c := &Checker{Store: env.Store, Clock: env.Clock, Shipment: func(ctx context.Context, tenantID, awb string) (tms.Shipment, error) {
		reads++
		if down != nil {
			return tms.Shipment{}, down
		}
		key, err := env.Tenants.APIKey(ctx, tenantID)
		require.NoError(t, err)
		require.Equal(t, env.Tenant.APIKey, key)
		return env.Client().GetShipment(ctx, tms.P2, awb)
	}}
	check := func(want int) {
		t.Helper()
		n, err := c.Check(ctx)
		require.NoError(t, err)
		assert.Equal(t, want, n)
	}
	kpis := func() metrics.Kpis {
		t.Helper()
		k, err := (&metrics.Service{St: env.Store}).Kpis(ctx)
		require.NoError(t, err)
		return k
	}
	// book talks a customer into a re-attempt tomorrow evening.
	book := func(channel string, replies ...string) (awb, conv string) {
		t.Helper()
		n, err := env.Client().CreateSandboxNDR(ctx, tms.P2, tms.SandboxNDRReq{ReasonCode: tms.ReasonCustomerNotReachable, Language: "en"})
		require.NoError(t, err)
		res, err := env.Engine.Start(ctx, engine.StartInput{TenantAPIKey: env.Tenant.APIKey, AWB: n.AWB, Channel: channel})
		require.NoError(t, err)
		for _, r := range replies {
			env.Clock.Advance(time.Second)
			_, err := env.Engine.HandleTurn(ctx, res.Conversation.ID, engine.InboundMessage{Text: r, Channel: channel})
			require.NoError(t, err)
		}
		return n.AWB, res.Conversation.ID
	}

	ok, okConv := book("webchat", "tomorrow evening", "yes")
	again, _ := book("webchat", "tomorrow evening", "yes")
	open, _ := book("webchat", "tomorrow evening", "yes")
	sent, _ := book("webchat", "tomorrow evening", "yes", "I changed my mind, cancel the order and send it back", "yes")
	judge, _ := book("eval", "tomorrow evening", "yes")
	book("webchat") // no answer, nothing booked
	for _, awb := range []string{ok, again, open, sent, judge} {
		require.Equal(t, 1, env.Fake.CountEvents(awb, tms.EventReattemptScheduled), awb)
	}
	require.Equal(t, 1, env.Fake.CountEvents(sent, tms.EventRTOConfirmed))

	check(0)
	env.Clock.Advance(24 * time.Hour) // the booked day itself
	check(0)
	assert.Zero(t, reads, "nothing is read before the booked day is over")
	k := kpis()
	assert.Nil(t, k.ReattemptSuccess, "no result is not 0%")
	assert.EqualValues(t, 3, k.ReattemptsWaiting, "not the returned one and not the judge's")

	env.Fake.CourierVisit(ok, true, "")
	env.Fake.CourierVisit(again, false, tms.ReasonCustomerNotReachable)
	env.Fake.CourierVisit(judge, true, "")
	env.Clock.Advance(24 * time.Hour)

	down = errors.New("TMS is down")
	_, err := c.Check(ctx)
	require.ErrorIs(t, err, down)
	down, reads = nil, 0
	check(2)
	assert.Equal(t, 3, reads, "not the returned one and not the judge's")
	check(0)
	assert.Equal(t, 3, reads, "the open one waits for the next round")

	k = kpis()
	require.NotNil(t, k.ReattemptSuccess)
	assert.InDelta(t, 0.5, *k.ReattemptSuccess, 1e-9)
	assert.EqualValues(t, 2, k.ReattemptResults)
	assert.EqualValues(t, 1, k.ReattemptsWaiting)
	var events int
	require.NoError(t, env.Pool.QueryRow(ctx, `SELECT count(*) FROM timeline_events WHERE conversation_id = $1::uuid AND type = 'delivery.result'
		AND masked_payload_json->>'result' = 'delivered'`, okConv).Scan(&events))
	assert.Equal(t, 1, events)

	env.Clock.Advance(13 * time.Hour)
	env.Fake.CourierVisit(open, true, "")
	check(1)
	assert.Equal(t, 4, reads)
	env.Clock.Advance(13 * time.Hour)
	check(0)
	assert.Equal(t, 4, reads, "a known result is not read again")
}

func TestGivesUpAfterAWeek(t *testing.T) {
	ctx := context.Background()
	env := jobstest.New(t, jobstest.Options{})
	n, err := env.Client().CreateSandboxNDR(ctx, tms.P2, tms.SandboxNDRReq{ReasonCode: tms.ReasonCustomerNotReachable, Language: "en"})
	require.NoError(t, err)
	res, err := env.Engine.Start(ctx, engine.StartInput{TenantAPIKey: env.Tenant.APIKey, AWB: n.AWB, Channel: "webchat"})
	require.NoError(t, err)
	for _, r := range []string{"tomorrow evening", "yes"} {
		_, err := env.Engine.HandleTurn(ctx, res.Conversation.ID, engine.InboundMessage{Text: r})
		require.NoError(t, err)
	}
	reads := 0
	c := &Checker{Store: env.Store, Clock: env.Clock, Shipment: func(ctx context.Context, _, awb string) (tms.Shipment, error) {
		reads++
		return env.Client().GetShipment(ctx, tms.P2, awb)
	}}
	for range 24 {
		env.Clock.Advance(12*time.Hour + time.Minute)
		_, err := c.Check(ctx)
		require.NoError(t, err)
	}
	assert.Greater(t, reads, 7)
	assert.LessOrEqual(t, reads, 2*giveUpDays, "twice a day for a week, then no more")
}
