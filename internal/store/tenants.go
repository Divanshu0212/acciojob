package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Tenant is one tenants row: a TMS API key, stored encrypted.
type Tenant struct {
	ID        string
	KeyFP     string
	KeyEnc    []byte
	Label     string
	CreatedAt time.Time
}

const tenantCols = `id, key_fp, key_enc, coalesce(label, ''), created_at`

func scanTenant(row interface{ Scan(...any) error }) (Tenant, error) {
	var t Tenant
	if err := row.Scan(&t.ID, &t.KeyFP, &t.KeyEnc, &t.Label, &t.CreatedAt); err != nil {
		return Tenant{}, NotFound(err)
	}
	return t, nil
}

// InsertTenantIfAbsent inserts a tenant keyed by fingerprint; an existing
// row with the same fingerprint is returned unchanged (created=false).
func InsertTenantIfAbsent(ctx context.Context, q DBTX, keyFP string, keyEnc []byte, label string, now time.Time) (Tenant, bool, error) {
	var lbl any
	if label != "" {
		lbl = label
	}
	t, err := scanTenant(q.QueryRow(ctx, `
		INSERT INTO tenants (key_fp, key_enc, label, created_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (key_fp) DO NOTHING
		RETURNING `+tenantCols, keyFP, keyEnc, lbl, now))
	if err == nil {
		return t, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Tenant{}, false, fmt.Errorf("store: insert tenant: %w", err)
	}
	t, err = GetTenantByFP(ctx, q, keyFP)
	return t, false, err
}

// GetTenant loads a tenant by id.
func GetTenant(ctx context.Context, q DBTX, id string) (Tenant, error) {
	return scanTenant(q.QueryRow(ctx, `SELECT `+tenantCols+` FROM tenants WHERE id = $1`, id))
}

// GetTenantByFP loads a tenant by key fingerprint.
func GetTenantByFP(ctx context.Context, q DBTX, keyFP string) (Tenant, error) {
	return scanTenant(q.QueryRow(ctx, `SELECT `+tenantCols+` FROM tenants WHERE key_fp = $1`, keyFP))
}
