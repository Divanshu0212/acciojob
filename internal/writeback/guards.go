package writeback

import (
	"context"
	"errors"
	"fmt"
	"slices"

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
	// we do not.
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
	MaxAmendments int
}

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
}

// PriorFromRow converts a ledger row.
func PriorFromRow(w store.TMSWrite) PriorWrite {
	p := PriorWrite{Key: w.IdempotencyKey, Action: Action(w.Action), NDRID: w.NDRID, Revision: w.Revision, Status: w.Status}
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
	if b := st.Baseline; b != nil && blockedByTerminal(in.Action) {
		if b.OptedOut {
			return fmt.Errorf("%w: %w (opted out on the TMS)", ErrTerminal, ErrSuppressed)
		}
		if b.Status == tms.StatusRTOConfirmed {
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
	for _, p := range others {
		if p.Action == ActionRTO && p.landed() {
			return fmt.Errorf("%w: RTO already confirmed", ErrTerminal)
		}
	}
	if in.Action == ActionReattempt {
		n, maxRev := 0, -1
		for _, p := range others {
			if p.Action == ActionReattempt && p.NDRID == in.NDRID && p.landed() {
				n++
				maxRev = max(maxRev, p.Revision)
			}
		}
		if n > 0 {
			if n > st.Policy.maxAmendments() {
				return fmt.Errorf("%w: %d reattempt(s) already scheduled for this NDR", ErrAmendmentLimit, n)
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
