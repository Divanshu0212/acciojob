package writeback

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/store"
)

// isSuppressed checks suppression_list, within the tenant only, for this
// AWB (any phone) or, when phoneHash is given (phone scope), a phone-wide
// entry.
func isSuppressed(ctx context.Context, q store.DBTX, tenantID, awb, phoneHash string) (bool, error) {
	scope := store.OptOutPhone
	if phoneHash == "" {
		scope = store.OptOutShipment
	}
	ok, err := store.IsSuppressed(ctx, q, tenantID, phoneHash, awb, scope)
	if err != nil {
		return false, fmt.Errorf("writeback: %w", err)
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
