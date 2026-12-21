package store_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
)

func TestWithTxCommitAndRollback(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	s := store.New(pool)
	ctx := context.Background()

	require.NoError(t, s.WithTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO pincode_cache (pincode, valid, serviceable) VALUES ('411021', true, true)`)
		return err
	}))

	boom := errors.New("boom")
	err := s.WithTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO pincode_cache (pincode, valid, serviceable) VALUES ('999999', true, false)`)
		require.NoError(t, err)
		return boom
	})
	assert.ErrorIs(t, err, boom)

	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pincode_cache`).Scan(&n))
	assert.Equal(t, 1, n)

	_, err = pool.Exec(ctx, `INSERT INTO pincode_cache (pincode, valid, serviceable) VALUES ('411021', true, true)`)
	assert.True(t, store.IsUniqueViolation(err))
	assert.True(t, store.IsUniqueViolation(err, "pincode_cache_pkey"))
	assert.False(t, store.IsUniqueViolation(err, "other"))

	err = pool.QueryRow(ctx, `SELECT pincode FROM pincode_cache WHERE pincode = 'nope'`).Scan(new(string))
	assert.ErrorIs(t, store.NotFound(err), store.ErrNotFound)
}

func TestLockConversationSerialises(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	s := store.New(pool)
	ctx := context.Background()

	var inside, maxInside atomic.Int32
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			err := s.WithTx(ctx, func(tx pgx.Tx) error {
				if err := store.LockConversation(ctx, tx, "conv-1"); err != nil {
					return err
				}
				n := inside.Add(1)
				for {
					m := maxInside.Load()
					if n <= m || maxInside.CompareAndSwap(m, n) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				inside.Add(-1)
				return nil
			})
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.Equal(t, int32(1), maxInside.Load(), "lock holders must not overlap")
}
