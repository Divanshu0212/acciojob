package engine

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/testutil"
)

// Behind a transaction pooler two statements may run in two sessions, so the
// lock must live in a transaction: a session-level lock would never be freed
// and every later turn of the conversation would time out.
func TestConversationLockLivesInATransaction(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	held := func() (n, inTx int) {
		require.NoError(t, pool.QueryRow(ctx, `
			SELECT count(*), count(*) FILTER (WHERE a.xact_start IS NOT NULL AND a.state = 'idle in transaction')
			FROM pg_locks l JOIN pg_stat_activity a USING (pid)
			WHERE l.locktype = 'advisory' AND l.granted AND a.datname = current_database()`).Scan(&n, &inTx))
		return n, inTx
	}

	unlock, err := newConvLock(pool).lock(ctx, "conv-1")
	require.NoError(t, err)
	n, inTx := held()
	require.Equal(t, 1, n)
	require.Equal(t, 1, inTx, "the lock must belong to an open transaction, not to the session")

	// Another replica waits for it and gets it once it is released.
	other := newConvLock(pool)
	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	_, err = other.lock(short, "conv-1")
	require.Error(t, err)

	unlock()
	unlock2, err := other.lock(ctx, "conv-1")
	require.NoError(t, err)
	unlock2()
	n, _ = held()
	require.Zero(t, n)
}
