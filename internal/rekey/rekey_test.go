package rekey_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/rekey"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tenants"
	"github.com/Divanshu0212/acciojob/internal/testutil"
)

const (
	oldSecret = "old-secret-old-secret-old-secret-000"
	newSecret = "new-secret-new-secret-new-secret-111"
	phone     = "+91 90000 00001"
	apiKey    = "test-tms-key"
)

var at = time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)

func seed(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	ctx := context.Background()
	pool, _ := testutil.NewPostgres(t)
	svc, err := tenants.New(store.New(pool), oldSecret, nil)
	require.NoError(t, err)
	ten, err := svc.Upsert(ctx, apiKey)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO ndr_events (tenant_id, ndr_id, awb, brand, reason_code, source, phone)
		VALUES ($1::uuid, 'N1', 'AWB1', 'B', 'ADDRESS_ISSUE', 'poll', $2)`, ten.ID, phone)
	require.NoError(t, err)
	require.NoError(t, store.Suppress(ctx, pool, ten.ID, safety.PhoneHash(phone, oldSecret), "", "stop", at))
	require.NoError(t, store.Suppress(ctx, pool, ten.ID, safety.PhoneHash(phone, oldSecret), "AWB1", "stop", at))
	return pool, ten.ID
}

func suppressed(t *testing.T, pool *pgxpool.Pool, tenant, secret string) bool {
	t.Helper()
	ok, err := store.IsSuppressed(context.Background(), pool, tenant, safety.PhoneHash(phone, secret), "OTHER-AWB", store.OptOutPhone)
	require.NoError(t, err)
	return ok
}

func TestRekey(t *testing.T) {
	ctx := context.Background()
	pool, tenant := seed(t)
	readable := func(secret string) error {
		svc, err := tenants.New(store.New(pool), secret, nil)
		require.NoError(t, err)
		k, err := svc.APIKey(ctx, tenant)
		if err == nil {
			assert.Equal(t, apiKey, k)
		}
		return err
	}

	rep, err := rekey.Run(ctx, pool, oldSecret, newSecret, false)
	require.NoError(t, err)
	assert.Equal(t, rekey.Report{Tenants: 1, OptOuts: 2}, rep)
	assert.NoError(t, readable(oldSecret), "a dry run changes nothing")
	assert.False(t, suppressed(t, pool, tenant, newSecret))

	// STOP again after the switch: the same opt-out under the new hash.
	require.NoError(t, store.Suppress(ctx, pool, tenant, safety.PhoneHash(phone, newSecret), "", "stop", at))
	rep, err = rekey.Run(ctx, pool, oldSecret, newSecret, true)
	require.NoError(t, err)
	assert.True(t, rep.Applied)
	assert.NoError(t, readable(newSecret))
	assert.ErrorIs(t, readable(oldSecret), tenants.ErrDecrypt)
	assert.True(t, suppressed(t, pool, tenant, newSecret), "STOP survives the rotation")
	assert.False(t, suppressed(t, pool, tenant, oldSecret))

	rep, err = rekey.Run(ctx, pool, oldSecret, newSecret, true)
	require.NoError(t, err)
	assert.Equal(t, rekey.Report{TenantsDone: 1, OptOutsDone: 2, Applied: true}, rep, "running it twice is harmless")
}

func TestRekeyRefusesToLoseAnything(t *testing.T) {
	ctx := context.Background()
	pool, tenant := seed(t)

	rep, err := rekey.Run(ctx, pool, "a-wrong-secret-a-wrong-secret-000000", newSecret, true)
	require.ErrorIs(t, err, rekey.ErrBlocked)
	assert.Equal(t, 1, rep.TenantsUnreadable)
	assert.Equal(t, 1, rep.OptOutsLost)
	assert.Equal(t, 1, rep.OptOutsByAWB, "the per-shipment opt-out holds by AWB")

	// A phone-wide STOP from somebody whose number we no longer have.
	require.NoError(t, store.Suppress(ctx, pool, tenant, safety.PhoneHash("9000000002", oldSecret), "", "stop", at))
	rep, err = rekey.Run(ctx, pool, oldSecret, newSecret, true)
	require.ErrorIs(t, err, rekey.ErrBlocked)
	assert.Equal(t, 1, rep.OptOutsLost)
	assert.False(t, rep.Applied)
	assert.True(t, suppressed(t, pool, tenant, oldSecret), "nothing was changed")

	_, err = rekey.Run(ctx, pool, oldSecret, oldSecret, true)
	assert.ErrorContains(t, err, "same")
}
