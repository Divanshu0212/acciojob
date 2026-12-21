package writeback

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/store"
)

// isSuppressed checks suppression_list for this AWB (any phone) or, when
// phoneHash is known, a phone-wide entry. Kept here (not in store) so it
// cannot collide with the safety package's own suppression store.
func isSuppressed(ctx context.Context, q store.DBTX, tenantID, awb, phoneHash string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM suppression_list
			WHERE (tenant_id = $1 OR tenant_id IS NULL)
			  AND (awb = $2 OR ($3 <> '' AND awb IS NULL AND phone_hash = $3)))`,
		tenantID, awb, phoneHash).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("writeback: suppression check: %w", err)
	}
	return ok, nil
}

// suppressAWB records that the customer opted out for this AWB. phoneHash
// may be "" when the caller did not supply it (the row then only matches by
// AWB).
func suppressAWB(ctx context.Context, q store.DBTX, tenantID, awb, phoneHash, reason string, at time.Time) error {
	_, err := q.Exec(ctx, `
		INSERT INTO suppression_list (tenant_id, phone_hash, awb, reason, at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT ON CONSTRAINT suppression_uniq DO NOTHING`,
		tenantID, phoneHash, awb, reason, at)
	if err != nil {
		return fmt.Errorf("writeback: suppress: %w", err)
	}
	return nil
}

// errorCode extracts "CODE" from a stored last_error "CODE: message".
func errorCode(lastError string) string {
	code, _, _ := strings.Cut(lastError, ":")
	return strings.TrimSpace(code)
}
