package ingest_test

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/jobs/jobstest"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

func newIngestor(t *testing.T, env *jobstest.Env, mod func(*ingest.Config)) *ingest.Ingestor {
	t.Helper()
	cfg := ingest.Config{
		Store: env.Store, Registry: env.Registry, Tenants: env.Tenants, APIKey: env.Tenant.APIKey,
		Secret: jobstest.Secret, Window: config.ContactWindow{Start: 8 * time.Hour, End: 21 * time.Hour},
		Start: ingest.EngineStarter(env.Engine), PagePause: -1, Clock: env.Clock, Logger: env.Log,
	}
	if mod != nil {
		mod(&cfg)
	}
	ing, err := ingest.New(cfg)
	require.NoError(t, err)
	return ing
}

// pageCounter counts feed page requests (?page=N, no ?awb=) reaching the fake.
type pageCounter struct {
	mu sync.Mutex
	n  map[string]int
}

func (p *pageCounter) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/ndr" && r.URL.Query().Get("awb") == "" {
			p.mu.Lock()
			p.n[r.URL.Query().Get("page")]++
			p.mu.Unlock()
		}
		h.ServeHTTP(w, r)
	})
}

func (p *pageCounter) get(page string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n[page]
}

func TestPollResumesFromFailingPageAndIsIdempotent(t *testing.T) {
	pc := &pageCounter{n: map[string]int{}}
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 120, Wrap: pc.wrap})
	ing := newIngestor(t, env, func(c *ingest.Config) { c.PerPage = 20 })
	ctx := context.Background()

	// Pages 1–2 succeed, page 3 fails every retry (3 attempts).
	env.Fake.Chaos().Enqueue(tmsfake.FaultNone, tmsfake.FaultNone, tmsfake.Fault500, tmsfake.Fault500, tmsfake.Fault500)
	res, err := ing.Poll(ctx)
	require.Error(t, err)
	assert.Equal(t, 2, res.Pages)
	assert.Equal(t, 40, res.New)
	assert.Equal(t, 40, env.CountRows(`SELECT count(*) FROM ndr_events`))
	assert.Equal(t, 2, env.CountRows(`SELECT last_page FROM ingest_cursors WHERE status = 'open'`), "cursor stays before the failing page")

	res, err = ing.Poll(ctx)
	require.NoError(t, err)
	assert.True(t, res.Done)
	assert.Equal(t, 4, res.Pages, "resumes at page 3, not page 1")
	assert.Equal(t, 80, res.New)
	assert.Equal(t, 120, env.CountRows(`SELECT count(*) FROM ndr_events`))
	assert.Equal(t, 1, pc.get("1"))
	assert.Equal(t, 1, pc.get("2"))
	assert.Equal(t, 4, pc.get("3"), "3 failed attempts + 1 on resume")
	assert.Equal(t, 1, pc.get("6"))
	assert.Equal(t, 0, env.CountRows(`SELECT last_page FROM ingest_cursors WHERE status = 'open'`), "complete sweep resets the cursor")

	// A full re-poll is an idempotent upsert.
	res, err = ing.Poll(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, res.New)
	assert.Equal(t, 120, res.Updated)
	assert.Equal(t, 120, env.CountRows(`SELECT count(*) FROM ndr_events`))
	assert.Equal(t, 120, env.CountRows(`SELECT count(*) FROM ndr_events WHERE source = 'poll' AND tms_status = 'open'
		AND priority_score > 0 AND contactable_at IS NOT NULL`))
	assert.Zero(t, env.CountRows(`SELECT count(*) FROM conversations`), "ingestion alone starts nothing")

	var pii []string
	for _, n := range env.FeedNDRs() {
		pii = append(pii, n.Customer.Name, n.Customer.Phone)
	}
	env.NoPII(pii...)
}

func TestPriorityOrderingAndScores(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 30})
	ing := newIngestor(t, env, nil)
	ctx := context.Background()
	feed := env.FeedNDRs()
	_, err := ing.Ingest(ctx, feed, ingest.SourcePoll)
	require.NoError(t, err)

	q, err := ing.Queue(ctx, false, 100)
	require.NoError(t, err)
	require.Len(t, q, 30)
	byNDR := map[string]tms.NDR{}
	for _, n := range feed {
		byNDR[n.NDRID] = n
	}
	assert.True(t, sort.SliceIsSorted(q, func(i, j int) bool { return q[i].Priority > q[j].Priority }), "highest ₹-at-risk first")
	for _, e := range q {
		n := byNDR[e.NDRID]
		assert.InDelta(t, ingest.Priority(n.CODAmount, n.ReasonCode, n.AttemptNo), e.Priority, 0.001)
		g, sig := ingest.Ghost(n)
		assert.InDelta(t, g, e.Ghost, 0.001)
		assert.Equal(t, sig, e.GhostSignals)
		assert.Empty(t, e.ContactSkipped)
	}
	st, err := ing.Stats(ctx)
	require.NoError(t, err)
	assert.Equal(t, 30, st.Queued)
	assert.Equal(t, 30, st.Contactable, "ingested at 10:00 IST: contactable now")
}

func TestQuietHoursFirstContactAt0800(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{Now: time.Date(2026, 12, 22, 2, 0, 0, 0, clock.IST), NDRsPerTenant: 3})
	var started []string
	ing := newIngestor(t, env, func(c *ingest.Config) {
		c.AutoStart = true
		c.Start = func(_ context.Context, _, awb, _ string) (string, error) {
			started = append(started, awb)
			return "conv-" + awb, nil
		}
	})
	ctx := context.Background()
	feed := env.FeedNDRs()
	for i := range feed {
		feed[i].AttemptedAt = env.Clock.Now() // attempt logged at 02:00 IST
	}
	_, err := ing.Ingest(ctx, feed, ingest.SourceWebhook)
	require.NoError(t, err)

	q, err := ing.Queue(ctx, false, 10)
	require.NoError(t, err)
	require.Len(t, q, 3)
	for _, e := range q {
		require.NotNil(t, e.ContactableAt)
		assert.True(t, e.ContactableAt.Equal(time.Date(2026, 12, 22, 8, 0, 0, 0, clock.IST)), "first contact at 08:00 IST")
		assert.Contains(t, e.GhostSignals, ingest.SignalNightAttempt)
	}

	rep, err := ing.Dispatch(ctx)
	require.NoError(t, err)
	assert.Empty(t, rep.Started)
	assert.Equal(t, ingest.DeferQuietHours, rep.Deferred)
	assert.True(t, rep.NextWindow.Equal(time.Date(2026, 12, 22, 8, 0, 0, 0, clock.IST)))
	assert.Empty(t, started)

	env.Clock.Set(time.Date(2026, 12, 22, 7, 59, 0, 0, clock.IST))
	rep, _ = ing.Dispatch(ctx)
	assert.Empty(t, rep.Started)

	env.Clock.Set(time.Date(2026, 12, 22, 8, 0, 0, 0, clock.IST))
	rep, err = ing.Dispatch(ctx)
	require.NoError(t, err)
	assert.Len(t, rep.Started, 3)
	assert.Len(t, started, 3)
}

func TestStartBudgetPriorityOrderAndNoDoubleStart(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 8})
	ing := newIngestor(t, env, func(c *ingest.Config) { c.StartsPerMin = 3; c.AutoStart = true })
	ctx := context.Background()
	_, err := ing.Poll(ctx)
	require.NoError(t, err)
	before, err := ing.Queue(ctx, false, 100)
	require.NoError(t, err)

	rep, err := ing.StartTop(ctx, 10, ingest.StartOptions{})
	require.NoError(t, err)
	require.Len(t, rep.Started, 3, "budget: 3 starts per minute")
	assert.Equal(t, ingest.DeferBudget, rep.Deferred)
	assert.Zero(t, rep.BudgetLeft)
	for i, s := range rep.Started {
		assert.Equal(t, before[i].AWB, s.AWB, "priority order")
		assert.NotEmpty(t, s.ConversationID)
	}
	assert.Equal(t, 3, env.CountRows(`SELECT count(*) FROM conversations WHERE channel = 'webchat'`))

	// Same minute: nothing more.
	rep, err = ing.Dispatch(ctx)
	require.NoError(t, err)
	assert.Empty(t, rep.Started)

	env.Clock.Advance(61 * time.Second)
	rep, err = ing.Dispatch(ctx)
	require.NoError(t, err)
	assert.Len(t, rep.Started, 3)
	env.Clock.Advance(61 * time.Second)
	rep, err = ing.Dispatch(ctx)
	require.NoError(t, err)
	assert.Len(t, rep.Started, 2)
	assert.Empty(t, rep.Deferred)

	assert.Equal(t, 8, env.CountRows(`SELECT count(*) FROM conversations`))
	assert.Equal(t, 8, env.CountRows(`SELECT count(DISTINCT ndr_event_id) FROM conversations`), "one conversation per NDR")
	rest, _ := ing.Queue(ctx, false, 100)
	assert.Empty(t, rest)
}

func TestStartSkipsClosedOptedOutAndExisting(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 5})
	ing := newIngestor(t, env, nil)
	ctx := context.Background()
	feed := env.FeedNDRs()
	_, err := ing.Ingest(ctx, feed, ingest.SourcePoll)
	require.NoError(t, err)
	tenantID, err := ing.TenantID(ctx)
	require.NoError(t, err)

	closed, optedOut, existing := feed[0].AWB, feed[1].AWB, feed[2].AWB
	// Closed in the TMS after we ingested it (a reattempt closes the NDR).
	_, err = env.Client().Reattempt(ctx, tms.P1, closed, tms.ReattemptReq{Date: "2026-12-23", Slot: tms.SlotMorning}, "test-close-1")
	require.NoError(t, err)
	require.NoError(t, store.Suppress(ctx, env.Pool, tenantID, "", optedOut, "stop", env.Clock.Now()))
	_, err = ingest.EngineStarter(env.Engine)(ctx, env.Tenant.APIKey, existing, "manual")
	require.NoError(t, err)

	// AutoStart off: Dispatch does nothing; StartTop (ops) still works.
	rep, err := ing.Dispatch(ctx)
	require.NoError(t, err)
	assert.Empty(t, rep.Started)

	rep, err = ing.StartTop(ctx, 10, ingest.StartOptions{IgnoreBudget: true})
	require.NoError(t, err)
	assert.Len(t, rep.Started, 2)
	assert.Equal(t, map[string]int{store.SkipClosedInTMS: 1, store.SkipOptedOut: 1}, rep.Skipped)
	for _, s := range rep.Started {
		assert.NotContains(t, []string{closed, optedOut, existing}, s.AWB)
	}
	assert.Equal(t, 1, env.CountRows(`SELECT count(*) FROM conversations WHERE awb = $1`, existing))
	assert.Zero(t, env.CountRows(`SELECT count(*) FROM conversations WHERE awb IN ($1, $2)`, closed, optedOut))
	assert.Equal(t, 1, env.CountRows(`SELECT count(*) FROM ndr_events WHERE awb = $1 AND tms_status = 'closed'
		AND contact_skipped = 'closed_in_tms'`, closed))

	// A re-poll does not resurrect skipped NDRs.
	_, err = ing.Ingest(ctx, feed, ingest.SourcePoll)
	require.NoError(t, err)
	rep, err = ing.StartTop(ctx, 10, ingest.StartOptions{IgnoreBudget: true})
	require.NoError(t, err)
	assert.Empty(t, rep.Started)
	q, err := ing.Queue(ctx, true, 10)
	require.NoError(t, err)
	assert.Len(t, q, 2, "only the skipped ones remain queued (with includeSkipped)")
}

func TestStartTopStopsWhenTMSDown(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 3})
	ing := newIngestor(t, env, nil)
	ctx := context.Background()
	_, err := ing.Ingest(ctx, env.FeedNDRs(), ingest.SourcePoll)
	require.NoError(t, err)
	env.Fake.Chaos().Set(tmsfake.Faults{P500: 1})
	rep, err := ing.StartTop(ctx, 3, ingest.StartOptions{})
	require.NoError(t, err)
	assert.Equal(t, ingest.DeferTMS, rep.Deferred)
	assert.Empty(t, rep.Started)
	env.Fake.Chaos().Set(tmsfake.Faults{})
	q, _ := ing.Queue(ctx, false, 10)
	assert.Len(t, q, 3, "nothing skipped on a transient TMS failure")
}
