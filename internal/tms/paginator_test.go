package tms_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

func TestSweepWalksAllPages(t *testing.T) {
	e := newEnv(t, tmsfake.Config{NDRsPerTenant: 120})
	cur := &tms.MemoryCursor{}
	var pages []int
	res, err := e.client.Sweep(context.Background(), tms.P2, tms.SweepOptions{Cursor: cur,
		OnPage: func(_ context.Context, p int, _ []tms.NDR) error { pages = append(pages, p); return nil }})
	require.NoError(t, err)
	assert.True(t, res.Done)
	assert.Len(t, res.NDRs, 120)
	assert.Equal(t, 3, res.Pages)
	assert.Equal(t, []int{1, 2, 3}, pages)
	last, _ := cur.Load(context.Background(), e.client.Fingerprint(), "open")
	assert.Zero(t, last, "cursor reset after a full sweep")
	for _, r := range e.calls.all() {
		assert.Equal(t, tms.P2, r.Lane)
		assert.Contains(t, r.Path, "per_page=50")
	}
}

func TestSweepResumesFromCursorAfterFailure(t *testing.T) {
	pol := fastPolicy
	pol.MaxAttempts = 2
	e := newEnv(t, tmsfake.Config{NDRsPerTenant: 120}, tms.WithRetryPolicy(pol))
	ctx := context.Background()
	cur := &tms.MemoryCursor{}
	e.fake.Chaos().Enqueue(tmsfake.FaultNone, tmsfake.Fault500, tmsfake.Fault500)

	res, err := e.client.Sweep(ctx, tms.P2, tms.SweepOptions{Cursor: cur})
	require.ErrorIs(t, err, tms.ErrTransient)
	assert.False(t, res.Done)
	assert.Len(t, res.NDRs, 50, "returns what it has")
	assert.Equal(t, 1, res.LastPage)
	last, _ := cur.Load(ctx, e.client.Fingerprint(), "open")
	assert.Equal(t, 1, last)

	res2, err := e.client.Sweep(ctx, tms.P2, tms.SweepOptions{Cursor: cur})
	require.NoError(t, err)
	assert.True(t, res2.Done)
	assert.Equal(t, 2, res2.Pages, "started at page 2")
	seen := map[string]bool{}
	for _, n := range append(res.NDRs, res2.NDRs...) {
		seen[n.NDRID] = true
	}
	assert.Len(t, seen, 120)
}

func TestSweepOnPageErrorDoesNotAdvanceCursor(t *testing.T) {
	e := newEnv(t, tmsfake.Config{NDRsPerTenant: 120})
	cur := &tms.MemoryCursor{}
	boom := errors.New("db down")
	_, err := e.client.Sweep(context.Background(), tms.P2, tms.SweepOptions{Cursor: cur,
		OnPage: func(_ context.Context, p int, _ []tms.NDR) error {
			if p == 2 {
				return boom
			}
			return nil
		}})
	require.ErrorIs(t, err, boom)
	last, _ := cur.Load(context.Background(), e.client.Fingerprint(), "open")
	assert.Equal(t, 1, last)
}

func TestSweepDedupesShiftedRows(t *testing.T) {
	// The open feed shrinks as NDRs close, so a row can reappear on the
	// next page. Serve overlapping pages: [a b] [b c] [c d].
	pages := map[int][]string{1: {"a", "b"}, 2: {"b", "c"}, 3: {"c", "d"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := strconv.Atoi(r.URL.Query().Get("page"))
		out := tms.NDRPage{Page: p, PerPage: 2, Total: 4}
		for _, id := range pages[p] {
			out.Data = append(out.Data, tms.NDR{NDRID: id, AWB: "AWB-" + id})
		}
		if p < 3 {
			n := p + 1
			out.NextPage = &n
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	c := tms.New(srv.URL, "k", tms.WithRPM(60000), tms.WithBurst(100))
	defer c.Close()
	res, err := c.Sweep(context.Background(), tms.P2, tms.SweepOptions{PerPage: 2})
	require.NoError(t, err)
	var ids []string
	for _, n := range res.NDRs {
		ids = append(ids, n.NDRID)
	}
	assert.Equal(t, []string{"a", "b", "c", "d"}, ids)
}

func TestSweepMaxPages(t *testing.T) {
	e := newEnv(t, tmsfake.Config{NDRsPerTenant: 120})
	cur := &tms.MemoryCursor{}
	res, err := e.client.Sweep(context.Background(), tms.P2, tms.SweepOptions{Cursor: cur, MaxPages: 1})
	require.NoError(t, err)
	assert.False(t, res.Done)
	assert.Len(t, res.NDRs, 50)
	res, err = e.client.Sweep(context.Background(), tms.P2, tms.SweepOptions{Cursor: cur})
	require.NoError(t, err)
	assert.True(t, res.Done)
	assert.Len(t, res.NDRs, 70)
}
