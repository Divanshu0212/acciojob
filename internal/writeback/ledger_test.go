package writeback_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

func TestHappyPathEachAction(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	ctx := context.Background()
	cases := []struct {
		p     writeback.Payload
		event string
	}{
		{reattempt(goodDate, "morning"), tms.EventReattemptScheduled},
		{writeback.AddressPayload{Line1: "12, Test Lane", Landmark: "Near Park", City: "Pune", Pincode: "411021"}, tms.EventAddressUpdated},
		{writeback.PrepaidPayload{}, tms.EventPaymentLinkSent},
		{writeback.RTOPayload{Reason: "CUSTOMER_REFUSED"}, tms.EventRTOConfirmed},
		{writeback.OptOutPayload{}, tms.EventOptedOut},
	}
	for i, tc := range cases {
		t.Run(string(tc.p.Action()), func(t *testing.T) {
			in := e.intent(t, i, tc.p)
			res, err := e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
			require.NoError(t, err)
			assert.Equal(t, writeback.StatusSucceeded, res.Status)
			assert.False(t, res.Replayed)
			require.NotNil(t, res.WriteResult)
			assert.Equal(t, in.AWB, res.WriteResult.AWB)
			assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tc.event))
			assert.Equal(t, []string{"tms.write.intent", "tms.write.attempt", "tms.write.succeeded"}, w.timelineTypes(t, res.IdempotencyKey))
			if tc.p.Action() == writeback.ActionReattempt {
				assert.Equal(t, 1, w.taggedReattempts(in.AWB, in.NoteTag()))
			}
			if tc.p.Action() == writeback.ActionRTO {
				sh, _ := w.fake.Shipment(in.AWB)
				_, found := sh.FindEvent(tms.EventRTOConfirmed, in.NoteTag())
				assert.True(t, found, "RTO reason carries the note tag")
			}
			// Timeline payloads are masked: no address line or landmark.
			evs, err := store.ListByCorrelation(ctx, w.pool, res.IdempotencyKey, 0)
			require.NoError(t, err)
			for _, ev := range evs {
				assert.NotContains(t, string(ev.Payload), "Test Lane")
				assert.NotContains(t, string(ev.Payload), "Near Park")
				require.NotNil(t, ev.ConversationID)
				assert.Equal(t, in.ConversationID, *ev.ConversationID)
			}
		})
	}
}

func TestReplayMakesNoTMSCall(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	ctx := context.Background()
	in := e.intent(t, 0, reattempt(goodDate, "evening"))
	r1, err := e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	require.Equal(t, writeback.StatusSucceeded, r1.Status)
	before := w.fake.Chaos().Stats().Requests

	r2, err := e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	assert.True(t, r2.Replayed)
	assert.Equal(t, writeback.StatusSucceeded, r2.Status)
	assert.Equal(t, r1.WriteID, r2.WriteID)
	assert.Equal(t, r1.WriteResult, r2.WriteResult)
	assert.Equal(t, before, w.fake.Chaos().Stats().Requests, "zero extra TMS calls")
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
}

func TestLostResponseIsReconciled(t *testing.T) {
	w := newWorld(t)
	// One attempt per call: the lost response surfaces as ErrAmbiguous and
	// the ledger must read back instead of re-sending.
	e := w.newTenant(t, envOpt{maxAttempts: 1})
	in := e.intent(t, 0, reattempt(goodDate, "morning"))
	w.fake.Chaos().Enqueue(tmsfake.FaultLost)

	res, err := e.ledger.Execute(context.Background(), in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	assert.Equal(t, writeback.StatusSucceededReconciled, res.Status)
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
	assert.Equal(t, 1, res.Attempts, "found by read-back, not re-sent")
	assert.Contains(t, w.timelineTypes(t, res.IdempotencyKey), "tms.write.ambiguous")
	assert.Contains(t, w.timelineTypes(t, res.IdempotencyKey), "tms.write.reconciled")
}

func TestLostResponseAbsorbedByClientRetry(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{maxAttempts: 3})
	in := e.intent(t, 0, reattempt(goodDate, "morning"))
	w.fake.Chaos().Enqueue(tmsfake.FaultLost) // same-key retry returns the cached body

	res, err := e.ledger.Execute(context.Background(), in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	assert.True(t, res.Status.Succeeded())
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
}

func TestPersistentLostResponsesReadBack(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{maxAttempts: 3})
	in := e.intent(t, 0, reattempt(goodDate, "afternoon"))
	w.fake.Chaos().Set(tmsfake.Faults{PLostResponse: 1, WritesOnly: true, Seed: 7})
	defer w.fake.Chaos().Set(tmsfake.Faults{})

	res, err := e.ledger.Execute(context.Background(), in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	assert.Equal(t, writeback.StatusSucceededReconciled, res.Status)
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
}

func TestFiveHundredThenSuccess(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{maxAttempts: 3})
	in := e.intent(t, 0, reattempt(goodDate, "morning"))
	w.fake.Chaos().Enqueue(tmsfake.Fault500)

	res, err := e.ledger.Execute(context.Background(), in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	// A 500 may or may not have applied: the ledger reads back (not found)
	// and only then re-sends, so the outcome is "reconciled".
	assert.Equal(t, writeback.StatusSucceededReconciled, res.Status)
	assert.Equal(t, 2, res.Attempts)
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
}

func TestPersistentFaultsThenReconcile(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	ctx := context.Background()
	in := e.intent(t, 0, reattempt(goodDate, "morning"))
	w.fake.Chaos().Set(tmsfake.Faults{P500: 1})

	res, err := e.ledger.Execute(ctx, in, confirmed(in, 300*time.Millisecond))
	require.NoError(t, err)
	assert.Equal(t, writeback.StatusPendingReconcile, res.Status)
	assert.False(t, res.Status.Final())
	assert.Zero(t, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))

	// A replay while still pending must not claim success.
	again, err := e.ledger.Execute(ctx, in, confirmed(in, 50*time.Millisecond))
	require.NoError(t, err)
	assert.Equal(t, writeback.StatusPendingReconcile, again.Status)

	w.fake.Chaos().Set(tmsfake.Faults{})
	done, err := e.ledger.ReconcilePending(ctx, 10)
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.Equal(t, writeback.StatusSucceededReconciled, done[0].Status)
	assert.Equal(t, in.ConversationID, done[0].ConversationID)
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
	assert.Equal(t, 1, w.taggedReattempts(in.AWB, in.NoteTag()))

	more, err := e.ledger.ReconcilePending(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, more)
	final, err := e.ledger.Execute(ctx, in, confirmed(in, time.Second))
	require.NoError(t, err)
	assert.True(t, final.Replayed)
	assert.Equal(t, writeback.StatusSucceededReconciled, final.Status)
}

func TestLostThenReconcileFindsIt(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{maxAttempts: 1})
	ctx := context.Background()
	in := e.intent(t, 0, reattempt(goodDate, "evening"))
	// The write is applied, then every read fails until the deadline.
	w.fake.Chaos().Enqueue(tmsfake.FaultLost)
	w.fake.Chaos().Set(tmsfake.Faults{P500: 1})
	res, err := e.ledger.Execute(ctx, in, confirmed(in, 200*time.Millisecond))
	require.NoError(t, err)
	assert.Equal(t, writeback.StatusPendingReconcile, res.Status)
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))

	w.fake.Chaos().Set(tmsfake.Faults{})
	done, err := e.ledger.ReconcilePending(ctx, 10)
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.Equal(t, writeback.StatusSucceededReconciled, done[0].Status)
	assert.Equal(t, 1, done[0].Attempts, "found by read-back, never re-sent")
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
}

func TestStaleCachedBodyIsNotSuccess(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	ctx := context.Background()
	in := e.intent(t, 0, reattempt(goodDate, "morning"))
	// Pre-seed the TMS idempotency cache: same key, different body.
	_, err := e.client.Reattempt(ctx, tms.P1, in.AWB, tms.ReattemptReq{Date: "2026-12-24", Slot: "evening", Note: "seed"}, in.Key())
	require.NoError(t, err)

	res, err := e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	assert.Equal(t, writeback.StatusSucceededReconciled, res.Status)
	require.NotNil(t, res.WriteResult)
	require.NotNil(t, res.WriteResult.NextAttempt)
	assert.Equal(t, writeback.ReattemptPayload{Date: goodDate, Slot: "morning"},
		writeback.ReattemptPayload{Date: res.WriteResult.NextAttempt.Date, Slot: res.WriteResult.NextAttempt.Slot})
	assert.Equal(t, 1, w.taggedReattempts(in.AWB, in.NoteTag()), "our write landed exactly once")
	types := w.timelineTypes(t, res.IdempotencyKey)
	assert.Contains(t, types, "tms.write.ambiguous")

	rows, err := store.ListWritesByConversation(ctx, w.pool, in.ConversationID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 1, rows[0].KeyGeneration, "poisoned key rotated once")
}

func TestKeyReusedAcrossAWBs(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	ctx := context.Background()
	in := e.intent(t, 0, writeback.PrepaidPayload{})
	other := e.awb(5)
	// Someone used our key on another AWB first: the TMS returns that body.
	r0, err := e.client.SwitchPrepaid(ctx, tms.P1, other, in.Key())
	require.NoError(t, err)
	require.Equal(t, other, r0.AWB)
	assert.False(t, writeback.Matches(in, r0), "AWB mismatch detected")

	res, err := e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	assert.Equal(t, writeback.StatusSucceededReconciled, res.Status)
	require.NotNil(t, res.WriteResult)
	assert.Equal(t, in.AWB, res.WriteResult.AWB)
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventPaymentLinkSent))
	assert.Equal(t, 1, w.fake.CountEvents(other, tms.EventPaymentLinkSent))
}

func TestGuardsAgainstDB(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	ctx := context.Background()
	exec := func(in writeback.Intent) (writeback.Result, error) {
		return e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
	}

	t.Run("unconfirmed payload", func(t *testing.T) {
		in := e.intent(t, 0, reattempt(goodDate, "morning"))
		before := w.fake.Chaos().Stats().Requests
		_, err := e.ledger.Execute(ctx, in, writeback.ExecOpts{ConfirmedHash: writeback.ConfirmHash(reattempt(goodDate, "evening"))})
		assert.ErrorIs(t, err, writeback.ErrNotConfirmed)
		_, err = e.ledger.Execute(ctx, in, writeback.ExecOpts{})
		assert.ErrorIs(t, err, writeback.ErrNotConfirmed)
		assert.Equal(t, before, w.fake.Chaos().Stats().Requests)
		rows, err := store.ListWritesByAWB(ctx, w.pool, e.tenantID, in.AWB)
		require.NoError(t, err)
		assert.Empty(t, rows, "nothing recorded")
	})

	t.Run("reattempt after rto", func(t *testing.T) {
		rto := e.intent(t, 1, writeback.RTOPayload{Reason: "CUSTOMER_REFUSED"})
		res, err := exec(rto)
		require.NoError(t, err)
		require.True(t, res.Status.Succeeded())
		re := rto
		re.Action, re.Payload = writeback.ActionReattempt, reattempt(goodDate, "morning")
		_, err = exec(re)
		assert.ErrorIs(t, err, writeback.ErrTerminal)
		assert.Zero(t, w.fake.CountEvents(rto.AWB, tms.EventReattemptScheduled))
	})

	t.Run("amendments", func(t *testing.T) {
		first := e.intent(t, 2, reattempt(goodDate, "morning"))
		res, err := exec(first)
		require.NoError(t, err)
		require.True(t, res.Status.Succeeded())

		second := first
		second.Payload = reattempt("2026-12-24", "evening")
		_, err = exec(second)
		assert.ErrorIs(t, err, writeback.ErrAmendmentLimit, "no revision bump")

		second.Revision = 1
		res, err = exec(second)
		require.NoError(t, err)
		assert.True(t, res.Status.Succeeded())
		assert.Equal(t, 2, w.fake.CountEvents(first.AWB, tms.EventReattemptScheduled))

		third := first
		third.Payload, third.Revision = reattempt("2026-12-25", "morning"), 2
		_, err = exec(third)
		assert.ErrorIs(t, err, writeback.ErrAmendmentLimit, "max one amendment")
	})

	t.Run("after opt-out", func(t *testing.T) {
		oo := e.intent(t, 3, writeback.OptOutPayload{})
		res, err := exec(oo)
		require.NoError(t, err)
		require.True(t, res.Status.Succeeded())
		re := oo
		re.Action, re.Payload = writeback.ActionReattempt, reattempt(goodDate, "morning")
		_, err = exec(re)
		assert.ErrorIs(t, err, writeback.ErrSuppressed)
		assert.ErrorIs(t, err, writeback.ErrTerminal)
	})

	t.Run("brand policy", func(t *testing.T) {
		in := e.intent(t, 4, writeback.PrepaidPayload{})
		opts := confirmed(in, time.Second)
		opts.Policy.AllowedActions = []writeback.Action{writeback.ActionReattempt}
		_, err := e.ledger.Execute(ctx, in, opts)
		assert.ErrorIs(t, err, writeback.ErrActionNotAllowed)
	})
}

func TestTMSOptedOutRejectsAndSuppresses(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	ctx := context.Background()
	in := e.intent(t, 0, reattempt(goodDate, "morning"))
	// Customer opted out on the TMS outside our ledger.
	_, err := e.client.OptOut(ctx, tms.P1, in.AWB, "outside-key")
	require.NoError(t, err)

	res, err := e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	assert.Equal(t, writeback.StatusRejected, res.Status)
	assert.Equal(t, tms.CodeOptedOut, res.ValidationError)

	var n int
	require.NoError(t, w.pool.QueryRow(ctx, `SELECT count(*) FROM suppression_list WHERE awb = $1`, in.AWB).Scan(&n))
	assert.Equal(t, 1, n)

	in2 := in
	in2.Payload = reattempt(goodDate, "evening")
	_, err = e.ledger.Execute(ctx, in2, confirmed(in2, time.Second))
	assert.ErrorIs(t, err, writeback.ErrSuppressed)

	// An opt-out intent on an already opted-out shipment is a success.
	oo := in
	oo.Action, oo.Payload = writeback.ActionOptOut, writeback.OptOutPayload{}
	_, err = e.ledger.Execute(ctx, oo, confirmed(oo, time.Second))
	assert.ErrorIs(t, err, writeback.ErrTerminal, "TMS already said OPTED_OUT")
}

func TestValidationErrorsAreRejectedWithoutRetry(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{maxAttempts: 5})
	ctx := context.Background()
	cases := []struct {
		p    writeback.Payload
		code string
	}{
		{reattempt("2026-12-30", "morning"), tms.CodeBadDate},
		{reattempt("2026-12-27", "morning"), tms.CodeBadDate}, // Sunday
		{writeback.AddressPayload{Line1: "1, Some Road", City: "X", Pincode: "999999"}, tms.CodeNotServiceable},
		{writeback.AddressPayload{Line1: "1, Some Road", City: "X", Pincode: "40002"}, tms.CodeBadPincode},
	}
	for i, tc := range cases {
		in := e.intent(t, i, tc.p)
		before := w.fake.Chaos().Stats().Requests
		res, err := e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
		require.NoError(t, err)
		assert.Equal(t, writeback.StatusRejected, res.Status)
		assert.Equal(t, tc.code, res.ValidationError)
		assert.NotEmpty(t, res.ValidationMessage)
		assert.Equal(t, uint64(1), w.fake.Chaos().Stats().Requests-before, "no retry")
		assert.Contains(t, w.timelineTypes(t, res.IdempotencyKey), "tms.write.rejected")

		again, err := e.ledger.Execute(ctx, in, confirmed(in, time.Second))
		require.NoError(t, err)
		assert.True(t, again.Replayed)
		assert.Equal(t, tc.code, again.ValidationError)
	}
	// A rejected write did not land, so a corrected payload is not an amendment.
	in := e.intent(t, 0, reattempt(goodDate, "morning"))
	res, err := e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
	require.NoError(t, err)
	assert.Equal(t, writeback.StatusSucceeded, res.Status)
}

func TestConcurrentExecuteSingleWrite(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	in := e.intent(t, 0, reattempt(goodDate, "morning"))
	w.fake.Chaos().Set(tmsfake.Faults{Latency: 20 * time.Millisecond, WritesOnly: true})
	defer w.fake.Chaos().Set(tmsfake.Faults{})

	var wg sync.WaitGroup
	results := make([]writeback.Result, 10)
	errs := make([]error, 10)
	for i := range 10 {
		wg.Go(func() {
			results[i], errs[i] = e.ledger.Execute(context.Background(), in, confirmed(in, 5*time.Second))
		})
	}
	wg.Wait()
	sent := 0
	for i := range 10 {
		require.NoError(t, errs[i])
		assert.True(t, results[i].Status.Succeeded(), "result %d: %s", i, results[i].Status)
		if !results[i].Replayed {
			sent++
		}
	}
	assert.Equal(t, 1, sent, "exactly one caller sent")
	assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
	assert.Equal(t, uint64(1), w.fake.Chaos().Stats().Eligible, "exactly one TMS write request")
}

func TestReconcileExpiredFails(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{cfg: writeback.Config{ReconcileMaxAge: time.Nanosecond}})
	ctx := context.Background()
	in := e.intent(t, 0, reattempt(goodDate, "morning"))
	w.fake.Chaos().Set(tmsfake.Faults{P500: 1})
	res, err := e.ledger.Execute(ctx, in, confirmed(in, 100*time.Millisecond))
	require.NoError(t, err)
	require.Equal(t, writeback.StatusPendingReconcile, res.Status)
	w.fake.Chaos().Set(tmsfake.Faults{})
	time.Sleep(time.Millisecond)
	done, err := e.ledger.ReconcilePending(ctx, 10)
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.Equal(t, writeback.StatusFailed, done[0].Status)
	assert.Zero(t, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled), "expired rows are never re-sent")
}

func TestReconcileNeedsKeyResolver(t *testing.T) {
	w := newWorld(t)
	l := writeback.New(w.st, nil, writeback.Config{})
	_, err := l.ReconcilePending(context.Background(), 1)
	assert.ErrorIs(t, err, writeback.ErrNoKeyResolver)
}

func TestBaselineFallbackWhenNoteDropped(t *testing.T) {
	in := writeback.Intent{TenantID: "t", TenantFP: "fp", ConversationID: "c", AWB: "A1", NDRID: "N1",
		Action: writeback.ActionReattempt, Payload: reattempt(goodDate, "morning")}
	sh := tms.Shipment{AWB: "A1", Timeline: []tms.TimelineEvent{{Event: tms.EventDeliveryFailed}}}
	assert.False(t, writeback.FoundInShipment(in, sh))
	sh.Timeline = append(sh.Timeline, tms.TimelineEvent{Event: tms.EventReattemptScheduled, Detail: goodDate + " morning: " + in.NoteTag()})
	sh.NextAttempt = &tms.NextAttempt{Date: goodDate, Slot: "morning"}
	assert.True(t, writeback.FoundInShipment(in, sh))
	sh.Timeline[1].Detail = goodDate + " morning: ndr-agent:someoneelse"
	assert.False(t, writeback.FoundInShipment(in, sh), "another intent's tag is not ours")
	b, _ := json.Marshal(writeback.BaselineOf(tms.Shipment{Timeline: sh.Timeline[:1]}))
	assert.Contains(t, string(b), "reattempt_count")
}

// Key regression: the TMS loses the response to a write that succeeded AND
// does not honour the Idempotency-Key. A client-side same-key re-send would
// schedule a second reattempt; the ledger must read back first instead.
func TestLostResponseKeyIgnoringTMSExactlyOnce(t *testing.T) {
	w := newWorld(t)
	w.fake.SetIgnoreIdempotency(true)
	for i, mode := range []tmsfake.LostMode{tmsfake.LostHijack, tmsfake.Lost504} {
		t.Run(map[tmsfake.LostMode]string{tmsfake.LostHijack: "hijack", tmsfake.Lost504: "504"}[mode], func(t *testing.T) {
			// maxAttempts 3: the client WOULD re-send in its default mode.
			e := w.newTenant(t, envOpt{maxAttempts: 3})
			in := e.intent(t, i, reattempt(goodDate, "morning"))
			w.fake.Chaos().Set(tmsfake.Faults{LostMode: mode})
			defer w.fake.Chaos().Set(tmsfake.Faults{})
			w.fake.Chaos().Enqueue(tmsfake.FaultLost)
			before := w.fake.Chaos().Stats().Requests

			res, err := e.ledger.Execute(context.Background(), in, confirmed(in, 5*time.Second))
			require.NoError(t, err)
			assert.Equal(t, writeback.StatusSucceededReconciled, res.Status)
			assert.Equal(t, 1, res.Attempts, "found by read-back, never re-sent")
			assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
			assert.Equal(t, 1, w.taggedReattempts(in.AWB, in.NoteTag()))
			assert.Equal(t, before+2, w.fake.Chaos().Stats().Requests, "one POST, one read-back GET")
		})
	}
	t.Run("500 then resend after read-back", func(t *testing.T) {
		e := w.newTenant(t, envOpt{maxAttempts: 3})
		in := e.intent(t, 2, reattempt(goodDate, "evening"))
		w.fake.Chaos().Enqueue(tmsfake.Fault500)
		res, err := e.ledger.Execute(context.Background(), in, confirmed(in, 5*time.Second))
		require.NoError(t, err)
		assert.True(t, res.Status.Succeeded())
		assert.Equal(t, 1, w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled))
	})
}

// An RTO (or opt-out) done outside our system, visible only in the
// shipment the engine read, blocks reattempt / address / prepaid.
func TestBaselineTerminalGuard(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	ctx := context.Background()

	check := func(t *testing.T, i int, outside func(awb string), want ...error) {
		t.Helper()
		for j, p := range []writeback.Payload{reattempt(goodDate, "morning"),
			writeback.AddressPayload{Line1: "12 MG Road", City: "Pune", Pincode: "411001"}, writeback.PrepaidPayload{}} {
			in := e.intent(t, i, p)
			if j == 0 {
				outside(in.AWB)
			}
			sh, err := e.client.GetShipment(ctx, tms.P1, in.AWB)
			require.NoError(t, err)
			before := len(w.fake.Timeline(in.AWB))
			opts := confirmed(in, 5*time.Second)
			opts.Baseline = &sh
			_, err = e.ledger.Execute(ctx, in, opts)
			for _, target := range want {
				assert.ErrorIs(t, err, target, "%T", p)
			}
			assert.Len(t, w.fake.Timeline(in.AWB), before, "nothing sent")
			rows, err := store.ListWritesByAWB(ctx, w.pool, e.tenantID, in.AWB)
			require.NoError(t, err)
			assert.Empty(t, rows, "nothing recorded")
		}
	}
	t.Run("rto outside", func(t *testing.T) {
		check(t, 0, func(awb string) {
			_, err := e.client.ConfirmRTO(ctx, tms.P1, awb, tms.RTOReq{Reason: "ops console"}, "outside-rto")
			require.NoError(t, err)
		}, writeback.ErrTerminal)
	})
	t.Run("opt-out outside", func(t *testing.T) {
		check(t, 1, func(awb string) {
			_, err := e.client.OptOut(ctx, tms.P1, awb, "outside-oo")
			require.NoError(t, err)
		}, writeback.ErrTerminal, writeback.ErrSuppressed)
	})
	t.Run("clean baseline allows", func(t *testing.T) {
		in := e.intent(t, 2, reattempt(goodDate, "morning"))
		sh, err := e.client.GetShipment(ctx, tms.P1, in.AWB)
		require.NoError(t, err)
		opts := confirmed(in, 5*time.Second)
		opts.Baseline = &sh
		res, err := e.ledger.Execute(ctx, in, opts)
		require.NoError(t, err)
		assert.Equal(t, writeback.StatusSucceeded, res.Status)
	})
}
