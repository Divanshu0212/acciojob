package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Divanshu0212/acciojob/internal/safety"
)

// Suppress records an opt-out for (tenant, phone hash, awb). awb "" means
// every shipment for that phone. Idempotent.
func Suppress(ctx context.Context, q DBTX, tenantID, phoneHash, awb, reason string, at time.Time) error {
	_, err := q.Exec(ctx, `
		INSERT INTO suppression_list (tenant_id, phone_hash, awb, reason, at)
		VALUES ($1::uuid, $2, $3, $4, $5)
		ON CONFLICT ON CONSTRAINT suppression_uniq DO NOTHING`, emptyNil(tenantID), phoneHash, emptyNil(awb), reason, at)
	if err != nil {
		return fmt.Errorf("store: suppress: %w", err)
	}
	return nil
}

// IsSuppressed reports whether the phone is suppressed phone-wide, or the
// AWB is suppressed (by any phone hash: the ledger may record an AWB-only
// row with an empty hash).
func IsSuppressed(ctx context.Context, q DBTX, phoneHash, awb string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM suppression_list
			WHERE ($1 <> '' AND phone_hash = $1 AND awb IS NULL)
			   OR ($2 <> '' AND awb = $2))`, phoneHash, awb).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("store: suppression check: %w", err)
	}
	return ok, nil
}

// Suppressor adapts the suppression_list table to safety.Suppressor.
type Suppressor struct{ DB DBTX }

// IsSuppressed implements safety.Suppressor.
func (s Suppressor) IsSuppressed(ctx context.Context, phoneHash, awb string) (bool, error) {
	return IsSuppressed(ctx, s.DB, phoneHash, awb)
}

var _ safety.Suppressor = Suppressor{}
