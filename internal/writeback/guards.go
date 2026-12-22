package writeback

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Guard errors. Match with errors.Is. A guard error means nothing was
// recorded and nothing was sent.
var (
	// ErrNotConfirmed: the payload is not the customer's confirmed outcome
	// (no confirm, no write).
	ErrNotConfirmed = errors.New("writeback: payload not confirmed by the customer")
	// ErrSuppressed: the customer opted out (local suppression list, or the
	// TMS said OPTED_OUT). Only an opt_out write is still allowed.
	ErrSuppressed = errors.New("writeback: customer opted out")
	// ErrTerminal: the shipment is terminal for this action (RTO confirmed,
	// or opted out on the TMS). The TMS would accept a reattempt after RTO;
	// we do not, except an ops correction with Policy.OverrideRTO after an
	// RTO we wrote ourselves.
	ErrTerminal = errors.New("writeback: shipment is in a terminal state")
	// ErrAmendmentLimit: a reattempt already landed for this NDR; another
	// one needs a higher revision (customer re-confirmed) and must stay
	// within Policy.MaxAmendments. Hand to ops instead.
	ErrAmendmentLimit = errors.New("writeback: reattempt amendment not allowed")
	// ErrActionNotAllowed: the brand policy does not allow this action.
	ErrActionNotAllowed = errors.New("writeback: action not allowed by brand policy")
	// ErrInFlight: an earlier write for this AWB is still unresolved
	// (PENDING_RECONCILE). Tell the customer we're confirming; retry after
	// the reconciler settles it.
	ErrInFlight = errors.New("writeback: an earlier write for this shipment is still being confirmed")
)

// DefaultMaxAmendments is how many times a landed reattempt may be amended.
const DefaultMaxAmendments = 1

// Policy is the brand's write policy.
type Policy struct {
	// AllowedActions; empty allows all. opt_out is always allowed (legal).
	AllowedActions []Action
	// MaxAmendments: 0 → DefaultMaxAmendments; negative → no amendments.
	// It limits customer-initiated amendments only: landed writes created
	// by ops ("ops:<user>") are not counted.
	MaxAmendments int
	// OpsCorrection marks a console write by an ops user. The customer
	// amendment limit does not apply to it; superseding a landed reattempt
	// still needs a higher revision (a new idempotency key), and opt-out,
	// suppression, in-flight writes and terminal states still block it.
	OpsCorrection bool
	// OverrideRTO (only with OpsCorrection, only for a reattempt) lets ops
	// re-attempt delivery after an RTO that THIS system wrote (a landed rto
	// row in the ledger). An RTO done outside our system still blocks. The
	// console sends it only on an explicit `override: true`, and it is audited.
	OverrideRTO bool
	// OptOutShipmentOnly (OPTOUT_SCOPE=shipment, eval): only an AWB-level
	// suppression row blocks the write; a phone-wide row does not.
	OptOutShipmentOnly bool
}

// IsOpsActor reports whether a created_by / actor value is an ops user.
func IsOpsActor(by string) bool { return strings.HasPrefix(by, "ops:") }

func (p Policy) maxAmendments() int {
	switch {
	case p.MaxAmendments == 0:
		return DefaultMaxAmendments
	case p.MaxAmendments < 0:
		return 0
	}
	return p.MaxAmendments
}

// PriorWrite is the guard's view of an earlier tms_writes row for the AWB.
type PriorWrite struct {
	Key        string
	Action     Action
	NDRID      string
	Revision   int
	Status     string // store.WriteStatus*
	RejectCode string // for REJECTED rows: BAD_DATE, OPTED_OUT, …
	CreatedBy  string // "agent" or "ops:<user>"
}

// PriorFromRow converts a ledger row.
func PriorFromRow(w store.TMSWrite) PriorWrite {
	p := PriorWrite{Key: w.IdempotencyKey, Action: Action(w.Action), NDRID: w.NDRID, Revision: w.Revision, Status: w.Status, CreatedBy: w.CreatedBy}
	if w.Status == store.WriteStatusRejected {
		p.RejectCode = errorCode(w.LastError)
	}
	return p
}

func (p PriorWrite) landed() bool {
	return p.Status == store.WriteStatusSucceeded || p.Status == store.WriteStatusSucceededReconciled
}

func (p PriorWrite) open() bool { return !store.WriteStatusFinal(p.Status) }

// GuardState is everything Guard decides on. It is plain data so the guard
// is unit-testable without a database.
type GuardState struct {
	Intent Intent
	// ConfirmedHash is ConfirmHash(confirmed payload) from the conversation.
	ConfirmedHash string
	// Prior writes for the same tenant+AWB. Rows with the intent's own key
	// are ignored (that is a replay, not a second write).
	Prior []PriorWrite
	// Suppressed: the local suppression list matches this AWB/phone.
	Suppressed bool
	Policy     Policy
	// Baseline is the caller's latest shipment read (ExecOpts.Baseline), if
	// any. It catches terminal states reached outside our system: an RTO
	// confirmed or an opt-out done directly on the TMS.
	Baseline *tms.Shipment
}

// Guard applies the local write policy (§5.2 step 1). nil means the write
// may be recorded and sent.
func Guard(ctx context.Context, st GuardState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	in := st.Intent.normalized()
	if err := in.validate(); err != nil {
		return err
	}
	if err := checkConfirmed(in, st.ConfirmedHash, st.Policy); err != nil {
		return err
	}
	key := in.Key()

	var others []PriorWrite
	for _, p := range st.Prior {
		if p.Key != key {
			others = append(others, p)
		}
	}

	// Opted out on the TMS: nothing more, not even a second opt-out.
	for _, p := range others {
		if (p.Action == ActionOptOut && p.landed()) || (p.Status == store.WriteStatusRejected && p.RejectCode == codeOptedOut) {
			return fmt.Errorf("%w: %w", ErrTerminal, ErrSuppressed)
		}
	}
	if in.Action == ActionOptOut {
		return nil // STOP must always reach the TMS
	}
	ourRTO := false
	for _, p := range others {
		if p.Action == ActionRTO && p.landed() {
			ourRTO = true
		}
	}
	// An explicit ops override of an RTO we wrote ourselves.
	rtoOverride := ourRTO && st.Policy.OpsCorrection && st.Policy.OverrideRTO && in.Action == ActionReattempt
	if b := st.Baseline; b != nil && blockedByTerminal(in.Action) {
		if b.OptedOut {
			return fmt.Errorf("%w: %w (opted out on the TMS)", ErrTerminal, ErrSuppressed)
		}
		if b.Status == tms.StatusRTOConfirmed && !rtoOverride {
			return fmt.Errorf("%w: shipment is RTO_CONFIRMED on the TMS", ErrTerminal)
		}
	}
	if st.Suppressed {
		return ErrSuppressed
	}
	for _, p := range others {
		if p.open() {
			return fmt.Errorf("%w (%s, status %s)", ErrInFlight, p.Action, p.Status)
		}
	}
	if ourRTO && !rtoOverride {
		if st.Policy.OpsCorrection && in.Action == ActionReattempt {
			return fmt.Errorf("%w: RTO already confirmed (an ops reattempt needs override)", ErrTerminal)
		}
		return fmt.Errorf("%w: RTO already confirmed", ErrTerminal)
	}
	if in.Action == ActionReattempt {
		n, customer, maxRev := 0, 0, -1
		for _, p := range others {
			if p.Action == ActionReattempt && p.NDRID == in.NDRID && p.landed() {
				n++
				if !IsOpsActor(p.CreatedBy) {
					customer++
				}
				maxRev = max(maxRev, p.Revision)
			}
		}
		if n > 0 {
			if !st.Policy.OpsCorrection && customer > st.Policy.maxAmendments() {
				return fmt.Errorf("%w: %d reattempt(s) already scheduled for this NDR", ErrAmendmentLimit, customer)
			}
			if in.Revision <= maxRev {
				return fmt.Errorf("%w: amendment needs revision > %d (customer must re-confirm)", ErrAmendmentLimit, maxRev)
			}
		}
	}
	return nil
}

// blockedByTerminal: actions that make no sense once the shipment is going
// back to origin or the customer opted out.
func blockedByTerminal(a Action) bool {
	return a == ActionReattempt || a == ActionAddressUpdate || a == ActionPrepaid
}

// checkConfirmed holds the intent-local checks (also applied on replay).
func checkConfirmed(in Intent, confirmedHash string, pol Policy) error {
	if confirmedHash == "" || confirmedHash != ConfirmHash(in.Payload) {
		return ErrNotConfirmed
	}
	if in.Action != ActionOptOut && len(pol.AllowedActions) > 0 && !slices.Contains(pol.AllowedActions, in.Action) {
		return fmt.Errorf("%w: %s", ErrActionNotAllowed, in.Action)
	}
	return nil
}
