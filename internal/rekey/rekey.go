// Package rekey moves everything stored under one APP_SECRET to another:
// the encrypted TMS keys in tenants and the phone hashes in
// suppression_list. Cookies and chat links are not stored; they simply stop
// being valid. cmd/rekey is the command.
//
// Phone hashes are one-way, so an opt-out is moved by hashing every phone we
// know (ndr_events) with the old secret and looking it up. A phone-wide
// opt-out whose phone is no longer known cannot be moved: Run then changes
// nothing and says so, because dropping it would let us message somebody who
// said STOP.
package rekey

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/tenants"
)

// ErrBlocked: some rows cannot be moved, nothing was changed.
var ErrBlocked = errors.New("rekey: some rows cannot be moved, nothing was changed")

// Report counts what Run did, or would do in a dry run.
type Report struct {
	Tenants           int // TMS keys re-encrypted
	TenantsDone       int // already under the new secret
	TenantsUnreadable int // open with neither secret
	OptOuts           int // phone hashes replaced
	OptOutsDone       int // already under the new secret
	OptOutsLost       int // phone-wide opt-outs whose phone is unknown
	OptOutsByAWB      int // phone unknown, but the opt-out still holds by AWB
	Applied           bool
}

// Blocked reports whether something could not be moved.
func (r Report) Blocked() bool { return r.TenantsUnreadable > 0 || r.OptOutsLost > 0 }

// Run moves all rows in one transaction. With apply=false it rolls back and
// only reports. It returns ErrBlocked, having changed nothing, when a row
// cannot be moved. Running it twice is harmless.
func Run(ctx context.Context, pool *pgxpool.Pool, oldSecret, newSecret string, apply bool) (Report, error) {
	var rep Report
	if oldSecret == newSecret {
		return rep, errors.New("rekey: the old and the new secret are the same")
	}
	from, err := tenants.NewSealer(oldSecret)
	if err != nil {
		return rep, err
	}
	to, err := tenants.NewSealer(newSecret)
	if err != nil {
		return rep, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return rep, fmt.Errorf("rekey: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// No new tenant or opt-out may slip in under the old secret meanwhile.
	if _, err := tx.Exec(ctx, `LOCK TABLE tenants, suppression_list IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return rep, fmt.Errorf("rekey: lock: %w", err)
	}
	if err := moveTenants(ctx, tx, from, to, &rep); err != nil {
		return rep, err
	}
	if err := moveOptOuts(ctx, tx, oldSecret, newSecret, &rep); err != nil {
		return rep, err
	}
	if rep.Blocked() {
		return rep, ErrBlocked
	}
	if !apply {
		return rep, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return rep, fmt.Errorf("rekey: commit: %w", err)
	}
	rep.Applied = true
	return rep, nil
}

func moveTenants(ctx context.Context, tx pgx.Tx, from, to *tenants.Sealer, rep *Report) error {
	type row struct {
		ID  string
		Enc []byte
	}
	rows, err := tx.Query(ctx, `SELECT id::text, key_enc FROM tenants ORDER BY id`)
	if err != nil {
		return fmt.Errorf("rekey: tenants: %w", err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return fmt.Errorf("rekey: tenants: %w", err)
	}
	for _, t := range all {
		key, err := from.Open(t.Enc)
		if err != nil {
			if _, err := to.Open(t.Enc); err == nil {
				rep.TenantsDone++
			} else {
				rep.TenantsUnreadable++
			}
			continue
		}
		enc, err := to.Seal(key)
		if err != nil {
			return fmt.Errorf("rekey: seal: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE tenants SET key_enc = $2 WHERE id = $1::uuid`, t.ID, enc); err != nil {
			return fmt.Errorf("rekey: tenant %s: %w", t.ID, err)
		}
		rep.Tenants++
	}
	return nil
}

func moveOptOuts(ctx context.Context, tx pgx.Tx, oldSecret, newSecret string, rep *Report) error {
	rows, err := tx.Query(ctx, `SELECT DISTINCT phone FROM ndr_events WHERE coalesce(phone, '') <> ''`)
	if err != nil {
		return fmt.Errorf("rekey: phones: %w", err)
	}
	phones, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("rekey: phones: %w", err)
	}
	moved, current := map[string]string{}, map[string]bool{}
	for _, p := range phones {
		h := safety.PhoneHash(p, newSecret)
		moved[safety.PhoneHash(p, oldSecret)] = h
		current[h] = true
	}
	type row struct {
		ID   int64
		Hash string
		AWB  *string
	}
	rows, err = tx.Query(ctx, `SELECT id, phone_hash, awb FROM suppression_list WHERE phone_hash <> '' ORDER BY id`)
	if err != nil {
		return fmt.Errorf("rekey: opt-outs: %w", err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return fmt.Errorf("rekey: opt-outs: %w", err)
	}
	for _, s := range all {
		h, ok := moved[s.Hash]
		switch {
		case ok:
		case current[s.Hash]:
			rep.OptOutsDone++
			continue
		case s.AWB != nil:
			rep.OptOutsByAWB++
			continue
		default:
			rep.OptOutsLost++
			continue
		}
		// The same person may have said STOP again after the switch: that row
		// already carries the new hash, so the old one is only a duplicate.
		if _, err := tx.Exec(ctx, `DELETE FROM suppression_list o USING suppression_list n
			WHERE o.id = $1 AND n.id <> o.id AND n.phone_hash = $2
			  AND n.tenant_id IS NOT DISTINCT FROM o.tenant_id AND n.awb IS NOT DISTINCT FROM o.awb`, s.ID, h); err != nil {
			return fmt.Errorf("rekey: opt-out %d: %w", s.ID, err)
		}
		if _, err := tx.Exec(ctx, `UPDATE suppression_list SET phone_hash = $2 WHERE id = $1`, s.ID, h); err != nil {
			return fmt.Errorf("rekey: opt-out %d: %w", s.ID, err)
		}
		rep.OptOuts++
	}
	return nil
}
