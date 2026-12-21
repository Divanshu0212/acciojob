package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// AuditEntry is one audit_log row: a human (console) action. Payload must
// not carry customer PII (no names, phones, address lines, message text).
type AuditEntry struct {
	ID      int64           `json:"id"`
	Actor   string          `json:"actor"` // console username
	Action  string          `json:"action"`
	Target  string          `json:"target,omitempty"`
	Payload json.RawMessage `json:"payload"`
	At      time.Time       `json:"at"`
}

// InsertAudit records a console action. payload nil → {}.
func InsertAudit(ctx context.Context, q DBTX, actor, action, target string, payload any, at time.Time) error {
	b := []byte("{}")
	if payload != nil {
		var err error
		if b, err = json.Marshal(payload); err != nil {
			return fmt.Errorf("store: audit payload: %w", err)
		}
	}
	var ts any
	if !at.IsZero() {
		ts = at
	}
	_, err := q.Exec(ctx, `INSERT INTO audit_log (actor, action, target, payload_json, at)
		VALUES ($1, $2, $3, $4, coalesce($5::timestamptz, now()))`, actor, action, emptyNil(target), b, ts)
	if err != nil {
		return fmt.Errorf("store: insert audit: %w", err)
	}
	return nil
}

// ListAudit returns the newest audit entries, optionally for one target.
func ListAudit(ctx context.Context, q DBTX, target string, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := q.Query(ctx, `SELECT id, actor, action, coalesce(target, ''), payload_json, at FROM audit_log
		WHERE ($1 = '' OR target = $1) ORDER BY id DESC LIMIT $2`, target, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list audit: %w", err)
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.Actor, &e.Action, &e.Target, &e.Payload, &e.At); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
