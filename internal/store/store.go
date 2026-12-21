// Package store is the data-access layer over Postgres (pgx v5).
//
// Layout: this file holds only generic helpers. Each domain adds its own
// file with its own methods on *Store (or plain functions taking a DBTX):
//
//	conversations.go  conversations + messages
//	ndr.go            ndr_events, tenants, ingest_cursors
//	writes.go         tms_writes ledger, tms_calls
//	timeline.go       timeline_events
//	suppression.go    suppression_list
//	brands.go         brand_configs, app_settings
//	llm.go            llm_calls, nlu_results
//	audit.go          audit_log
//
// Rules:
//   - Query functions take a DBTX so they work both on the pool and inside
//     WithTx. Prefer `func (s *Store) X(ctx, q DBTX, ...)` or a plain func.
//   - Map pgx.ErrNoRows to ErrNotFound; use IsUniqueViolation for
//     ON CONFLICT-style races you did not express in SQL.
//   - IDs are uuid in Postgres and string in Go.
//   - Timestamps come from clock.Clock, not now(), so tests are deterministic.
//   - A customer turn runs in one transaction that first calls
//     LockConversation, so concurrent turns on a conversation serialise.
package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned by lookups that match no row.
var ErrNotFound = errors.New("store: not found")

// DBTX is satisfied by *pgxpool.Pool, *pgxpool.Conn and pgx.Tx.
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var (
	_ DBTX = (*pgxpool.Pool)(nil)
	_ DBTX = (pgx.Tx)(nil)
)

// Store wraps the connection pool.
type Store struct {
	Pool *pgxpool.Pool
}

// New returns a Store over pool.
func New(pool *pgxpool.Pool) *Store { return &Store{Pool: pool} }

// WithTx runs fn inside a transaction. It commits if fn returns nil and
// rolls back otherwise (also on panic, which is re-raised).
func (s *Store) WithTx(ctx context.Context, fn func(pgx.Tx) error) error {
	return s.WithTxOptions(ctx, pgx.TxOptions{}, fn)
}

// WithTxOptions is WithTx with explicit isolation/access mode.
func (s *Store) WithTxOptions(ctx context.Context, opts pgx.TxOptions, fn func(pgx.Tx) error) (err error) {
	tx, err := s.Pool.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// Advisory-lock namespaces (first int4 of pg_advisory_xact_lock(int4,int4)),
// so different kinds of locks never collide on the same hash.
const (
	LockNSConversation int32 = 1
	LockNSShipment     int32 = 2 // reserved: per-AWB write serialisation
)

// LockConversation takes a transaction-scoped advisory lock on the
// conversation id. It blocks until acquired and is released automatically
// at commit/rollback. Call it first thing inside WithTx for every turn.
func LockConversation(ctx context.Context, tx pgx.Tx, conversationID string) error {
	return lockXact(ctx, tx, LockNSConversation, conversationID)
}

// LockShipment is the per-AWB equivalent (key should include the tenant).
func LockShipment(ctx context.Context, tx pgx.Tx, tenantAWB string) error {
	return lockXact(ctx, tx, LockNSShipment, tenantAWB)
}

func lockXact(ctx context.Context, tx pgx.Tx, ns int32, key string) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int4, hashtext($2))", ns, key); err != nil {
		return fmt.Errorf("store: advisory lock: %w", err)
	}
	return nil
}

// IsUniqueViolation reports whether err is a Postgres unique_violation,
// optionally for a specific constraint/index name.
func IsUniqueViolation(err error, constraint ...string) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return false
	}
	if len(constraint) == 0 {
		return true
	}
	for _, c := range constraint {
		if pgErr.ConstraintName == c {
			return true
		}
	}
	return false
}

// NotFound maps pgx.ErrNoRows to ErrNotFound and passes other errors through.
func NotFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
