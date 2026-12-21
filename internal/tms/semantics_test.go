package tms_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// rawPost sends a write without going through tms.Client (which refuses
// keyless writes), to reproduce the sandbox's behaviour.
func rawPost(t *testing.T, e *env, path, key string, body any) (int, []byte) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+e.tenant.APIKey)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes()
}

func TestFakeSemantics(t *testing.T) {
	ctx := context.Background()

	t.Run("same key different body returns stale cached body", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		awb := e.awb(0)
		r1, err := e.client.Reattempt(ctx, tms.P1, awb, tms.ReattemptReq{Date: "2026-12-23", Slot: "morning", Note: "a"}, "k1")
		require.NoError(t, err)
		r2, err := e.client.Reattempt(ctx, tms.P1, awb, tms.ReattemptReq{Date: "2026-12-24", Slot: "evening", Note: "b"}, "k1")
		require.NoError(t, err)
		assert.Equal(t, r1, r2)
		assert.Equal(t, "morning", r2.NextAttempt.Slot, "old slot, silently")
		assert.Equal(t, 1, e.fake.CountEvents(awb, tms.EventReattemptScheduled))
	})

	t.Run("same key on another AWB returns the first AWB's body", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		r1, err := e.client.Reattempt(ctx, tms.P1, e.awb(0), goodReattempt("a"), "shared")
		require.NoError(t, err)
		r2, err := e.client.Reattempt(ctx, tms.P1, e.awb(1), goodReattempt("b"), "shared")
		require.NoError(t, err)
		assert.Equal(t, e.awb(0), r2.AWB, "cache is per (key, Idempotency-Key), not per path")
		assert.Equal(t, r1, r2)
		assert.Zero(t, e.fake.CountEvents(e.awb(1), tms.EventReattemptScheduled))
	})

	t.Run("keyless duplicate writes twice", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		awb := e.awb(0)
		for i := 0; i < 2; i++ {
			st, _ := rawPost(t, e, "/v1/shipments/"+awb+"/reattempt", "", goodReattempt("dup"))
			require.Equal(t, 200, st)
		}
		assert.Equal(t, 2, e.fake.CountEvents(awb, tms.EventReattemptScheduled))
	})

	t.Run("reattempt after RTO is accepted", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		awb := e.awb(0)
		r, err := e.client.ConfirmRTO(ctx, tms.P1, awb, tms.RTOReq{Reason: "ndr-agent:rto"}, "k-rto")
		require.NoError(t, err)
		assert.Equal(t, tms.StatusRTOConfirmed, r.Status)
		r, err = e.client.Reattempt(ctx, tms.P1, awb, goodReattempt("after"), "k-ra")
		require.NoError(t, err)
		assert.Equal(t, tms.StatusReattemptScheduled, r.Status)
	})

	t.Run("write after opt-out is 409", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		awb := e.awb(0)
		r, err := e.client.OptOut(ctx, tms.P1, awb, "k-oo")
		require.NoError(t, err)
		assert.True(t, r.OptedOut)
		_, err = e.client.SwitchPrepaid(ctx, tms.P1, awb, "k-pp")
		assert.ErrorIs(t, err, tms.ErrOptedOut)
		_, err = e.client.OptOut(ctx, tms.P1, awb, "k-oo2")
		assert.ErrorIs(t, err, tms.ErrOptedOut)
		// Replaying the opt-out's own key still returns the cached success.
		_, err = e.client.OptOut(ctx, tms.P1, awb, "k-oo")
		assert.NoError(t, err)
	})

	t.Run("NDR closes only on reattempt or RTO", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		landmark := "Near temple"
		_, err := e.client.UpdateAddress(ctx, tms.P1, e.awb(0), tms.AddressReq{Line1: "12 MG Road", Landmark: &landmark, City: "Mumbai", Pincode: "400021"}, "a")
		require.NoError(t, err)
		_, err = e.client.SwitchPrepaid(ctx, tms.P1, e.awb(1), "b")
		require.NoError(t, err)
		_, err = e.client.Reattempt(ctx, tms.P1, e.awb(2), goodReattempt("c"), "c")
		require.NoError(t, err)
		_, err = e.client.ConfirmRTO(ctx, tms.P1, e.awb(3), tms.RTOReq{Reason: "d"}, "d")
		require.NoError(t, err)
		for i, want := range []string{"open", "open", "closed", "closed"} {
			n, err := e.client.GetNDRByAWB(ctx, tms.P1, e.awb(i))
			require.NoError(t, err)
			assert.Equal(t, want, n.Status, e.awb(i))
		}
		page, err := e.client.ListNDR(ctx, tms.P2, "closed", 1, 50)
		require.NoError(t, err)
		assert.Equal(t, 2, page.Total)
		assert.Empty(t, page.Data[0].Status, "list items carry no status")
	})

	t.Run("prepaid returns link and timeline event", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		awb := e.awb(0)
		r, err := e.client.SwitchPrepaid(ctx, tms.P1, awb, "k")
		require.NoError(t, err)
		assert.Equal(t, tms.PaymentPrepaidPending, r.PaymentMode)
		require.NotNil(t, r.PaymentLink)
		assert.Equal(t, "https://pay.dellivery.example/"+awb, *r.PaymentLink)
		assert.Equal(t, 1, e.fake.CountEvents(awb, tms.EventPaymentLinkSent))
	})

	t.Run("address without landmark accepted", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		r, err := e.client.UpdateAddress(ctx, tms.P1, e.awb(0), tms.AddressReq{Line1: "1 Road", City: "Pune", Pincode: "411001"}, "k")
		require.NoError(t, err)
		assert.Nil(t, r.Address.Landmark)
		assert.Equal(t, "411001", r.Address.Pincode)
	})

	t.Run("Sunday rejected inside window", func(t *testing.T) {
		friday := time.Date(2026, 12, 25, 9, 0, 0, 0, clock.IST)
		e := newEnv(t, tmsfake.Config{Clock: clock.NewFake(friday)})
		_, err := e.client.Reattempt(ctx, tms.P1, e.awb(0), tms.ReattemptReq{Date: "2026-12-27", Slot: "morning"}, "sun")
		var ve *tms.ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, tms.CodeBadDate, ve.Code)
		_, err = e.client.Reattempt(ctx, tms.P1, e.awb(0), tms.ReattemptReq{Date: "2026-12-28", Slot: "morning"}, "mon")
		assert.NoError(t, err, "today+3 accepted")
	})

	t.Run("reattempt note appears in timeline detail", func(t *testing.T) {
		e := newEnv(t, tmsfake.Config{})
		_, err := e.client.Reattempt(ctx, tms.P1, e.awb(0), goodReattempt("ndr-agent:abc"), "k")
		require.NoError(t, err)
		tl := e.fake.Timeline(e.awb(0))
		assert.Equal(t, "2026-12-23 morning: ndr-agent:abc", tl[len(tl)-1].Detail)
	})

	t.Run("fake rate limit answers 429 with Retry-After", func(t *testing.T) {
		f := tmsfake.New(tmsfake.Config{RPM: 3, NDRsPerTenant: 2})
		srv := httptest.NewServer(f)
		defer srv.Close()
		ten := f.NewTenant("rl")
		var last *http.Response
		for i := 0; i < 4; i++ {
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/pincodes/400001", nil)
			req.Header.Set("Authorization", "Bearer "+ten.APIKey)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			resp.Body.Close()
			last = resp
		}
		assert.Equal(t, 429, last.StatusCode)
		assert.NotEmpty(t, last.Header.Get("Retry-After"))
	})
}

// Property: whatever the fault schedule, retrying a reattempt with the same
// key never produces more than one REATTEMPT_SCHEDULED; a non-ambiguous
// failure means nothing was applied; and a clean retry with the same key
// converges to exactly one.
func TestPropertyNoDuplicateReattempts(t *testing.T) {
	f := tmsfake.New(tmsfake.Config{Clock: clock.NewFake(tuesday), RPM: -1, NDRsPerTenant: 3})
	srv := httptest.NewServer(f)
	defer srv.Close()
	kinds := []tmsfake.FaultKind{tmsfake.FaultNone, tmsfake.Fault500, tmsfake.FaultLost, tmsfake.Fault429}

	rapid.Check(t, func(rt *rapid.T) {
		ten := f.NewTenant("prop")
		awb := f.AWBs(ten.APIKey)[rapid.IntRange(0, 2).Draw(rt, "awb")]
		schedule := rapid.SliceOfN(rapid.SampledFrom(kinds), 0, 15).Draw(rt, "schedule")
		lostMode := rapid.SampledFrom([]tmsfake.LostMode{tmsfake.LostHijack, tmsfake.Lost504}).Draw(rt, "lostMode")
		maxAttempts := rapid.IntRange(1, 6).Draw(rt, "maxAttempts")
		calls := rapid.IntRange(1, 3).Draw(rt, "calls")
		f.Chaos().ClearScript()
		f.Chaos().Set(tmsfake.Faults{LostMode: lostMode, RetryAfter: time.Millisecond})
		f.Chaos().Enqueue(schedule...)

		c := tms.New(srv.URL, ten.APIKey, tms.WithRPM(600000), tms.WithBurst(1000),
			tms.WithRetryPolicy(tms.RetryPolicy{Base: time.Millisecond, Cap: 2 * time.Millisecond, MaxAttempts: maxAttempts, PerAttemptTimeout: time.Second}),
			tms.WithBreaker(tms.BreakerSettings{ConsecutiveFailures: 1000}))
		defer c.Close()
		req := tms.ReattemptReq{Date: "2026-12-24", Slot: tms.SlotEvening, Note: "ndr-agent:prop"}
		key := "ndr-prop-" + ten.TenantID

		for i := 0; i < calls; i++ {
			before := f.CountEvents(awb, tms.EventReattemptScheduled)
			_, err := c.Reattempt(context.Background(), tms.P1, awb, req, key)
			after := f.CountEvents(awb, tms.EventReattemptScheduled)
			if after > 1 {
				rt.Fatalf("duplicate write: %d REATTEMPT_SCHEDULED", after)
			}
			switch {
			case err == nil:
				if after != 1 {
					rt.Fatalf("success but %d events", after)
				}
			case errors.Is(err, tms.ErrAmbiguous):
				var amb *tms.AmbiguousError
				if !errors.As(err, &amb) || amb.IdempotencyKey != key {
					rt.Fatalf("ambiguous error lost the key: %v", err)
				}
			default:
				if !errors.Is(err, tms.ErrRateLimited) && !errors.Is(err, tms.ErrTransient) {
					rt.Fatalf("unexpected error class: %v", err)
				}
				if after != before {
					rt.Fatalf("non-ambiguous failure but the write applied: %v", err)
				}
			}
		}

		f.Chaos().ClearScript()
		_, err := c.Reattempt(context.Background(), tms.P1, awb, req, key)
		if err != nil {
			rt.Fatalf("clean retry failed: %v", err)
		}
		if n := f.CountEvents(awb, tms.EventReattemptScheduled); n != 1 {
			rt.Fatalf("after clean retry: %d events, want exactly 1", n)
		}
	})
}

func TestChaosProxy(t *testing.T) {
	upstream := tmsfake.New(tmsfake.Config{Clock: clock.NewFake(tuesday), RPM: -1, NDRsPerTenant: 3})
	up := httptest.NewServer(upstream)
	defer up.Close()
	ten := upstream.NewTenant("proxy")
	awb := upstream.AWBs(ten.APIKey)[0]

	chaos := tmsfake.NewChaos(tmsfake.Faults{})
	proxy, err := tmsfake.NewChaosProxy(up.URL, chaos)
	require.NoError(t, err)
	ps := httptest.NewServer(proxy)
	defer ps.Close()

	pol := fastPolicy
	pol.MaxAttempts = 2
	c := tms.New(ps.URL, ten.APIKey, tms.WithRPM(60000), tms.WithBurst(100), tms.WithRetryPolicy(pol))
	defer c.Close()

	s, err := c.GetShipment(context.Background(), tms.P0, awb)
	require.NoError(t, err, "pass-through")
	assert.Equal(t, awb, s.AWB)

	chaos.Enqueue(tmsfake.FaultLost, tmsfake.FaultLost)
	_, err = c.Reattempt(context.Background(), tms.P1, awb, goodReattempt("via-proxy"), "k-proxy")
	assert.ErrorIs(t, err, tms.ErrAmbiguous)
	assert.Equal(t, 1, upstream.CountEvents(awb, tms.EventReattemptScheduled), "applied upstream, response dropped")
	_, err = c.Reattempt(context.Background(), tms.P1, awb, goodReattempt("via-proxy"), "k-proxy")
	require.NoError(t, err)
	assert.Equal(t, 1, upstream.CountEvents(awb, tms.EventReattemptScheduled))

	chaos.Set(tmsfake.Faults{P500: 1})
	_, err = c.GetShipment(context.Background(), tms.P0, awb)
	assert.ErrorIs(t, err, tms.ErrTransient)
	assert.EqualValues(t, 2, chaos.Stats().Injected500)
}
