package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func TestIngestCursorRoundTrip(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()
	c := store.IngestCursor{DB: pool}
	last, err := c.Load(ctx, "fp1", "open")
	require.NoError(t, err)
	assert.Zero(t, last)
	require.NoError(t, c.Save(ctx, "fp1", "open", 7))
	require.NoError(t, c.Save(ctx, "fp1", "closed", 2))
	require.NoError(t, c.Save(ctx, "fp1", "open", 9))
	last, err = c.Load(ctx, "fp1", "open")
	require.NoError(t, err)
	assert.Equal(t, 9, last)
	last, _ = c.Load(ctx, "fp1", "closed")
	assert.Equal(t, 2, last)
	last, _ = c.Load(ctx, "fp2", "open")
	assert.Zero(t, last)
}

func TestPriorityQueue(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 4, 30, 0, 0, time.UTC)
	ten, _, err := store.InsertTenantIfAbsent(ctx, pool, "fpq00001", []byte{1}, "", now)
	require.NoError(t, err)

	mk := func(id string, prio float64, contactable time.Time) store.NDREvent {
		ev, err := store.UpsertNDR(ctx, pool, ten.ID, tms.NDR{NDRID: id, AWB: "AWB" + id, Brand: "b", ReasonCode: "COD_NOT_READY",
			AttemptNo: 1, CODAmount: 500, Customer: tms.Customer{Name: "N", Phone: "9000000001"}}, "poll", now)
		require.NoError(t, err)
		require.NoError(t, store.SetNDRScores(ctx, pool, ev.ID, store.NDRScores{Priority: prio, Ghost: 0.5,
			GhostSignals: []string{"night_attempt"}, ContactableAt: contactable}))
		return ev
	}
	low := mk("1", 100, now)
	high := mk("2", 900, now)
	later := mk("3", 999, now.Add(3*time.Hour)) // waits for the window
	mid := mk("4", 500, now)

	// contactable_at is kept from the first ingest.
	require.NoError(t, store.SetNDRScores(ctx, pool, later.ID, store.NDRScores{Priority: 999, ContactableAt: now}))
	got, err := store.GetQueuedNDR(ctx, pool, later.ID)
	require.NoError(t, err)
	assert.True(t, got.ContactableAt.Equal(now.Add(3*time.Hour)))
	assert.Equal(t, "9000000001", got.Phone)

	s, err := store.ListStartable(ctx, pool, ten.ID, now, 10)
	require.NoError(t, err)
	require.Len(t, s, 3)
	assert.Equal(t, []string{high.ID, mid.ID, low.ID}, []string{s[0].ID, s[1].ID, s[2].ID})
	assert.Equal(t, []string{"night_attempt"}, s[0].GhostSignals)

	all, err := store.ListQueue(ctx, pool, ten.ID, false, 10)
	require.NoError(t, err)
	require.Len(t, all, 4)
	assert.Equal(t, later.ID, all[0].ID)

	// Skipped, started (has a conversation) and closed NDRs leave the startable set.
	require.NoError(t, store.MarkNDRSkipped(ctx, pool, mid.ID, store.SkipOptedOut, "", now))
	_, err = store.InsertConversation(ctx, pool, store.NewConversation{TenantID: ten.ID, NDREventID: high.ID, AWB: high.AWB,
		Brand: "b", ReasonCode: "COD_NOT_READY", Channel: "webchat", Language: "en", Script: "latin", Now: now})
	require.NoError(t, err)
	has, err := store.HasConversation(ctx, pool, high.ID)
	require.NoError(t, err)
	assert.True(t, has)
	s, err = store.ListStartable(ctx, pool, ten.ID, now, 10)
	require.NoError(t, err)
	require.Len(t, s, 1)
	assert.Equal(t, low.ID, s[0].ID)
	require.NoError(t, store.MarkNDRSkipped(ctx, pool, low.ID, store.SkipClosedInTMS, "closed", now))
	s, _ = store.ListStartable(ctx, pool, ten.ID, now.Add(4*time.Hour), 10)
	require.Len(t, s, 1)
	assert.Equal(t, later.ID, s[0].ID)

	n, err := store.NoteStartFailure(ctx, pool, later.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	st, err := store.GetQueueStats(ctx, pool, ten.ID, now)
	require.NoError(t, err)
	assert.Equal(t, store.QueueStats{Queued: 1, Contactable: 0, Skipped: 2, RupeesQueue: 500}, st)

	ex, err := store.ExistingNDRIDs(ctx, pool, ten.ID, []string{"1", "2", "nope"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"1": true, "2": true}, ex)
}
