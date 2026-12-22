package ingest_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/jobs/jobstest"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// queueLog collects the ingestor's queue events.
type queueLog struct {
	mu     sync.Mutex
	events []ingest.QueueEvent
}

func listenQueue(t *testing.T, b *channels.Broker) *queueLog {
	l := &queueLog{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := b.Subscribe(ctx, func(e channels.Event) bool { return e.Type == ingest.EventQueueUpdated })
	go func() {
		for e := range ch {
			l.mu.Lock()
			l.events = append(l.events, e.Data.(ingest.QueueEvent))
			l.mu.Unlock()
		}
	}()
	return l
}

func (l *queueLog) stopped() map[string]ingest.StartStop {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]ingest.StartStop{}
	for _, e := range l.events {
		for _, s := range e.Stopped {
			out[s.NDREventID] = s
		}
	}
	return out
}

func (l *queueLog) ids(pick func(ingest.QueueEvent) []string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, e := range l.events {
		out = append(out, pick(e)...)
	}
	return out
}

func queueIDs(t *testing.T, ing *ingest.Ingestor) (ids []string, awb map[string]string) {
	t.Helper()
	q, err := ing.Queue(context.Background(), false, 500)
	require.NoError(t, err)
	awb = map[string]string{}
	for _, n := range q {
		ids = append(ids, n.ID)
		awb[n.ID] = n.AWB
	}
	return ids, awb
}

func TestStartOneIsIdempotentAndAnnounced(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 4})
	b := channels.NewBroker(0)
	log := listenQueue(t, b)
	ing := newIngestor(t, env, func(c *ingest.Config) { c.Broker = b; c.StartsPerMin = 2 })
	t.Cleanup(ing.Close)
	ctx := context.Background()
	_, err := ing.Poll(ctx)
	require.NoError(t, err)
	ids, awb := queueIDs(t, ing)
	require.Len(t, ids, 4)
	require.Eventually(t, func() bool {
		return len(log.ids(func(e ingest.QueueEvent) []string { return e.Added })) == 4
	}, 5*time.Second, 5*time.Millisecond, "new NDRs are announced")
	_, err = ing.Poll(ctx)
	require.NoError(t, err)

	st, err := ing.StartOne(ctx, ids[0], ingest.StartOptions{})
	require.NoError(t, err)
	assert.Equal(t, awb[ids[0]], st.AWB)
	assert.NotEmpty(t, env.Outbound(st.ConversationID), "the opener was sent")
	assert.Equal(t, 1, ing.Budget().Available(), "counts against the budget")

	again, err := ing.StartOne(ctx, ids[0], ingest.StartOptions{})
	require.NoError(t, err)
	assert.Equal(t, st.ConversationID, again.ConversationID, "a second click returns the same conversation")
	assert.Equal(t, 1, env.CountRows(`SELECT count(*) FROM conversations`))
	assert.Len(t, log.ids(func(e ingest.QueueEvent) []string { return e.Added }), 4, "a re-poll announces nothing new")

	// Closed in the TMS meanwhile: nobody is contacted, the NDR leaves the queue.
	_, err = env.Client().Reattempt(ctx, tms.P1, awb[ids[1]], tms.ReattemptReq{Date: "2026-12-23", Slot: tms.SlotMorning}, "close-1")
	require.NoError(t, err)
	_, err = ing.StartOne(ctx, ids[1], ingest.StartOptions{})
	var skip *ingest.SkipError
	require.ErrorAs(t, err, &skip)
	assert.Equal(t, store.SkipClosedInTMS, skip.Reason)
	require.Eventually(t, func() bool { return log.stopped()[ids[1]].Removed }, 5*time.Second, 5*time.Millisecond)
	_, err = ing.StartOne(ctx, ids[1], ingest.StartOptions{})
	require.ErrorIs(t, err, ingest.ErrNotWaiting)
	_, err = ing.StartOne(ctx, "00000000-0000-0000-0000-000000000000", ingest.StartOptions{})
	require.ErrorIs(t, err, ingest.ErrNotWaiting)

	env.Fake.Chaos().Set(tmsfake.Faults{P500: 1})
	_, err = ing.StartOne(ctx, ids[2], ingest.StartOptions{})
	require.ErrorIs(t, err, ingest.ErrTMSUnavailable)
	env.Fake.Chaos().Set(tmsfake.Faults{})
	assert.Equal(t, 1, env.CountRows(`SELECT count(*) FROM conversations`))

	// Night: a start needs an explicit "yes, now".
	env.Clock.Set(time.Date(2026, 12, 22, 23, 0, 0, 0, clock.IST))
	_, err = ing.StartOne(ctx, ids[2], ingest.StartOptions{})
	require.ErrorIs(t, err, ingest.ErrOutsideWindow)
	_, err = ing.RequestStarts(ctx, ids[2:], ingest.StartOptions{})
	require.ErrorIs(t, err, ingest.ErrOutsideWindow)
	assert.Equal(t, 1, env.CountRows(`SELECT count(*) FROM conversations`))
	_, err = ing.StartOne(ctx, ids[2], ingest.StartOptions{IgnoreWindow: true})
	require.NoError(t, err)
}

func TestRequestStartsRunsInOrderWithinBudget(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 8})
	b := channels.NewBroker(0)
	log := listenQueue(t, b)
	var mu sync.Mutex
	var order []string
	ing := newIngestor(t, env, func(c *ingest.Config) {
		c.Broker, c.StartsPerMin = b, 3
		start := c.Start
		c.Start = func(ctx context.Context, key, awb, src string) (string, error) {
			mu.Lock()
			order = append(order, awb)
			mu.Unlock()
			return start(ctx, key, awb, src)
		}
	})
	t.Cleanup(ing.Close)
	ctx := context.Background()
	_, err := ing.Poll(ctx)
	require.NoError(t, err)
	ids, awb := queueIDs(t, ing)
	require.Len(t, ids, 8)
	started := func() int { mu.Lock(); defer mu.Unlock(); return len(order) }

	top, err := ing.TopWaiting(ctx, 5, ingest.StartOptions{})
	require.NoError(t, err)
	assert.Equal(t, ids[:5], top, "highest ₹ at risk first")
	// One of them is closed in the TMS by someone else before its turn.
	_, err = env.Client().Reattempt(ctx, tms.P1, awb[ids[1]], tms.ReattemptReq{Date: "2026-12-23", Slot: tms.SlotMorning}, "close-2")
	require.NoError(t, err)

	req, err := ing.RequestStarts(ctx, append([]string{"00000000-0000-0000-0000-000000000000"}, top...), ingest.StartOptions{})
	require.NoError(t, err)
	assert.Equal(t, ingest.StartRequest{Accepted: top, StartsPerMin: 3}, req)
	dup, err := ing.RequestStarts(ctx, top[3:], ingest.StartOptions{})
	require.NoError(t, err)
	assert.Empty(t, dup.Accepted, "already requested")

	// The budget: three tokens this minute (the closed one used a token too).
	require.Eventually(t, func() bool { return started() == 2 }, 10*time.Second, 10*time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, 2, started())
	assert.Equal(t, top[3:], ing.Starting(), "the rest is still pending")

	env.Clock.Advance(61 * time.Second)
	require.Eventually(t, func() bool { return len(ing.Starting()) == 0 }, 10*time.Second, 10*time.Millisecond)
	mu.Lock()
	assert.Equal(t, []string{awb[ids[0]], awb[ids[2]], awb[ids[3]], awb[ids[4]]}, order)
	mu.Unlock()
	assert.Equal(t, 4, env.CountRows(`SELECT count(DISTINCT ndr_event_id) FROM conversations`))
	assert.Equal(t, 4, env.CountRows(`SELECT count(*) FROM conversations`))
	require.Eventually(t, func() bool { return len(log.stopped()) == 1 }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, ingest.StartStop{NDREventID: ids[1], Reason: store.SkipClosedInTMS, Removed: true}, log.stopped()[ids[1]])
	assert.Equal(t, top, log.ids(func(e ingest.QueueEvent) []string { return e.Starting }))
}

func TestRequestStartsStopWhenTheWindowCloses(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 3, Now: time.Date(2026, 12, 22, 20, 59, 30, 0, clock.IST)})
	b := channels.NewBroker(0)
	log := listenQueue(t, b)
	ing := newIngestor(t, env, func(c *ingest.Config) { c.Broker, c.StartsPerMin = b, 1 })
	t.Cleanup(ing.Close)
	ctx := context.Background()
	_, err := ing.Poll(ctx)
	require.NoError(t, err)
	ids, _ := queueIDs(t, ing)
	_, err = ing.RequestStarts(ctx, ids, ingest.StartOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(ing.Starting()) == 2 }, 10*time.Second, 5*time.Millisecond)
	env.Clock.Advance(2 * time.Minute) // 21:01 IST
	require.Eventually(t, func() bool { return len(log.stopped()) == 2 }, 10*time.Second, 5*time.Millisecond)
	for _, s := range log.stopped() {
		assert.Equal(t, ingest.DeferQuietHours, s.Reason)
		assert.False(t, s.Removed, "still in the queue for the morning")
	}
	assert.Equal(t, 1, env.CountRows(`SELECT count(*) FROM conversations`))
	c, err := store.CountQueueViews(ctx, env.Pool, func() store.ConvFilter {
		sc, err := ing.Scope(ctx)
		require.NoError(t, err)
		return store.ConvFilter{Waiting: sc}
	}())
	require.NoError(t, err)
	assert.Equal(t, 2, c.Scheduled)
	assert.Zero(t, c.Waiting)
}

func TestStartReportCountsTheBudgetLeft(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 4})
	ing := newIngestor(t, env, func(c *ingest.Config) { c.StartsPerMin = 6 })
	ctx := context.Background()
	_, err := ing.Poll(ctx)
	require.NoError(t, err)
	rep, err := ing.StartTop(ctx, 2, ingest.StartOptions{})
	require.NoError(t, err)
	assert.Len(t, rep.Started, 2)
	assert.Equal(t, 4, rep.BudgetLeft)
}
