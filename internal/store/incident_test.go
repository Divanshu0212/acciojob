package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func TestRecentBookings(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 22, 4, 30, 0, 0, time.UTC)
	ten, _, err := store.InsertTenantIfAbsent(ctx, pool, "fp-incident", []byte{1}, "", now)
	require.NoError(t, err)
	n := 0
	// booked opens a conversation in which action was confirmed ago before now.
	booked := func(action string, ago time.Duration) string {
		n++
		awb := fmt.Sprintf("DLVI%d", n)
		ev, err := store.UpsertNDR(ctx, pool, ten.ID, tms.NDR{NDRID: awb, AWB: awb, Brand: "Plum", ReasonCode: tms.ReasonAddressIssue}, "eval", now)
		require.NoError(t, err)
		c, err := store.InsertConversation(ctx, pool, store.NewConversation{TenantID: ten.ID, NDREventID: ev.ID, AWB: awb, Brand: "Plum",
			ReasonCode: tms.ReasonAddressIssue, Channel: "eval", Language: "en", Script: "latin", State: store.StateOpened, Expected: "none", Now: now})
		require.NoError(t, err)
		_, err = store.Append(ctx, pool, store.Event{ConversationID: &c.ID, AWB: awb, At: now.Add(-ago), Actor: "customer",
			Type: "outcome.confirmed", Payload: map[string]any{"action": action}})
		require.NoError(t, err)
		return c.ID
	}
	self := booked("reattempt", 0)
	third := booked("reattempt", 3*time.Hour)
	second := booked("rto", 2*time.Hour)
	booked("address_update", time.Hour)
	booked("reattempt", 8*24*time.Hour)
	// A second confirmation in the same conversation does not count it twice.
	_, err = store.Append(ctx, pool, store.Event{ConversationID: &third, AWB: "DLVI2", At: now.Add(-4 * time.Hour), Actor: "customer",
		Type: "outcome.confirmed", Payload: map[string]any{"action": "reattempt"}})
	require.NoError(t, err)

	from, actions := now.Add(-7*24*time.Hour), []string{"reattempt", "rto"}
	ids, more, err := store.RecentBookings(ctx, pool, from, now, actions, self, 100)
	require.NoError(t, err)
	assert.False(t, more)
	assert.Equal(t, []string{second, third}, ids, "newest first, this window, these actions, not itself")

	ids, more, err = store.RecentBookings(ctx, pool, from, now, actions, self, 3)
	require.NoError(t, err)
	assert.True(t, more, "the bound cuts the oldest and says so")
	assert.Equal(t, []string{second}, ids)

	recs, err := store.IncidentRecords(ctx, pool, []string{third, "00000000-0000-0000-0000-000000000000", second})
	require.NoError(t, err)
	require.Len(t, recs, 2)
	assert.Equal(t, []string{third, second}, []string{recs[0].Conv.ID, recs[1].Conv.ID})
	require.Len(t, recs[0].Events, 2)
	assert.True(t, recs[0].Events[0].At.Before(recs[0].Events[1].At), "oldest first")
}
