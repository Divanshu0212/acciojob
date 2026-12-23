package writeback

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// ErrNoKeyResolver: ReconcilePending needs Config.KeyResolver.
var ErrNoKeyResolver = errors.New("writeback: no KeyResolver configured")

// ReconcilePending settles open writes (PENDING, SENT, AMBIGUOUS,
// PENDING_RECONCILE) untouched for ReconcileMinAge and not under a live
// lease, on lane P1: read back first, retry with the same key only if the
// write is provably absent. It returns the writes that reached a final
// status in this pass, so a job can notify those customers. Rows still open
// stay PENDING_RECONCILE for the next pass; rows older than ReconcileMaxAge
// get one last read-back and are FAILED if absent (hand to ops).
func (l *Ledger) ReconcilePending(ctx context.Context, limit int) ([]Result, error) {
	return l.reconcile(ctx, l.cfg.ReconcileMinAge, limit)
}

// ReconcileNow is ReconcilePending without the ReconcileMinAge wait: a person
// asked for it. Writes under a live lease are still left alone, so it is safe
// next to the periodic job and running turns.
func (l *Ledger) ReconcileNow(ctx context.Context, limit int) ([]Result, error) {
	return l.reconcile(ctx, 0, limit)
}

func (l *Ledger) reconcile(ctx context.Context, minAge time.Duration, limit int) ([]Result, error) {
	if l.cfg.KeyResolver == nil {
		return nil, ErrNoKeyResolver
	}
	now := l.cfg.Clock.Now()
	rows, err := store.ListPendingWrites(ctx, l.st.Pool, now.Add(-minAge), now, limit)
	if err != nil {
		return nil, err
	}
	var (
		done []Result
		errs []error
	)
	for _, row := range rows {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		res, err := l.reconcileRow(ctx, row)
		if err != nil {
			errs = append(errs, fmt.Errorf("reconcile %s: %w", row.IdempotencyKey, err))
			continue
		}
		if res.Status.Final() && !res.Replayed {
			done = append(done, res)
		}
	}
	return done, errors.Join(errs...)
}

func (l *Ledger) reconcileRow(ctx context.Context, row store.TMSWrite) (Result, error) {
	apiKey, err := l.cfg.KeyResolver(ctx, row.TenantID)
	if err != nil {
		return Result{}, fmt.Errorf("resolve key: %w", err)
	}
	p, err := DecodePayload(Action(row.Action), row.PayloadJSON)
	if err != nil {
		return Result{}, err
	}
	in := Intent{
		TenantID: row.TenantID, TenantFP: row.TenantFP, APIKey: apiKey, ConversationID: row.ConversationID,
		AWB: row.AWB, NDRID: row.NDRID, Action: Action(row.Action), Payload: p, Revision: row.Revision,
		CreatedBy: row.CreatedBy,
	}.normalized()
	if k := in.Key(); k != row.IdempotencyKey {
		// Cannot happen unless canonicalisation changed; the row's key and
		// tag stay authoritative (drive uses them, not the recomputed ones).
		l.log.Warn("reconcile: recomputed key differs from stored key", "key", row.IdempotencyKey)
	}
	expired := l.cfg.Clock.Now().Sub(row.CreatedAt) > l.cfg.ReconcileMaxAge
	deadline := timeNow().Add(l.cfg.ReconcileBudget)
	return l.run(ctx, row, in, tms.P1, deadline, store.ActorSystem, expired)
}
