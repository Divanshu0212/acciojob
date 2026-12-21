package tenants_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tenants"
	"github.com/Divanshu0212/acciojob/internal/testutil"
)

const secret = "test-secret-test-secret-test-secret-00"

func TestSealerRoundTrip(t *testing.T) {
	s, err := tenants.NewSealer(secret)
	require.NoError(t, err)
	ct, err := s.Seal([]byte("sk_live_abc"))
	require.NoError(t, err)
	require.False(t, bytes.Contains(ct, []byte("sk_live_abc")))
	pt, err := s.Open(ct)
	require.NoError(t, err)
	require.Equal(t, "sk_live_abc", string(pt))

	other, _ := tenants.NewSealer(secret + "x")
	_, err = other.Open(ct)
	require.ErrorIs(t, err, tenants.ErrDecrypt)
}

func TestUpsertAndResolve(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	st := store.New(pool)
	ctx := context.Background()
	svc, err := tenants.New(st, secret, nil)
	require.NoError(t, err)

	a, err := svc.Upsert(ctx, "sk_fake_one")
	require.NoError(t, err)
	b, err := svc.Upsert(ctx, "sk_fake_one")
	require.NoError(t, err)
	require.Equal(t, a.ID, b.ID)
	c, err := svc.Upsert(ctx, "sk_fake_two")
	require.NoError(t, err)
	require.NotEqual(t, a.ID, c.ID)

	// The key is not stored in plain text.
	var enc []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT key_enc FROM tenants WHERE id = $1`, a.ID).Scan(&enc))
	require.False(t, bytes.Contains(enc, []byte("sk_fake_one")))

	// A fresh service (cold cache) decrypts it.
	svc2, err := tenants.New(st, secret, nil)
	require.NoError(t, err)
	k, err := svc2.APIKey(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, "sk_fake_one", k)

	_, err = svc.Upsert(ctx, "  ")
	require.ErrorIs(t, err, tenants.ErrEmptyKey)
}
