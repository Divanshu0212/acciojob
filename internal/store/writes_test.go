package store_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func seedConversation(t *testing.T, pool *pgxpool.Pool, awb string) (tenantID, convID string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO tenants (key_fp, key_enc) VALUES ('fp-'||$1, '\x00') RETURNING id`, awb).Scan(&tenantID))
	var ndrID string
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO ndr_events (tenant_id, ndr_id, awb, brand, reason_code, source)
		VALUES ($1, 'N-'||$2, $2, 'B', 'ADDRESS_ISSUE', 'eval') RETURNING id`, tenantID, awb).Scan(&ndrID))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO conversations (tenant_id, ndr_event_id, awb, brand, reason_code)
		VALUES ($1, $2, $3, 'B', 'ADDRESS_ISSUE') RETURNING id`, tenantID, ndrID, awb).Scan(&convID))
	return tenantID, convID
}

func TestTMSWritesCRUD(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()
	tenantID, convID := seedConversation(t, pool, "AWB1")
	now := time.Date(2026, 12, 22, 4, 30, 0, 0, time.UTC)

	nw := store.NewTMSWrite{ConversationID: convID, TenantID: tenantID, TenantFP: "fp", AWB: "AWB1", NDRID: "N1",
		IdempotencyKey: "ndr-k1", Action: "reattempt", PayloadJSON: json.RawMessage(`{"date":"2026-12-23","slot":"morning"}`),
		NoteTag: "ndr-agent:k1", CourierNote: "Morning slot.", Now: now}
	w, created, err := store.InsertWriteIfAbsent(ctx, pool, nw)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "Morning slot.", w.CourierNote)
	assert.Equal(t, store.WriteStatusPending, w.Status)
	assert.Equal(t, "agent", w.CreatedBy)
	assert.Equal(t, "N1", w.NDRID)
	assert.Nil(t, w.ResponseJSON)
	assert.Nil(t, w.BaselineJSON)

	again, created, err := store.InsertWriteIfAbsent(ctx, pool, nw)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, w.ID, again.ID)

	st, le := store.WriteStatusAmbiguous, "boom"
	yes := true
	w2, err := store.UpdateWrite(ctx, pool, w.ID, store.WriteUpdate{Status: &st, AttemptsDelta: 1, LastError: &le, AmbiguousSeen: &yes, Now: now.Add(time.Second)})
	require.NoError(t, err)
	assert.Equal(t, 1, w2.Attempts)
	assert.Equal(t, "boom", w2.LastError)
	assert.True(t, w2.AmbiguousSeen)

	// Claim / lease.
	c1, ok, err := store.ClaimWrite(ctx, pool, w.ID, "tok1", now.Add(time.Minute), now)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "tok1", c1.ClaimToken)
	_, ok, err = store.ClaimWrite(ctx, pool, w.ID, "tok2", now.Add(time.Minute), now.Add(time.Second))
	require.NoError(t, err)
	assert.False(t, ok, "live lease")
	pending, err := store.ListPendingWrites(ctx, pool, now.Add(time.Hour), now, 10)
	require.NoError(t, err)
	assert.Empty(t, pending, "leased rows are not listed")
	_, ok, err = store.ClaimWrite(ctx, pool, w.ID, "tok2", now.Add(3*time.Minute), now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.True(t, ok, "expired lease can be taken over")
	require.NoError(t, store.ReleaseWrite(ctx, pool, w.ID, "tok1"), "stale token is a no-op")
	got, err := store.GetWrite(ctx, pool, w.ID)
	require.NoError(t, err)
	assert.Equal(t, "tok2", got.ClaimToken)
	require.NoError(t, store.ReleaseWrite(ctx, pool, w.ID, "tok2"))

	pending, err = store.ListPendingWrites(ctx, pool, now.Add(time.Hour), now, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	pending, err = store.ListPendingWrites(ctx, pool, now, now, 10)
	require.NoError(t, err)
	assert.Empty(t, pending, "too recent")

	done, empty := store.WriteStatusSucceeded, ""
	w3, err := store.UpdateWrite(ctx, pool, w.ID, store.WriteUpdate{Status: &done, LastError: &empty, Response: json.RawMessage(`{"awb":"AWB1"}`)})
	require.NoError(t, err)
	assert.Empty(t, w3.LastError)
	assert.JSONEq(t, `{"awb":"AWB1"}`, string(w3.ResponseJSON))
	_, ok, err = store.ClaimWrite(ctx, pool, w.ID, "tok3", now.Add(time.Hour), now.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, ok, "final rows cannot be claimed")
	assert.True(t, store.WriteStatusFinal(w3.Status))

	byKey, err := store.GetWriteByKey(ctx, pool, "ndr-k1")
	require.NoError(t, err)
	assert.Equal(t, w.ID, byKey.ID)
	_, err = store.GetWriteByKey(ctx, pool, "nope")
	assert.ErrorIs(t, err, store.ErrNotFound)

	byAWB, err := store.ListWritesByAWB(ctx, pool, tenantID, "AWB1")
	require.NoError(t, err)
	assert.Len(t, byAWB, 1)
	byConv, err := store.ListWritesByConversation(ctx, pool, convID)
	require.NoError(t, err)
	assert.Len(t, byConv, 1)

	long := strings.Repeat("é", 1000) // 2000 bytes: truncated on a rune boundary
	w4, err := store.UpdateWrite(ctx, pool, w.ID, store.WriteUpdate{LastError: &long})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(w4.LastError), 1000)
	assert.True(t, utf8.ValidString(w4.LastError))
}

func TestTimelineAppendAndList(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()
	_, convID := seedConversation(t, pool, "AWB2")
	at := time.Date(2026, 12, 22, 5, 0, 0, 0, time.UTC)

	_, err := store.Append(ctx, pool, store.Event{AWB: "AWB2", Type: "ndr.received", At: at})
	require.NoError(t, err)
	id2, err := store.Append(ctx, pool, store.Event{ConversationID: &convID, AWB: "AWB2", Actor: store.ActorAgent,
		Type: "tms.write.intent", Payload: map[string]any{"slot": "morning"}, CorrelationID: "ndr-x", At: at.Add(time.Second)})
	require.NoError(t, err)
	id3, err := store.Append(ctx, pool, store.Event{ConversationID: &convID, AWB: "AWB2", Actor: store.ActorAgent,
		Type: "tms.write.attempt", CorrelationID: "ndr-x", At: at.Add(time.Second)}) // same instant: id breaks the tie
	require.NoError(t, err)
	_, err = store.Append(ctx, pool, store.Event{AWB: "AWB2", Actor: "bogus", Type: "x"})
	assert.Error(t, err, "actor CHECK")

	evs, err := store.ListByConversation(ctx, pool, convID, 0)
	require.NoError(t, err)
	require.Len(t, evs, 2)
	assert.Equal(t, []int64{id2, id3}, []int64{evs[0].ID, evs[1].ID})
	assert.JSONEq(t, `{"slot":"morning"}`, string(evs[0].Payload))
	assert.JSONEq(t, `{}`, string(evs[1].Payload))
	assert.Equal(t, "ndr-x", evs[0].CorrelationID)

	all, err := store.ListByAWB(ctx, pool, "AWB2", 0)
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, "ndr.received", all[0].Type)
	assert.Nil(t, all[0].ConversationID)
	assert.Equal(t, store.ActorSystem, all[0].Actor)

	corr, err := store.ListByCorrelation(ctx, pool, "ndr-x", 1)
	require.NoError(t, err)
	assert.Len(t, corr, 1)
}

func TestCallRecorder(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()
	tenantID, _ := seedConversation(t, pool, "AWB3")

	r := store.NewCallRecorder(pool, "fp-default", "", store.CallRecorderConfig{BatchSize: 3, FlushInterval: 20 * time.Millisecond})
	obs := r.ForKey("fp-tenant", tenantID)
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			rec := tms.CallRecord{Method: "POST", Path: "/v1/shipments/AWB3/reattempt", Lane: tms.P1, Status: 200,
				Latency: 15 * time.Millisecond, Attempt: 1, IdempotencyKey: "ndr-k"}
			if i%2 == 0 {
				r.OnCall(tms.CallRecord{Method: "GET", Path: "/v1/shipments/AWB3", Lane: tms.P0, Err: "tms: transient: EOF"})
			} else {
				obs.OnCall(rec)
			}
		})
	}
	wg.Wait()
	r.Close()
	r.Close() // idempotent
	r.OnCall(tms.CallRecord{Method: "GET", Path: "/late"})
	assert.Equal(t, uint64(1), r.Dropped(), "records after Close are dropped")
	assert.Equal(t, uint64(10), r.Written())

	var total, withTenant, nullStatus int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*), count(tenant_id), count(*) FILTER (WHERE status IS NULL) FROM tms_calls`).
		Scan(&total, &withTenant, &nullStatus))
	assert.Equal(t, 10, total)
	assert.Equal(t, 5, withTenant)
	assert.Equal(t, 5, nullStatus)
	var lat int
	var fp, lane string
	require.NoError(t, pool.QueryRow(ctx, `SELECT key_fp, lane, latency_ms FROM tms_calls WHERE tenant_id IS NOT NULL LIMIT 1`).Scan(&fp, &lane, &lat))
	assert.Equal(t, "fp-tenant", fp)
	assert.Equal(t, "P1", lane)
	assert.Equal(t, 15, lat)
}

func TestCallRecorderNeverBlocks(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	// Tiny buffer and a long flush interval: the flusher holds at most one
	// batch; the rest of a burst is dropped and counted, never blocking.
	r := store.NewCallRecorder(pool, "fp", "", store.CallRecorderConfig{Buffer: 1, BatchSize: 1000, FlushInterval: time.Hour})
	start := time.Now()
	for range 1000 {
		r.OnCall(tms.CallRecord{Method: "GET", Path: "/x"})
	}
	assert.Less(t, time.Since(start), time.Second)
	r.Close()
	assert.Positive(t, r.Dropped())
	assert.Equal(t, uint64(1000), r.Dropped()+r.Written())
}
