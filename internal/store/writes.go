package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// tms_writes statuses (the CHECK constraint in 0001_init.sql).
const (
	WriteStatusPending             = "PENDING"
	WriteStatusSent                = "SENT"
	WriteStatusSucceeded           = "SUCCEEDED"
	WriteStatusSucceededReconciled = "SUCCEEDED_RECONCILED"
	WriteStatusAmbiguous           = "AMBIGUOUS"
	WriteStatusPendingReconcile    = "PENDING_RECONCILE"
	WriteStatusFailed              = "FAILED"
	WriteStatusRejected            = "REJECTED"
)

// WriteStatusFinal reports whether status is terminal for the ledger (no
// further TMS call will ever be made for that row).
func WriteStatusFinal(status string) bool {
	switch status {
	case WriteStatusSucceeded, WriteStatusSucceededReconciled, WriteStatusRejected, WriteStatusFailed:
		return true
	}
	return false
}

// CountOpenWrites counts the writes that have not reached a final status.
func CountOpenWrites(ctx context.Context, q DBTX) (int64, error) {
	var n int64
	if err := q.QueryRow(ctx, `SELECT count(*) FROM tms_writes WHERE status = ANY($1)`, WriteStatusOpen).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count open writes: %w", err)
	}
	return n, nil
}

// WriteStatusOpen lists the statuses the reconciler picks up.
var WriteStatusOpen = []string{WriteStatusPending, WriteStatusSent, WriteStatusAmbiguous, WriteStatusPendingReconcile}

// TMSWrite is one tms_writes row: one confirmed intent, keyed by its
// idempotency key.
type TMSWrite struct {
	ID             string
	ConversationID string
	TenantID       string
	TenantFP       string
	AWB            string
	NDRID          string
	IdempotencyKey string
	Action         string
	PayloadJSON    json.RawMessage
	NoteTag        string
	Revision       int
	Status         string
	Attempts       int
	LastError      string
	ResponseJSON   json.RawMessage // nil when absent
	CreatedBy      string
	KeyGeneration  int
	ClaimToken     string // "" when unclaimed
	ClaimedUntil   *time.Time
	BaselineJSON   json.RawMessage // nil when absent
	AmbiguousSeen  bool
	CourierNote    string // instruction sent after the note tag; "" = tag only
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// NewTMSWrite is the input to InsertWriteIfAbsent.
type NewTMSWrite struct {
	ConversationID string
	TenantID       string
	TenantFP       string
	AWB            string
	NDRID          string
	IdempotencyKey string
	Action         string
	PayloadJSON    json.RawMessage
	NoteTag        string
	Revision       int
	CreatedBy      string // "" → agent
	BaselineJSON   json.RawMessage
	CourierNote    string // PII-free (internal/ridernote); fixed for the life of the row
	Now            time.Time
}

const writeCols = `id, conversation_id, tenant_id, tenant_fp, awb, ndr_id, idempotency_key, action,
	payload_json, coalesce(note_tag, ''), revision, status, attempts, coalesce(last_error, ''),
	response_json, created_by, key_generation, coalesce(claim_token, ''), claimed_until,
	baseline_json, ambiguous_seen, courier_note, created_at, updated_at`

func scanWrite(row pgx.Row) (TMSWrite, error) {
	var w TMSWrite
	var resp, base []byte
	err := row.Scan(&w.ID, &w.ConversationID, &w.TenantID, &w.TenantFP, &w.AWB, &w.NDRID, &w.IdempotencyKey,
		&w.Action, &w.PayloadJSON, &w.NoteTag, &w.Revision, &w.Status, &w.Attempts, &w.LastError,
		&resp, &w.CreatedBy, &w.KeyGeneration, &w.ClaimToken, &w.ClaimedUntil, &base,
		&w.AmbiguousSeen, &w.CourierNote, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		return TMSWrite{}, NotFound(err)
	}
	if len(resp) > 0 {
		w.ResponseJSON = resp
	}
	if len(base) > 0 {
		w.BaselineJSON = base
	}
	return w, nil
}

func scanWrites(rows pgx.Rows, err error) ([]TMSWrite, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TMSWrite
	for rows.Next() {
		w, err := scanWrite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return []byte(b)
}

// InsertWriteIfAbsent records an intent. If a row with the same
// idempotency key already exists it is returned unchanged with
// created=false (INSERT … ON CONFLICT DO NOTHING, then SELECT).
func InsertWriteIfAbsent(ctx context.Context, q DBTX, nw NewTMSWrite) (w TMSWrite, created bool, err error) {
	if nw.CreatedBy == "" {
		nw.CreatedBy = "agent"
	}
	if nw.Now.IsZero() {
		nw.Now = time.Now()
	}
	w, err = scanWrite(q.QueryRow(ctx, `
		INSERT INTO tms_writes (conversation_id, tenant_id, tenant_fp, awb, ndr_id, idempotency_key, action,
		                        payload_json, note_tag, revision, status, created_by, baseline_json,
		                        courier_note, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'PENDING', $11, $12, $13, $14, $14)
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING `+writeCols,
		nw.ConversationID, nw.TenantID, nw.TenantFP, nw.AWB, nw.NDRID, nw.IdempotencyKey, nw.Action,
		[]byte(nw.PayloadJSON), nw.NoteTag, nw.Revision, nw.CreatedBy, nullJSON(nw.BaselineJSON), nw.CourierNote, nw.Now))
	if err == nil {
		return w, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return TMSWrite{}, false, fmt.Errorf("store: insert tms_write: %w", err)
	}
	w, err = GetWriteByKey(ctx, q, nw.IdempotencyKey)
	if err != nil {
		return TMSWrite{}, false, fmt.Errorf("store: insert tms_write (conflict): %w", err)
	}
	return w, false, nil
}

// GetWrite loads a row by id.
func GetWrite(ctx context.Context, q DBTX, id string) (TMSWrite, error) {
	return scanWrite(q.QueryRow(ctx, `SELECT `+writeCols+` FROM tms_writes WHERE id = $1`, id))
}

// GetWriteByKey loads a row by idempotency key.
func GetWriteByKey(ctx context.Context, q DBTX, key string) (TMSWrite, error) {
	return scanWrite(q.QueryRow(ctx, `SELECT `+writeCols+` FROM tms_writes WHERE idempotency_key = $1`, key))
}

// ListWritesByAWB returns every write for (tenant, awb), oldest first.
func ListWritesByAWB(ctx context.Context, q DBTX, tenantID, awb string) ([]TMSWrite, error) {
	return scanWrites(q.Query(ctx, `SELECT `+writeCols+` FROM tms_writes
		WHERE tenant_id = $1 AND awb = $2 ORDER BY created_at, id`, tenantID, awb))
}

// ListWritesByConversation returns a conversation's writes, oldest first.
func ListWritesByConversation(ctx context.Context, q DBTX, conversationID string) ([]TMSWrite, error) {
	return scanWrites(q.Query(ctx, `SELECT `+writeCols+` FROM tms_writes
		WHERE conversation_id = $1 ORDER BY created_at, id`, conversationID))
}

// WriteUpdate is a partial update; nil fields are left unchanged.
type WriteUpdate struct {
	Status        *string
	AttemptsDelta int
	LastError     *string // "" clears
	Response      json.RawMessage
	KeyGeneration *int
	AmbiguousSeen *bool // only ever set to true in practice
	Now           time.Time
}

// UpdateWrite applies u to row id and returns the new row.
func UpdateWrite(ctx context.Context, q DBTX, id string, u WriteUpdate) (TMSWrite, error) {
	if u.Now.IsZero() {
		u.Now = time.Now()
	}
	sets := []string{"updated_at = $2", "attempts = attempts + $3"}
	args := []any{id, u.Now, u.AttemptsDelta}
	add := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if u.Status != nil {
		add("status", *u.Status)
	}
	if u.LastError != nil {
		if *u.LastError == "" {
			sets = append(sets, "last_error = NULL")
		} else {
			add("last_error", truncate(*u.LastError, 1000))
		}
	}
	if len(u.Response) > 0 {
		add("response_json", []byte(u.Response))
	}
	if u.KeyGeneration != nil {
		add("key_generation", *u.KeyGeneration)
	}
	if u.AmbiguousSeen != nil {
		add("ambiguous_seen", *u.AmbiguousSeen)
	}
	w, err := scanWrite(q.QueryRow(ctx, `UPDATE tms_writes SET `+strings.Join(sets, ", ")+
		` WHERE id = $1 RETURNING `+writeCols, args...))
	if err != nil {
		return TMSWrite{}, fmt.Errorf("store: update tms_write: %w", err)
	}
	return w, nil
}

// ClaimWrite takes the send lease on a non-final row if nobody holds a live
// one. ok=false means someone else holds it (or the row is final); the row
// is returned either way. The lease is a column, not a lock: no transaction
// stays open while the holder talks to the TMS.
func ClaimWrite(ctx context.Context, q DBTX, id, token string, until, now time.Time) (TMSWrite, bool, error) {
	w, err := scanWrite(q.QueryRow(ctx, `
		UPDATE tms_writes SET claim_token = $2, claimed_until = $3
		WHERE id = $1
		  AND status IN ('PENDING', 'SENT', 'AMBIGUOUS', 'PENDING_RECONCILE')
		  AND (claimed_until IS NULL OR claimed_until < $4)
		RETURNING `+writeCols, id, token, until, now))
	if err == nil {
		return w, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return TMSWrite{}, false, fmt.Errorf("store: claim tms_write: %w", err)
	}
	w, err = GetWrite(ctx, q, id)
	return w, false, err
}

// ReleaseWrite drops the lease if token still holds it.
func ReleaseWrite(ctx context.Context, q DBTX, id, token string) error {
	_, err := q.Exec(ctx, `UPDATE tms_writes SET claim_token = NULL, claimed_until = NULL
		WHERE id = $1 AND claim_token = $2`, id, token)
	if err != nil {
		return fmt.Errorf("store: release tms_write: %w", err)
	}
	return nil
}

// ListPendingWrites returns open rows (PENDING, SENT, AMBIGUOUS,
// PENDING_RECONCILE) last touched before olderThan and not under a live
// lease at now, oldest first.
func ListPendingWrites(ctx context.Context, q DBTX, olderThan, now time.Time, limit int) ([]TMSWrite, error) {
	if limit <= 0 {
		limit = 50
	}
	return scanWrites(q.Query(ctx, `SELECT `+writeCols+` FROM tms_writes
		WHERE status IN ('PENDING', 'SENT', 'AMBIGUOUS', 'PENDING_RECONCILE')
		  AND updated_at <= $1
		  AND (claimed_until IS NULL OR claimed_until < $2)
		ORDER BY updated_at, id
		LIMIT $3`, olderThan, now, limit))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
