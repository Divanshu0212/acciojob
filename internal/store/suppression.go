package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/safety"
)

// OptOutScope is how far a STOP reaches (OPTOUT_SCOPE). Suppression is
// always within one tenant: a row never blocks another tenant's shipments.
type OptOutScope string

// Opt-out scopes.
const (
	// OptOutPhone: STOP suppresses every shipment of that phone in the
	// tenant (production channels; the default).
	OptOutPhone OptOutScope = "phone"
	// OptOutShipment: STOP suppresses only that AWB, like the TMS's own
	// shipment-level opted_out flag. Phone-wide rows are ignored. Eval
	// conversations always use it (the sandbox gives every NDR one phone).
	OptOutShipment OptOutScope = "shipment"
)

// ChannelEval is the grader-driven synthetic channel.
const ChannelEval = "eval"

// ParseOptOutScope parses OPTOUT_SCOPE ("" → phone).
func ParseOptOutScope(s string) (OptOutScope, error) {
	switch OptOutScope(strings.ToLower(strings.TrimSpace(s))) {
	case "", OptOutPhone:
		return OptOutPhone, nil
	case OptOutShipment:
		return OptOutShipment, nil
	}
	return "", fmt.Errorf("store: unknown opt-out scope %q (phone | shipment)", s)
}

// ScopeForChannel is the scope a conversation on channel uses: eval is
// always shipment-scoped; others use def ("" → phone).
func ScopeForChannel(channel string, def OptOutScope) OptOutScope {
	if channel == ChannelEval {
		return OptOutShipment
	}
	if def == "" {
		return OptOutPhone
	}
	return def
}

// PhoneWide reports whether STOP suppresses the whole phone.
func (s OptOutScope) PhoneWide() bool { return s != OptOutShipment }

// ErrNoTenant: a suppression check without a tenant (fails closed).
var ErrNoTenant = errors.New("store: suppression check needs a tenant")

// Suppress records an opt-out for (tenant, phone hash, awb). awb "" means
// every shipment for that phone in the tenant. Idempotent.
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

// IsSuppressed reports whether, within tenantID, the AWB is suppressed (by
// any phone hash: the ledger may record an AWB-only row with an empty hash)
// or, in phone scope, the phone is suppressed phone-wide. It never matches
// another tenant's rows. An empty tenantID is an error (fail closed).
func IsSuppressed(ctx context.Context, q DBTX, tenantID, phoneHash, awb string, scope OptOutScope) (bool, error) {
	if tenantID == "" {
		return true, ErrNoTenant
	}
	var ok bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM suppression_list
			WHERE tenant_id = $1::uuid
			  AND (($4 AND $2 <> '' AND phone_hash = $2 AND awb IS NULL)
			    OR ($3 <> '' AND awb = $3)))`, tenantID, phoneHash, awb, scope.PhoneWide()).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("store: suppression check: %w", err)
	}
	return ok, nil
}

// Suppressor adapts the suppression_list table to safety.Suppressor for one
// tenant and scope.
type Suppressor struct {
	DB       DBTX
	TenantID string
	Scope    OptOutScope
}

// IsSuppressed implements safety.Suppressor.
func (s Suppressor) IsSuppressed(ctx context.Context, phoneHash, awb string) (bool, error) {
	return IsSuppressed(ctx, s.DB, s.TenantID, phoneHash, awb, s.Scope)
}

var _ safety.Suppressor = Suppressor{}
