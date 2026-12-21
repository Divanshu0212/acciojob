package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Divanshu0212/acciojob/internal/tms"
)

// IngestCursor is the Postgres-backed tms.Cursor (table ingest_cursors):
// the last NDR feed page fully processed per (key fingerprint, status), so
// a failed sweep resumes from the failing page.
type IngestCursor struct {
	DB DBTX
	// Now stamps updated_at (default time.Now).
	Now func() time.Time
}

var _ tms.Cursor = IngestCursor{}

// Load implements tms.Cursor (0 when absent).
func (c IngestCursor) Load(ctx context.Context, keyFP, status string) (int, error) {
	var last int
	err := c.DB.QueryRow(ctx, `SELECT last_page FROM ingest_cursors WHERE key_fp = $1 AND status = $2`,
		keyFP, status).Scan(&last)
	if err != nil {
		if errors.Is(NotFound(err), ErrNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("store: load ingest cursor: %w", err)
	}
	return last, nil
}

// Save implements tms.Cursor.
func (c IngestCursor) Save(ctx context.Context, keyFP, status string, last int) error {
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	_, err := c.DB.Exec(ctx, `
		INSERT INTO ingest_cursors (key_fp, status, last_page, updated_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (key_fp, status) DO UPDATE SET last_page = excluded.last_page, updated_at = excluded.updated_at`,
		keyFP, status, last, now)
	if err != nil {
		return fmt.Errorf("store: save ingest cursor: %w", err)
	}
	return nil
}

// ExistingNDRIDs returns which of ndrIDs the tenant already has.
func ExistingNDRIDs(ctx context.Context, q DBTX, tenantID string, ndrIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ndrIDs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT ndr_id FROM ndr_events WHERE tenant_id = $1 AND ndr_id = ANY($2)`, tenantID, ndrIDs)
	if err != nil {
		return nil, fmt.Errorf("store: existing ndr ids: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
