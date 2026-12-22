package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// queueFixture seeds one tenant's NDRs and conversations.
type queueFixture struct {
	t    *testing.T
	pool *pgxpool.Pool
	ten  string
	now  time.Time
	n    int
}

func newQueueFixture(t *testing.T) *queueFixture {
	pool, _ := testutil.NewPostgres(t)
	now := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	ten, _, err := store.InsertTenantIfAbsent(context.Background(), pool, "fpqueue1", []byte{1}, "", now)
	require.NoError(t, err)
	return &queueFixture{t: t, pool: pool, ten: ten.ID, now: now}
}

func (f *queueFixture) scope() store.WaitingScope {
	return store.WaitingScope{TenantID: f.ten, Now: f.now, OpensAt: f.now}
}

type ndrOpt func(*tms.NDR)

// ndr stores an NDR; scored = as the ingestor would (a waiting row).
func (f *queueFixture) ndr(cod int, reason string, attempt int, scored bool, opts ...ndrOpt) store.NDREvent {
	f.t.Helper()
	f.n++
	in := tms.NDR{NDRID: fmt.Sprintf("ndr-%03d", f.n), AWB: fmt.Sprintf("TST%05d", f.n), Brand: "Plum", ReasonCode: reason,
		AttemptNo: attempt, CODAmount: cod, AttemptedAt: f.now.Add(-time.Duration(f.n) * time.Hour)}
	for _, o := range opts {
		o(&in)
	}
	ctx := context.Background()
	ev, err := store.UpsertNDR(ctx, f.pool, f.ten, in, "poll", f.now.Add(-time.Duration(f.n)*time.Minute))
	require.NoError(f.t, err)
	if scored {
		require.NoError(f.t, store.SetNDRScores(ctx, f.pool, ev.ID, store.NDRScores{
			Priority: store.ScorePriority(int64(cod), reason, attempt).Score, ContactableAt: f.now.Add(-time.Hour)}))
	}
	return ev
}

func (f *queueFixture) conv(ev store.NDREvent, state, owner string, flags ...string) string {
	f.t.Helper()
	ctx := context.Background()
	c, err := store.InsertConversation(ctx, f.pool, store.NewConversation{TenantID: f.ten, NDREventID: ev.ID, AWB: ev.AWB,
		Brand: ev.Brand, ReasonCode: ev.ReasonCode, Channel: "webchat", Language: "en", Script: "latin", State: state, Flags: flags, Now: f.now})
	require.NoError(f.t, err)
	_, err = f.pool.Exec(ctx, `UPDATE conversations SET owner = $2 WHERE id = $1`, c.ID, owner)
	require.NoError(f.t, err)
	return c.ID
}

func (f *queueFixture) list(filter store.ConvFilter) ([]store.ConvSummaryRow, int) {
	f.t.Helper()
	rows, _, total, err := store.ListConversationSummaries(context.Background(), f.pool, filter, nil, 500)
	require.NoError(f.t, err)
	require.Len(f.t, rows, total)
	return rows, total
}

// The queue mixes stored scores with scores computed in SQL, so both must
// come out the same for every reason and attempt.
func TestPrioritySQLMatchesGo(t *testing.T) {
	f := newQueueFixture(t)
	reasons := []string{tms.ReasonCustomerNotReachable, tms.ReasonAddressIssue, tms.ReasonFutureDeliveryRequested,
		tms.ReasonCODNotReady, tms.ReasonCustomerRefused, "SOMETHING_ELSE", "future_delivery"}
	want := map[string]float64{}
	for _, r := range reasons {
		for attempt := 1; attempt <= 4; attempt++ {
			for _, cod := range []int{0, 1, 333, 1649, 5499} {
				ev := f.ndr(cod, r, attempt, false) // no stored score: SQL computes it
				id := f.conv(ev, store.StateOpened, store.OwnerAgent)
				want[id] = store.ScorePriority(int64(cod), r, attempt).Score
			}
		}
	}
	rows, _ := f.list(store.ConvFilter{})
	require.Len(t, rows, len(want))
	for _, r := range rows {
		assert.InDelta(t, want[r.ID], r.Priority, 0.011, "%s attempt %d cod %d", r.ReasonCode, r.AttemptNo, r.CODAmount)
	}
}

func TestQueueUnionViewsAndCounts(t *testing.T) {
	f := newQueueFixture(t)
	ctx := context.Background()
	const r = tms.ReasonCODNotReady
	hi := "hindi"
	waiting := f.ndr(3000, r, 1, true, func(n *tms.NDR) { n.Customer.PreferredLanguage = &hi })
	retry := f.ndr(200, r, 1, true)
	require.NoError(t, store.MarkNDRSkipped(ctx, f.pool, retry.ID, store.SkipStartFailed, "", f.now))
	tomorrow := f.ndr(5000, r, 1, true)
	_, err := f.pool.Exec(ctx, `UPDATE ndr_events SET contactable_at = $2 WHERE id = $1`, tomorrow.ID, f.now.Add(8*time.Hour))
	require.NoError(t, err)

	// Not in the queue: closed in the TMS, opted out, never scored, another tenant's.
	closed := f.ndr(9000, r, 1, true)
	require.NoError(t, store.MarkNDRSkipped(ctx, f.pool, closed.ID, store.SkipClosedInTMS, "closed", f.now))
	optedOut := f.ndr(9000, r, 1, true)
	require.NoError(t, store.MarkNDRSkipped(ctx, f.pool, optedOut.ID, store.SkipOptedOut, "", f.now))
	f.ndr(9000, r, 1, false)

	want := map[string]string{waiting.ID: store.ViewWaiting, retry.ID: store.ViewWaiting, tomorrow.ID: store.ViewScheduled}
	for _, c := range []struct {
		state, owner string
		flags        []string
		view         string
	}{
		{store.StateOpened, store.OwnerAgent, nil, store.ViewInProgress},
		{store.StateConfirming, store.OwnerAgent, []string{store.FlagGhostAttempt}, store.ViewInProgress},
		{store.StateHuman, store.OwnerHuman, []string{store.FlagNeedsHuman}, store.ViewInProgress}, // someone has it
		{store.StateHuman, store.OwnerAgent, []string{store.FlagNeedsHuman}, store.ViewNeedsHuman},
		{store.StateHandedToOps, store.OwnerAgent, nil, store.ViewNeedsHuman},
		{store.StateQueued, store.OwnerAgent, []string{store.FlagNeedsHuman}, store.ViewNeedsHuman}, // kill switch
		{store.StatePendingTMS, store.OwnerAgent, []string{store.FlagAwaitingApproval}, store.ViewNeedsHuman},
		{store.StateResolved, store.OwnerAgent, []string{store.FlagNeedsHuman}, store.ViewDone},
		{store.StateOptedOut, store.OwnerAgent, []string{store.FlagOptedOut}, store.ViewDone},
	} {
		want[f.conv(f.ndr(1000, r, 1, true), c.state, c.owner, c.flags...)] = c.view
	}

	rows, total := f.list(store.ConvFilter{Waiting: f.scope()})
	got := map[string]string{}
	for _, x := range rows {
		got[x.ID] = x.View
		assert.Equal(t, x.View == store.ViewWaiting || x.View == store.ViewScheduled, x.Waiting != nil, x.View)
		if x.Waiting != nil {
			assert.Equal(t, store.StateQueued, x.State)
			assert.Equal(t, x.ID, x.NDREventID)
		}
	}
	assert.Equal(t, want, got)

	c, err := store.CountQueueViews(ctx, f.pool, store.ConvFilter{Waiting: f.scope()})
	require.NoError(t, err)
	assert.Equal(t, store.QueueCounts{Waiting: 2, Scheduled: 1, InProgress: 3, NeedsHuman: 4, Done: 2, NotContactedCODINR: 8200}, c)
	assert.Equal(t, total, c.Waiting+c.Scheduled+c.InProgress+c.NeedsHuman+c.Done, "every row is in exactly one view")
	for view, n := range map[string]int{store.ViewWaiting: c.Waiting, store.ViewScheduled: c.Scheduled,
		store.ViewInProgress: c.InProgress, store.ViewNeedsHuman: c.NeedsHuman, store.ViewDone: c.Done} {
		_, vt := f.list(store.ConvFilter{Views: []string{view}, Waiting: f.scope()})
		assert.Equal(t, n, vt, "tab %s lists what its count says", view)
	}
	skipped, err := store.CountSkippedNDRs(ctx, f.pool, f.ten)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{store.SkipClosedInTMS: 1, store.SkipOptedOut: 1}, skipped)

	// Contact window closed: nothing may be contacted yet, everything is scheduled.
	night := f.scope()
	night.OpensAt = f.now.Add(3 * time.Hour)
	c, err = store.CountQueueViews(ctx, f.pool, store.ConvFilter{Waiting: night})
	require.NoError(t, err)
	assert.Equal(t, []int{0, 3}, []int{c.Waiting, c.Scheduled})

	// The existing filters work on waiting rows.
	ids := func(cf store.ConvFilter) []string {
		cf.Waiting = f.scope()
		out := []string{}
		rs, _ := f.list(cf)
		for _, x := range rs {
			if x.Waiting != nil {
				out = append(out, x.ID)
			}
		}
		return out
	}
	allWaiting := []string{tomorrow.ID, waiting.ID, retry.ID} // ₹ at risk, highest first
	assert.Equal(t, allWaiting, ids(store.ConvFilter{}))
	assert.Equal(t, allWaiting, ids(store.ConvFilter{States: []string{store.StateQueued}}))
	assert.Equal(t, allWaiting, ids(store.ConvFilter{Outcomes: []string{"none"}, Reasons: []string{r}, Brands: []string{"Plum"}}))
	assert.Equal(t, []string{waiting.ID}, ids(store.ConvFilter{Languages: []string{"hi"}}), "language as the opener will use it")
	assert.Equal(t, []string{retry.ID}, ids(store.ConvFilter{AWBPrefix: retry.AWB}))
	assert.Empty(t, ids(store.ConvFilter{States: []string{store.StateOpened}}))
	assert.Empty(t, ids(store.ConvFilter{Outcomes: []string{"rescued"}}))
	assert.Empty(t, ids(store.ConvFilter{Flags: []string{store.FlagNeedsHuman}}))
	assert.Empty(t, ids(store.ConvFilter{Brands: []string{"boAt"}}))

	// Ingestion off: no waiting rows, conversations unaffected.
	off, _ := f.list(store.ConvFilter{})
	assert.Len(t, off, 9)

	byID, err := store.ListWaitingByID(ctx, f.pool, f.scope(), []string{waiting.ID, retry.ID, closed.ID})
	require.NoError(t, err)
	require.Len(t, byID, 2, "a skipped NDR is not waiting")
	assert.Equal(t, waiting.ID, byID[0].ID)
	assert.True(t, byID[0].Waiting.LanguageKnown)
	assert.False(t, byID[1].Waiting.LanguageKnown)
	assert.True(t, byID[1].Waiting.StartFailed)
}

// Every order pages through both kinds of row exactly once, in the order of
// the full list, including ties.
func TestQueuePagingAllOrders(t *testing.T) {
	f := newQueueFixture(t)
	for i := range 23 {
		ev := f.ndr(500*(i%4+1), tms.ReasonAddressIssue, i%3+1, true)
		if i%3 == 0 {
			f.conv(ev, store.StateOpened, store.OwnerAgent)
		}
	}
	for _, sort := range []string{"", store.SortPriority, store.SortSLA, store.SortOldest, store.SortRecent} {
		require.True(t, store.ValidSort(sort))
		cf := store.ConvFilter{Waiting: f.scope(), Sort: sort}
		full, _ := f.list(cf)
		require.Len(t, full, 23)
		var paged []string
		var cur *store.ConvCursor
		for {
			rows, next, total, err := store.ListConversationSummaries(context.Background(), f.pool, cf, cur, 4)
			require.NoError(t, err)
			require.Equal(t, 23, total)
			for _, r := range rows {
				paged = append(paged, r.ID)
			}
			if next == nil {
				break
			}
			cur = next
		}
		want := []string{}
		for i, r := range full {
			want = append(want, r.ID)
			if i == 0 {
				continue
			}
			p := full[i-1]
			switch sort {
			case store.SortOldest:
				assert.False(t, r.AttemptedAt.Before(*p.AttemptedAt), sort)
			case store.SortRecent:
				assert.False(t, r.LastActivityAt.After(p.LastActivityAt), sort)
			case store.SortSLA:
				if r.SLADueAt != nil {
					require.NotNil(t, p.SLADueAt, "rows without a deadline come last")
					assert.False(t, r.SLADueAt.Before(*p.SLADueAt), sort)
				}
			default:
				assert.LessOrEqual(t, r.Priority, p.Priority, sort)
			}
		}
		assert.Equal(t, want, paged, "sort %q", sort)
	}
	assert.False(t, store.ValidSort("awb; drop table"))
}
