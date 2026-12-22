package tms_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// Tuesday 22 Dec 2026, 10:00 IST: reattempt window is 22..25 Dec.
var tuesday = time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)

type env struct {
	fake   *tmsfake.Fake
	srv    *httptest.Server
	tenant tms.Tenant
	client *tms.Client
	clock  *clock.Fake
	calls  *callLog
}

type callLog struct {
	mu   sync.Mutex
	recs []tms.CallRecord
}

func (l *callLog) OnCall(r tms.CallRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recs = append(l.recs, r)
}

func (l *callLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recs)
}

func (l *callLog) all() []tms.CallRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]tms.CallRecord(nil), l.recs...)
}

// fastPolicy retries quickly so tests stay fast.
var fastPolicy = tms.RetryPolicy{Base: time.Millisecond, Cap: 5 * time.Millisecond, MaxAttempts: 5, PerAttemptTimeout: 2 * time.Second}

func newEnv(t *testing.T, cfg tmsfake.Config, opts ...tms.Option) *env {
	t.Helper()
	fc := clock.NewFake(tuesday)
	if cfg.Clock == nil {
		cfg.Clock = fc
	}
	if cfg.RPM == 0 {
		cfg.RPM = -1
	}
	if cfg.NDRsPerTenant == 0 {
		cfg.NDRsPerTenant = 20
	}
	f := tmsfake.New(cfg)
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	ten := f.NewTenant("test")
	log := &callLog{}
	base := []tms.Option{tms.WithRPM(60000), tms.WithBurst(1000), tms.WithRetryPolicy(fastPolicy),
		tms.WithObserver(log), tms.WithClock(fc), tms.WithJitterSeed(1)}
	c := tms.New(srv.URL, ten.APIKey, append(base, opts...)...)
	t.Cleanup(c.Close)
	return &env{fake: f, srv: srv, tenant: ten, client: c, clock: fc, calls: log}
}

func (e *env) awb(i int) string { return e.fake.AWBs(e.tenant.APIKey)[i] }

func goodReattempt(note string) tms.ReattemptReq {
	return tms.ReattemptReq{Date: "2026-12-23", Slot: tms.SlotMorning, Note: note}
}

func TestRetries500ThenSucceeds(t *testing.T) {
	e := newEnv(t, tmsfake.Config{})
	e.fake.Chaos().Enqueue(tmsfake.Fault500, tmsfake.Fault500)

	s, err := e.client.GetShipment(context.Background(), tms.P0, e.awb(0))
	require.NoError(t, err)
	assert.Equal(t, e.awb(0), s.AWB)
	recs := e.calls.all()
	require.Len(t, recs, 3)
	assert.Equal(t, []int{500, 500, 200}, []int{recs[0].Status, recs[1].Status, recs[2].Status})
	assert.Equal(t, 3, recs[2].Attempt)
}

func TestWriteRetries500SameKeyOneEvent(t *testing.T) {
	e := newEnv(t, tmsfake.Config{})
	e.fake.Chaos().Enqueue(tmsfake.Fault500, tmsfake.FaultLost)

	res, err := e.client.Reattempt(context.Background(), tms.P1, e.awb(0), goodReattempt("ndr-agent:i1"), "key-1")
	require.NoError(t, err)
	assert.Equal(t, tms.StatusReattemptScheduled, res.Status)
	assert.Equal(t, 1, e.fake.CountEvents(e.awb(0), tms.EventReattemptScheduled))
	for _, r := range e.calls.all() {
		assert.Equal(t, "key-1", r.IdempotencyKey, "same key on every attempt")
	}
}

func TestHonoursRetryAfter(t *testing.T) {
	e := newEnv(t, tmsfake.Config{Faults: tmsfake.Faults{RetryAfter: 300 * time.Millisecond}})
	e.fake.Chaos().Enqueue(tmsfake.Fault429)

	start := time.Now()
	_, err := e.client.GetShipment(context.Background(), tms.P0, e.awb(0))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 280*time.Millisecond, "waited for Retry-After")
	assert.EqualValues(t, 1, e.client.Stats().RateLimited)
}

func TestRetryAfterPastDeadlineFailsFast(t *testing.T) {
	e := newEnv(t, tmsfake.Config{Faults: tmsfake.Faults{RetryAfter: 5 * time.Second}})
	e.fake.Chaos().Enqueue(tmsfake.Fault429)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	_, err := e.client.Reattempt(ctx, tms.P0, e.awb(0), goodReattempt("x"), "k-429")
	assert.Less(t, time.Since(start), 500*time.Millisecond)
	assert.ErrorIs(t, err, tms.ErrRateLimited)
	assert.NotErrorIs(t, err, tms.ErrAmbiguous, "a 429 is provably not applied")
	assert.False(t, e.client.Stats().Lanes.PausedUntil.IsZero())
}

func TestNeverRetriesDefinitiveErrors(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		call   func(e *env) error
		is     error
		code   string
		status int
	}{
		{"422 bad date", func(e *env) error {
			_, err := e.client.Reattempt(ctx, tms.P0, e.awb(0), tms.ReattemptReq{Date: "2026-12-30", Slot: "morning"}, "k")
			return err
		}, tms.ErrValidation, tms.CodeBadDate, 422},
		{"422 bad slot", func(e *env) error {
			_, err := e.client.Reattempt(ctx, tms.P0, e.awb(0), tms.ReattemptReq{Date: "2026-12-23", Slot: "night"}, "k")
			return err
		}, tms.ErrValidation, tms.CodeBadSlot, 422},
		{"422 bad pincode", func(e *env) error {
			_, err := e.client.UpdateAddress(ctx, tms.P0, e.awb(0), tms.AddressReq{Line1: "1 Road", City: "Mumbai", Pincode: "40002"}, "k")
			return err
		}, tms.ErrValidation, tms.CodeBadPincode, 422},
		{"422 not serviceable", func(e *env) error {
			_, err := e.client.UpdateAddress(ctx, tms.P0, e.awb(0), tms.AddressReq{Line1: "1 Road", City: "X", Pincode: "999999"}, "k")
			return err
		}, tms.ErrValidation, tms.CodeNotServiceable, 422},
		{"404 unknown awb", func(e *env) error {
			_, err := e.client.GetShipment(ctx, tms.P0, "DLVNOPE")
			return err
		}, tms.ErrNotFound, "NOT_FOUND", 404},
		{"404 unknown awb write", func(e *env) error {
			_, err := e.client.OptOut(ctx, tms.P0, "DLVNOPE", "k")
			return err
		}, tms.ErrNotFound, "NOT_FOUND", 404},
		{"409 opted out", func(e *env) error {
			_, err := e.client.OptOut(ctx, tms.P1, e.awb(1), "k-oo")
			require.NoError(t, err)
			e.calls.mu.Lock()
			e.calls.recs = nil
			e.calls.mu.Unlock()
			_, err = e.client.Reattempt(ctx, tms.P0, e.awb(1), goodReattempt("x"), "k-after")
			return err
		}, tms.ErrOptedOut, tms.CodeOptedOut, 409},
		{"401 bad key", func(e *env) error {
			c := tms.New(e.srv.URL, "wrong", tms.WithRPM(60000), tms.WithObserver(e.calls), tms.WithRetryPolicy(fastPolicy))
			defer c.Close()
			_, err := c.ListNDR(ctx, tms.P2, "open", 1, 10)
			return err
		}, tms.ErrUnauthorized, "UNAUTHORIZED", 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, tmsfake.Config{})
			err := tc.call(e)
			require.Error(t, err)
			assert.ErrorIs(t, err, tc.is)
			assert.NotErrorIs(t, err, tms.ErrAmbiguous)
			assert.Equal(t, 1, e.calls.count(), "exactly one attempt")
			var ve *tms.ValidationError
			var ae *tms.APIError
			switch {
			case errors.As(err, &ve):
				assert.Equal(t, tc.code, ve.Code)
				assert.Equal(t, tc.status, ve.Status)
			case errors.As(err, &ae):
				assert.Equal(t, tc.code, ae.Code)
				assert.Equal(t, tc.status, ae.Status)
			default:
				t.Fatalf("untyped error %T", err)
			}
		})
	}
}

func TestBadDateWindowParsed(t *testing.T) {
	e := newEnv(t, tmsfake.Config{})
	_, err := e.client.Reattempt(context.Background(), tms.P0, e.awb(0), tms.ReattemptReq{Date: "2026-12-21", Slot: "morning"}, "k")
	var ve *tms.ValidationError
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, "date must be between 2026-12-22 and 2026-12-25", ve.Message)
	from, to, ok := ve.DateWindow()
	require.True(t, ok)
	assert.Equal(t, "2026-12-22", from)
	assert.Equal(t, "2026-12-25", to)
}

func TestKeylessWriteRejectedLocally(t *testing.T) {
	e := newEnv(t, tmsfake.Config{})
	ctx := context.Background()
	awb := e.awb(0)
	errs := []error{}
	_, err := e.client.Reattempt(ctx, tms.P0, awb, goodReattempt("x"), "")
	errs = append(errs, err)
	_, err = e.client.UpdateAddress(ctx, tms.P0, awb, tms.AddressReq{Line1: "a", City: "b", Pincode: "400001"}, " ")
	errs = append(errs, err)
	_, err = e.client.SwitchPrepaid(ctx, tms.P0, awb, "")
	errs = append(errs, err)
	_, err = e.client.ConfirmRTO(ctx, tms.P0, awb, tms.RTOReq{Reason: "x"}, "")
	errs = append(errs, err)
	_, err = e.client.OptOut(ctx, tms.P0, awb, "")
	errs = append(errs, err)
	for _, err := range errs {
		assert.ErrorIs(t, err, tms.ErrMissingIdempotencyKey)
	}
	assert.Zero(t, e.fake.Chaos().Stats().Requests, "nothing reached the TMS")
	assert.Len(t, e.fake.Timeline(awb), 1)
}

func TestLostResponseIsAmbiguousThenCachedSuccess(t *testing.T) {
	for _, mode := range []tmsfake.LostMode{tmsfake.LostHijack, tmsfake.Lost504} {
		t.Run(map[tmsfake.LostMode]string{tmsfake.LostHijack: "hijack", tmsfake.Lost504: "504"}[mode], func(t *testing.T) {
			// Breaker threshold raised: 5 lost responses would otherwise
			// (correctly) open it before the clean retry below.
			e := newEnv(t, tmsfake.Config{Faults: tmsfake.Faults{LostMode: mode}},
				tms.WithBreaker(tms.BreakerSettings{ConsecutiveFailures: 100}))
			awb := e.awb(0)
			kinds := make([]tmsfake.FaultKind, 20)
			for i := range kinds {
				kinds[i] = tmsfake.FaultLost
			}
			e.fake.Chaos().Enqueue(kinds...)

			req := goodReattempt("ndr-agent:intent-7")
			_, err := e.client.Reattempt(context.Background(), tms.P1, awb, req, "key-lost")
			require.Error(t, err)
			var amb *tms.AmbiguousError
			require.ErrorAs(t, err, &amb)
			assert.Equal(t, "key-lost", amb.IdempotencyKey)
			assert.Equal(t, fastPolicy.MaxAttempts, amb.Attempts)
			assert.Equal(t, 1, e.fake.CountEvents(awb, tms.EventReattemptScheduled), "applied once despite every response being lost")

			e.fake.Chaos().ClearScript()
			res, err := e.client.Reattempt(context.Background(), tms.P1, awb, req, "key-lost")
			require.NoError(t, err)
			require.NotNil(t, res.NextAttempt)
			assert.Equal(t, "2026-12-23", res.NextAttempt.Date)
			assert.Equal(t, 1, e.fake.CountEvents(awb, tms.EventReattemptScheduled))
			s, err := e.client.GetShipment(context.Background(), tms.P1, awb)
			require.NoError(t, err)
			_, found := s.FindEvent(tms.EventReattemptScheduled, "ndr-agent:intent-7")
			assert.True(t, found, "note tag visible in timeline for read-back")
		})
	}
}

func TestP0DeadlineNeverExceeded(t *testing.T) {
	cases := map[string]tmsfake.Faults{
		"slow TMS":   {Latency: 5 * time.Second},
		"always 500": {P500: 1, Seed: 3},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, tmsfake.Config{Faults: f}, tms.WithRetryPolicy(tms.DefaultRetryPolicy()))
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			start := time.Now()
			_, err := e.client.Reattempt(ctx, tms.P0, e.awb(0), goodReattempt("x"), "k-deadline")
			elapsed := time.Since(start)
			require.Error(t, err)
			assert.LessOrEqual(t, elapsed, 2*time.Second+150*time.Millisecond)
			assert.ErrorIs(t, err, tms.ErrAmbiguous, "write attempted then cut off: outcome unknown")
		})
	}
}

func TestBreakerOpensAndShortCircuits(t *testing.T) {
	pol := fastPolicy
	pol.MaxAttempts = 1
	e := newEnv(t, tmsfake.Config{Faults: tmsfake.Faults{P500: 1, Seed: 1}}, tms.WithRetryPolicy(pol))
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		_, err := e.client.GetShipment(ctx, tms.P2, e.awb(0))
		require.ErrorIs(t, err, tms.ErrTransient)
	}
	assert.Equal(t, tms.BreakerOpen, e.client.BreakerState())
	for _, lane := range []tms.Lane{tms.P1, tms.P2} {
		before := e.fake.Chaos().Stats().Requests
		_, err := e.client.GetShipment(ctx, lane, e.awb(0))
		assert.ErrorIs(t, err, tms.ErrCircuitOpen)
		assert.Equal(t, before, e.fake.Chaos().Stats().Requests, "short-circuited: nothing sent")
	}
	assert.Equal(t, tms.BreakerOpen, e.client.Stats().Breaker)
}

// A customer waiting for an answer has less time than the breaker stays open:
// background failures must not cost them their turn.
func TestOpenBreakerNeverBlocksALiveTurn(t *testing.T) {
	pol := fastPolicy
	pol.MaxAttempts = 1
	e := newEnv(t, tmsfake.Config{Faults: tmsfake.Faults{P500: 1, Seed: 1}}, tms.WithRetryPolicy(pol))
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		_, _ = e.client.GetShipment(ctx, tms.P2, e.awb(0))
	}
	require.Equal(t, tms.BreakerOpen, e.client.BreakerState())
	e.fake.Chaos().Set(tmsfake.Faults{})

	sh, err := e.client.GetShipment(ctx, tms.P0, e.awb(0))
	require.NoError(t, err)
	assert.Equal(t, e.awb(0), sh.AWB)
	_, err = e.client.GetShipment(ctx, tms.P2, e.awb(0))
	assert.ErrorIs(t, err, tms.ErrCircuitOpen, "background work still waits for the breaker")
}

func TestBreakerHalfOpenRecovers(t *testing.T) {
	pol := fastPolicy
	pol.MaxAttempts = 1
	e := newEnv(t, tmsfake.Config{Faults: tmsfake.Faults{P500: 1, Seed: 1}},
		tms.WithRetryPolicy(pol), tms.WithBreaker(tms.BreakerSettings{ConsecutiveFailures: 2, OpenFor: 50 * time.Millisecond}))
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		_, _ = e.client.GetShipment(ctx, tms.P2, e.awb(0))
	}
	require.Equal(t, tms.BreakerOpen, e.client.BreakerState())
	e.fake.Chaos().Set(tmsfake.Faults{})
	time.Sleep(60 * time.Millisecond)
	_, err := e.client.GetShipment(ctx, tms.P2, e.awb(0))
	require.NoError(t, err)
	assert.Equal(t, tms.BreakerClosed, e.client.BreakerState())
}

func TestValidationErrorsDoNotTripBreaker(t *testing.T) {
	e := newEnv(t, tmsfake.Config{})
	for i := 0; i < 10; i++ {
		_, err := e.client.Reattempt(context.Background(), tms.P0, e.awb(0), tms.ReattemptReq{Date: "2027-01-30", Slot: "morning"}, "k")
		require.ErrorIs(t, err, tms.ErrValidation)
	}
	assert.Equal(t, tms.BreakerClosed, e.client.BreakerState())
}

func TestLanePriorityP0BeforeP2(t *testing.T) {
	f := tmsfake.New(tmsfake.Config{Clock: clock.NewFake(tuesday), RPM: -1, NDRsPerTenant: 10})
	var mu sync.Mutex
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		order = append(order, r.URL.Path)
		mu.Unlock()
		f.ServeHTTP(w, r)
	}))
	defer srv.Close()
	ten := f.NewTenant("lanes")
	awbs := f.AWBs(ten.APIKey)
	// 600 rpm, burst 1: one token per 100ms, so grants are well separated.
	c := tms.New(srv.URL, ten.APIKey, tms.WithRPM(600), tms.WithBurst(1), tms.WithRetryPolicy(fastPolicy))
	defer c.Close()

	c.PauseFor(300 * time.Millisecond) // saturate: nobody gets a token yet
	var wg sync.WaitGroup
	launch := func(lane tms.Lane, awb string, n int) {
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := c.GetShipment(context.Background(), lane, awb)
				assert.NoError(t, err)
			}()
		}
	}
	launch(tms.P2, awbs[2], 3)
	require.Eventually(t, func() bool { return c.Stats().Lanes.Waiting[tms.P2] == 3 }, time.Second, time.Millisecond)
	launch(tms.P1, awbs[1], 2)
	launch(tms.P0, awbs[0], 3)
	require.Eventually(t, func() bool {
		w := c.Stats().Lanes.Waiting
		return w[tms.P0] == 3 && w[tms.P1] == 2
	}, time.Second, time.Millisecond)
	wg.Wait()

	p := func(i int) string { return "/v1/shipments/" + awbs[i] }
	assert.Equal(t, []string{p(0), p(0), p(0), p(1), p(1), p(2), p(2), p(2)}, order)
	assert.Equal(t, [3]uint64{3, 2, 3}, c.Stats().Lanes.Granted)
}

func TestCancelledWaiterLeavesQueue(t *testing.T) {
	e := newEnv(t, tmsfake.Config{})
	e.client.PauseFor(time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := e.client.GetShipment(ctx, tms.P2, e.awb(0))
		done <- err
	}()
	require.Eventually(t, func() bool { return e.client.Stats().Lanes.Waiting[tms.P2] == 1 }, time.Second, time.Millisecond)
	cancel()
	err := <-done
	assert.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, e.client.Stats().Lanes.Waiting[tms.P2])
	assert.Zero(t, e.fake.Chaos().Stats().Requests)
}

func TestPincodeCacheAndLocalInvalid(t *testing.T) {
	e := newEnv(t, tmsfake.Config{})
	ctx := context.Background()
	r, err := e.client.Pincode(ctx, tms.P0, "400021")
	require.NoError(t, err)
	assert.Equal(t, tms.PincodeResult{Pincode: "400021", Valid: true, Serviceable: true}, r)
	r, err = e.client.Pincode(ctx, tms.P0, "999999")
	require.NoError(t, err)
	assert.True(t, r.Valid)
	assert.False(t, r.Serviceable)
	_, _ = e.client.Pincode(ctx, tms.P0, "400021")
	assert.Equal(t, 2, e.calls.count(), "second lookup served from cache")

	r, err = e.client.Pincode(ctx, tms.P0, "40002")
	require.NoError(t, err)
	assert.False(t, r.Valid)
	assert.Equal(t, 2, e.calls.count(), "non-6-digit answered locally")

	e.clock.Advance(25 * time.Hour)
	_, _ = e.client.Pincode(ctx, tms.P0, "400021")
	assert.Equal(t, 3, e.calls.count(), "TTL expired")
	assert.Equal(t, 2, e.client.Stats().PincodeCacheSize)
}

func TestGetNDRByAWB(t *testing.T) {
	e := newEnv(t, tmsfake.Config{})
	ctx := context.Background()
	n, err := e.client.GetNDRByAWB(ctx, tms.P0, e.awb(3))
	require.NoError(t, err)
	assert.Equal(t, e.awb(3), n.AWB)
	assert.Equal(t, tms.NDRStatusOpen, n.Status)
	_, err = e.client.GetNDRByAWB(ctx, tms.P0, "DLVNOPE")
	assert.ErrorIs(t, err, tms.ErrNotFound)
}

func TestObserverNeverSeesKey(t *testing.T) {
	e := newEnv(t, tmsfake.Config{})
	_, _ = e.client.Reattempt(context.Background(), tms.P1, e.awb(0), goodReattempt("x"), "k-obs")
	_, _ = e.client.GetShipment(context.Background(), tms.P1, "DLVNOPE")
	for _, r := range e.calls.all() {
		assert.NotContains(t, r.Path+r.Err+r.IdempotencyKey, e.tenant.APIKey)
	}
}

func TestRegistry(t *testing.T) {
	r := tms.NewRegistry("http://127.0.0.1:1")
	a1, a2, b := r.Get("key-a"), r.Get("key-a"), r.Get("key-b")
	assert.Same(t, a1, a2)
	assert.NotSame(t, a1, b)
	assert.Len(t, r.Stats(), 2)
	assert.Equal(t, tms.KeyFingerprint("key-a"), a1.Fingerprint())
	assert.Len(t, tms.KeyFingerprint("key-a"), 8)
	assert.NotEqual(t, tms.KeyFingerprint("key-a"), tms.KeyFingerprint("key-b"))
	r.Close()
	_, err := a1.GetShipment(context.Background(), tms.P0, "x")
	assert.ErrorIs(t, err, tms.ErrClosed)
}

func TestCreateTenantAndSandboxNDR(t *testing.T) {
	f := tmsfake.New(tmsfake.Config{RPM: -1, NDRsPerTenant: 5, Faults: tmsfake.Faults{P500: 1}})
	srv := httptest.NewServer(f)
	defer srv.Close()
	ten, err := tms.CreateTenant(context.Background(), srv.URL, "probe")
	require.NoError(t, err, "tenant creation is exempt from chaos")
	assert.Equal(t, 5, ten.NDREvents)
	f.Chaos().Set(tmsfake.Faults{})

	c := tms.New(srv.URL, ten.APIKey, tms.WithRPM(60000), tms.WithRetryPolicy(fastPolicy))
	defer c.Close()
	n, err := c.CreateSandboxNDR(context.Background(), tms.P0, tms.SandboxNDRReq{ReasonCode: tms.ReasonAddressIssue, Language: "ta", CustomerName: "Test Customer"})
	require.NoError(t, err)
	assert.Equal(t, tms.ReasonAddressIssue, n.ReasonCode)
	require.NotNil(t, n.Customer.PreferredLanguage)
	assert.Equal(t, "ta", *n.Customer.PreferredLanguage)
	got, err := c.GetNDRByAWB(context.Background(), tms.P0, n.AWB)
	require.NoError(t, err)
	assert.Equal(t, n.NDRID, got.NDRID)

	require.NoError(t, c.RegisterWebhook(context.Background(), tms.P1, "https://example.com/hook"))
	assert.Equal(t, []string{"https://example.com/hook"}, f.Webhooks(ten.APIKey))
}

func TestBackoffFullJitterBounds(t *testing.T) {
	p := tms.DefaultRetryPolicy()
	for attempt := 1; attempt <= 8; attempt++ {
		ceil := 500 * time.Millisecond << (attempt - 1)
		if ceil > 8*time.Second {
			ceil = 8 * time.Second
		}
		for seed := uint64(0); seed < 50; seed++ {
			d := tms.Backoff(p, attempt, seed)
			assert.GreaterOrEqual(t, d, time.Duration(0))
			assert.Less(t, d, ceil)
		}
	}
}

func TestConcurrentCallsRaceFree(t *testing.T) {
	e := newEnv(t, tmsfake.Config{Faults: tmsfake.Faults{P500: 0.2, PLostResponse: 0.1, Seed: 9}})
	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lane := tms.Lane(i % 3)
			if _, err := e.client.GetShipment(context.Background(), lane, e.awb(i%5)); err == nil {
				ok.Add(1)
			}
			_ = e.client.Stats()
		}()
	}
	wg.Wait()
	assert.Positive(t, ok.Load())
}

// Regression: net/http would transparently replay a keyed POST after the
// connection died; the replay's 429 then hid that the write had applied.
func TestLostThen429IsAmbiguousNotRateLimited(t *testing.T) {
	pol := fastPolicy
	pol.MaxAttempts = 1
	e := newEnv(t, tmsfake.Config{Faults: tmsfake.Faults{RetryAfter: time.Millisecond}}, tms.WithRetryPolicy(pol))
	// Warm a keep-alive connection so the lost one is a reused conn.
	_, err := e.client.GetShipment(context.Background(), tms.P1, e.awb(0))
	require.NoError(t, err)
	e.fake.Chaos().Enqueue(tmsfake.FaultLost, tmsfake.Fault429)
	_, err = e.client.Reattempt(context.Background(), tms.P1, e.awb(0), goodReattempt("x"), "k-replay")
	assert.ErrorIs(t, err, tms.ErrAmbiguous)
	assert.Equal(t, 1, e.fake.CountEvents(e.awb(0), tms.EventReattemptScheduled))
	assert.EqualValues(t, 2, e.fake.Chaos().Stats().Requests, "no hidden transport replay")
}

// Ledger mode (no ambiguous re-send): a lost response to a write that DID
// apply comes back as ErrAmbiguous after exactly one attempt, even on a TMS
// that ignores idempotency keys. The default mode would have re-sent and
// duplicated the write there.
func TestAmbiguousWriteModeOneAttemptOnLostResponse(t *testing.T) {
	for _, mode := range []tmsfake.LostMode{tmsfake.LostHijack, tmsfake.Lost504} {
		t.Run(map[tmsfake.LostMode]string{tmsfake.LostHijack: "hijack", tmsfake.Lost504: "504"}[mode], func(t *testing.T) {
			e := newEnv(t, tmsfake.Config{IgnoreIdempotency: true, Faults: tmsfake.Faults{LostMode: mode}})
			awb := e.awb(0)
			e.fake.Chaos().Enqueue(tmsfake.FaultLost)
			ctx := tms.WithAmbiguousWriteRetry(context.Background(), false)
			_, err := e.client.Reattempt(ctx, tms.P1, awb, goodReattempt("ndr-agent:i1"), "k-strict")
			var amb *tms.AmbiguousError
			require.ErrorAs(t, err, &amb)
			assert.Equal(t, 1, amb.Attempts)
			assert.EqualValues(t, 1, e.fake.Chaos().Stats().Requests, "no client-side re-send")
			assert.Equal(t, 1, e.fake.CountEvents(awb, tms.EventReattemptScheduled))
			assert.EqualValues(t, 1, e.client.Stats().Ambiguous)
		})
	}
}

func TestAmbiguousWriteModeClassification(t *testing.T) {
	strict := tms.WithAmbiguousWriteRetry(context.Background(), false)

	t.Run("500 is ambiguous, not re-sent", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{IgnoreIdempotency: true})
		e.fake.Chaos().Enqueue(tmsfake.Fault500)
		_, err := e.client.Reattempt(strict, tms.P1, e.awb(0), goodReattempt("x"), "k-500")
		assert.ErrorIs(t, err, tms.ErrAmbiguous)
		assert.EqualValues(t, 1, e.fake.Chaos().Stats().Requests)
	})
	t.Run("429 is retried", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{IgnoreIdempotency: true, Faults: tmsfake.Faults{RetryAfter: time.Millisecond}})
		e.fake.Chaos().Enqueue(tmsfake.Fault429, tmsfake.Fault429)
		res, err := e.client.Reattempt(strict, tms.P1, e.awb(0), goodReattempt("x"), "k-429")
		require.NoError(t, err)
		assert.Equal(t, tms.StatusReattemptScheduled, res.Status)
		assert.EqualValues(t, 3, e.fake.Chaos().Stats().Requests)
		assert.Equal(t, 1, e.fake.CountEvents(e.awb(0), tms.EventReattemptScheduled))
	})
	t.Run("connection refused is retried and not ambiguous", func(t *testing.T) {
		dead := httptest.NewServer(http.NotFoundHandler())
		url := dead.URL
		dead.Close()
		var n atomic.Int32
		c := tms.New(url, "k", tms.WithRetryPolicy(fastPolicy), tms.WithRPM(60000), tms.WithBurst(100),
			tms.WithBreaker(tms.BreakerSettings{ConsecutiveFailures: 100}),
			tms.WithObserver(tms.ObserverFunc(func(tms.CallRecord) { n.Add(1) })))
		defer c.Close()
		_, err := c.Reattempt(strict, tms.P1, "AWB", goodReattempt("x"), "k-dial")
		require.Error(t, err)
		assert.NotErrorIs(t, err, tms.ErrAmbiguous, "never sent: provably not applied")
		assert.ErrorIs(t, err, tms.ErrTransient)
		assert.EqualValues(t, fastPolicy.MaxAttempts, n.Load())
	})
	t.Run("default mode re-sends and duplicates on a key-ignoring TMS", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{IgnoreIdempotency: true})
		e.fake.Chaos().Enqueue(tmsfake.FaultLost)
		_, err := e.client.Reattempt(context.Background(), tms.P1, e.awb(0), goodReattempt("x"), "k-default")
		require.NoError(t, err)
		assert.Equal(t, 2, e.fake.CountEvents(e.awb(0), tms.EventReattemptScheduled), "the hazard ledger mode avoids")
	})
	t.Run("client option RetryAmbiguousWrites(false)", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{IgnoreIdempotency: true}, tms.RetryAmbiguousWrites(false))
		e.fake.Chaos().Enqueue(tmsfake.FaultLost)
		_, err := e.client.Reattempt(context.Background(), tms.P1, e.awb(0), goodReattempt("x"), "k-opt")
		assert.ErrorIs(t, err, tms.ErrAmbiguous)
		assert.Equal(t, 1, e.fake.CountEvents(e.awb(0), tms.EventReattemptScheduled))
		// Per-call override back to retrying.
		e.fake.Chaos().Enqueue(tmsfake.Fault500)
		_, err = e.client.Reattempt(tms.WithAmbiguousWriteRetry(context.Background(), true), tms.P1, e.awb(1), goodReattempt("x"), "k-opt2")
		require.NoError(t, err)
	})
	t.Run("reads still retry 5xx", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		e.fake.Chaos().Enqueue(tmsfake.Fault500)
		_, err := e.client.GetShipment(strict, tms.P1, e.awb(0))
		require.NoError(t, err)
	})
}

func TestCallRecordKeyFPAndTenant(t *testing.T) {
	e := newEnv(t, tmsfake.Config{}, tms.WithTenantID("tenant-1"))
	_, err := e.client.GetShipment(context.Background(), tms.P1, e.awb(0))
	require.NoError(t, err)
	recs := e.calls.all()
	require.NotEmpty(t, recs)
	for _, r := range recs {
		assert.Equal(t, tms.KeyFingerprint(e.tenant.APIKey), r.KeyFP)
		assert.Len(t, r.KeyFP, 8)
		assert.NotContains(t, r.KeyFP, e.tenant.APIKey)
		assert.Equal(t, "tenant-1", r.TenantID)
	}

	// One Registry-wide observer attributes calls per key.
	log := &callLog{}
	reg := tms.NewRegistry(e.srv.URL, tms.WithObserver(log), tms.WithRetryPolicy(fastPolicy), tms.WithRPM(60000))
	defer reg.Close()
	other := e.fake.NewTenant("other")
	_, err = reg.GetForTenant(e.tenant.APIKey, "tA").GetShipment(context.Background(), tms.P1, e.awb(0))
	require.NoError(t, err)
	_, err = reg.Get(other.APIKey).GetShipment(context.Background(), tms.P1, e.fake.AWBs(other.APIKey)[0])
	require.NoError(t, err)
	recs = log.all()
	require.Len(t, recs, 2)
	assert.Equal(t, tms.KeyFingerprint(e.tenant.APIKey), recs[0].KeyFP)
	assert.Equal(t, "tA", recs[0].TenantID)
	assert.Equal(t, tms.KeyFingerprint(other.APIKey), recs[1].KeyFP)
	assert.Empty(t, recs[1].TenantID)
}
