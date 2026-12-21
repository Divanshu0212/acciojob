package db_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/db"
	"github.com/Divanshu0212/acciojob/internal/testutil"
)

func TestMigrationsApply(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()

	want := []string{
		"tenants", "ndr_events", "conversations", "messages", "nlu_results", "tms_writes",
		"tms_calls", "timeline_events", "suppression_list", "brand_configs", "llm_calls",
		"audit_log", "pincode_cache", "app_settings", "ingest_cursors",
	}
	for _, table := range want {
		var exists bool
		err := pool.QueryRow(ctx, "SELECT to_regclass('public.'||$1) IS NOT NULL", table).Scan(&exists)
		require.NoError(t, err)
		assert.True(t, exists, "table %s missing", table)
	}

	// Re-running is a no-op.
	require.NoError(t, db.Migrate(ctx, pool, nil))
}

func TestSchemaConstraints(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()

	var tenantID, ndrID, convID string
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO tenants (key_fp, key_enc) VALUES ('fp1', '\x00') RETURNING id`).Scan(&tenantID))
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO ndr_events (tenant_id, ndr_id, awb, brand, reason_code, source)
		 VALUES ($1, 'N1', 'AWB1', 'BrandX', 'ADDRESS_ISSUE', 'eval') RETURNING id`, tenantID).Scan(&ndrID))

	_, err := pool.Exec(ctx,
		`INSERT INTO ndr_events (tenant_id, ndr_id, awb, brand, reason_code, source)
		 VALUES ($1, 'N1', 'AWB1', 'BrandX', 'ADDRESS_ISSUE', 'poll')`, tenantID)
	assert.Error(t, err, "duplicate (tenant_id, ndr_id) must be rejected")

	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO conversations (tenant_id, ndr_event_id, awb, brand, reason_code, channel)
		 VALUES ($1, $2, 'AWB1', 'BrandX', 'ADDRESS_ISSUE', 'eval') RETURNING id`, tenantID, ndrID).Scan(&convID))

	_, err = pool.Exec(ctx, `UPDATE conversations SET state = 'BOGUS' WHERE id = $1`, convID)
	assert.Error(t, err, "unknown state must be rejected")

	ins := `INSERT INTO messages (conversation_id, direction, channel, sender, text, client_msg_id)
	        VALUES ($1, 'in', 'eval', 'customer', 'hi', $2)`
	_, err = pool.Exec(ctx, ins, convID, "m1")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, ins, convID, "m1")
	assert.Error(t, err, "duplicate client_msg_id per conversation must be rejected")
	_, err = pool.Exec(ctx, ins, convID, nil)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, ins, convID, nil)
	require.NoError(t, err, "NULL client_msg_id is not deduplicated")

	w := `INSERT INTO tms_writes (conversation_id, tenant_id, awb, idempotency_key, action, payload_json)
	      VALUES ($1, $2, 'AWB1', 'ndr-abc', 'reattempt', '{}')`
	_, err = pool.Exec(ctx, w, convID, tenantID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, w, convID, tenantID)
	assert.Error(t, err, "idempotency_key must be unique")
}
