package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/ridernote"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

func ledgerAction(a string) writeback.Action { return writeback.Action(a) }

func (t *turn) policy() writeback.Policy {
	pol := writeback.Policy{MaxAmendments: t.brand.MaxAmendments, OptOutShipmentOnly: !t.optOutScope().PhoneWide()}
	if t.brand.MaxAmendments == 0 {
		pol.MaxAmendments = -1
	}
	for _, a := range t.brand.AllowedActions {
		pol.AllowedActions = append(pol.AllowedActions, ledgerAction(a))
	}
	return pol
}

// optOutScope is how far this conversation's STOP reaches.
func (t *turn) optOutScope() store.OptOutScope {
	return store.ScopeForChannel(t.conv.Channel, t.e.cfg.OptOutScope)
}

func (t *turn) baseline() *tms.Shipment {
	if len(t.conv.Baseline) == 0 {
		return nil
	}
	var sh tms.Shipment
	if json.Unmarshal(t.conv.Baseline, &sh) != nil {
		return nil
	}
	return &sh
}

// writeDeadline is the turn deadline, but never less than 3s from now so a
// write always gets one real chance (it parks as PENDING_RECONCILE after).
func (t *turn) writeDeadline() time.Time {
	if min := time.Now().Add(3 * time.Second); t.deadline.Before(min) {
		return min
	}
	return t.deadline
}

// intent is the ledger intent for proposal p at revision.
func (t *turn) intent(p Proposal, revision int, createdBy string) writeback.Intent {
	return writeback.Intent{
		TenantID: t.conv.TenantID, APIKey: t.apiKey, ConversationID: t.conv.ID, AWB: t.conv.AWB, NDRID: t.ndr.NDRID,
		Action: ledgerAction(p.Action), Payload: p.Payload(), Revision: revision, PhoneHash: t.phoneHash, CreatedBy: createdBy,
	}
}

// execute sends a confirmed proposal through the ledger under the brand's
// (customer) write policy.
func (t *turn) execute(p Proposal, confirmHash string, lane tms.Lane, actor, createdBy string, revision int) (writeback.Result, error) {
	return t.executeWith(p, confirmHash, lane, actor, createdBy, revision, t.policy())
}

func (t *turn) executeWith(p Proposal, confirmHash string, lane tms.Lane, actor, createdBy string, revision int, pol writeback.Policy) (writeback.Result, error) {
	if _, err := t.client(); err != nil {
		return writeback.Result{}, err
	}
	in := t.intent(p, revision, createdBy)
	in.CourierNote = t.courierNote(p, createdBy)
	res, err := t.e.cfg.Ledger.Execute(t.ctx, in, writeback.ExecOpts{
		Lane: lane, Deadline: t.writeDeadline(), ConfirmedHash: confirmHash,
		Policy: pol, Baseline: t.baseline(), Actor: actor,
	})
	if err == nil {
		st := 200
		switch res.Status {
		case writeback.StatusRejected:
			st = 422
		case writeback.StatusFailed, writeback.StatusPendingReconcile:
			st = 0
		case writeback.StatusSucceededReconciled:
			// the trace must not show an answer that never came
			st = 0
			t.check("read_back", true, "the TMS answer was lost: found the write by reading the order back, not sent again")
		}
		t.tmsCall("POST", "/v1/shipments/"+t.conv.AWB+"/"+wirePath(p.Action), st, res.Attempts, res.IdempotencyKey)
	}
	return res, err
}

// ---- the courier's note --------------------------------------------------------

// paymentReadBudget bounds the shipment read that asks whether a payment link
// was paid; without an answer the note says what we last knew.
const paymentReadBudget = 1500 * time.Millisecond

// courierNote is what the courier reads next to write p ("" for the writes
// that have no note). It never fails: a fact that cannot be read is left out.
func (t *turn) courierNote(p Proposal, createdBy string) string {
	var n ridernote.Note
	switch p.Action {
	case ActionReattempt:
		n = ridernote.Reattempt(t.courierFacts(p))
	case ActionRTO:
		n = ridernote.RTO(p.Reason, writeback.IsOpsActor(createdBy))
	default:
		return ""
	}
	if len(n.Omitted) > 0 {
		t.check("courier_note", true, "left out of the courier's note: "+strings.Join(n.Omitted, "; "))
	}
	return n.Text
}

// courierFacts gathers the facts for a re-attempt note from what landed on
// the TMS for this NDR and from what the customer said.
func (t *turn) courierFacts(p Proposal) ridernote.Facts {
	f := ridernote.Facts{Slot: p.Slot, Dispute: t.dispute(), PII: []safety.Seed{{
		Name: t.ndr.CustomerName, Phone: t.ndr.Phone, AddressLine1: t.ndr.Address.Line1, City: t.ndr.City}}}
	if b := t.baseline(); b != nil {
		f.PaymentMode = b.PaymentMode
	}
	rows, err := store.ListWritesByAWB(t.ctx, t.e.st.Pool, t.conv.TenantID, t.conv.AWB)
	if err != nil {
		t.e.log.Warn("courier note: read earlier writes", "conversation_id", t.conv.ID, "err", err)
	}
	for _, r := range rows { // oldest first: the latest write wins
		if r.NDRID != t.ndr.NDRID || !writeback.Status(r.Status).Succeeded() {
			continue
		}
		// Only an address the customer confirmed and the TMS accepted counts.
		if r.Action == ActionAddressUpdate {
			pl, err := writeback.DecodePayload(writeback.ActionAddressUpdate, r.PayloadJSON)
			if a, ok := pl.(writeback.AddressPayload); ok && err == nil {
				f.AddressUpdated, f.Landmark = true, a.Landmark
				f.PII = append(f.PII, safety.Seed{AddressLine1: a.Line1})
			}
		}
		// Writes of this conversation are newer than its baseline read.
		var wr tms.WriteResult
		if r.ConversationID == t.conv.ID && json.Unmarshal(r.ResponseJSON, &wr) == nil && wr.PaymentMode != "" {
			f.PaymentMode = wr.PaymentMode
		}
	}
	if f.PaymentMode == tms.PaymentPrepaidPending {
		// The link may have been paid since: only the TMS can say so.
		if mode, ok := t.paymentMode(); ok {
			f.PaymentMode = mode
		}
	}
	return f
}

// dispute is what the customer said about the last attempt: that nobody
// came, or something else that disputes it ("nobody called", "I was home").
func (t *turn) dispute() ridernote.Dispute {
	if !t.conv.HasFlag(store.FlagGhostAttempt) {
		return ridernote.DisputeNone
	}
	ms, err := store.ListMessages(t.ctx, t.e.st.Pool, t.conv.ID)
	if err != nil {
		t.e.log.Warn("courier note: read messages", "conversation_id", t.conv.ID, "err", err)
	}
	for _, m := range ms {
		if m.Direction == store.DirectionIn && nlu.SaysNobodyCame(m.Text) {
			return ridernote.DisputeNoVisit
		}
	}
	return ridernote.DisputeOther
}

// paymentMode reads the shipment's payment mode from the TMS now.
func (t *turn) paymentMode() (string, bool) {
	c, err := t.client()
	if err != nil {
		return "", false
	}
	// Leave most of the turn's time to the write itself.
	budget := min(paymentReadBudget, time.Until(t.writeDeadline())/3)
	ctx, cancel := context.WithTimeout(t.ctx, budget)
	defer cancel()
	sh, err := c.GetShipment(ctx, tms.P0, t.conv.AWB)
	t.tmsCall("GET", "/v1/shipments/"+t.conv.AWB, statusOf(err), 1, "")
	return sh.PaymentMode, err == nil && sh.PaymentMode != ""
}

func wirePath(action string) string {
	switch action {
	case ActionAddressUpdate:
		return "address"
	case ActionPrepaid:
		return "payment-mode"
	case ActionOptOut:
		return "opt-out"
	}
	return action
}

// write executes the confirmed proposal p (customer said yes) and replies
// by the ledger's outcome, inside this request (§1.3).
func (t *turn) write(p Proposal) {
	if p.Action == ActionReattempt {
		// Time moved on since the read-back: re-validate, never shift.
		if prob := validateProposalDate(t, p); prob {
			return
		}
	}
	if p.Action == ActionAddressUpdate && p.Line1 != t.ndr.Address.Line1 && !nlu.PlausibleLine1(p.Line1) {
		// Defensive: a non-address line1 is never written, even if confirmed.
		t.check("line1_plausible", false, "confirmed line1 is not an address: not written, asking again")
		t.reaskAddress()
		return
	}
	t.setOutcome(outcomeOf(p, OutcomeConfirmed))
	t.event(store.ActorCustomer, "outcome.confirmed", maskedProposal(p), "")
	if t.trace != nil {
		t.trace.Decision = DecisionWrite
	}
	if t.brand.Autonomy == brands.AutonomyApproveWrites || t.brand.Autonomy == brands.AutonomyDraftOnly {
		t.slots.AwaitingApproval = true
		t.conv.SetFlag(store.FlagAwaitingApproval)
		t.conv.State = store.StatePendingTMS
		t.conv.Expected = string(nlu.ExpectNone)
		t.event(store.ActorSystem, "approval.requested", map[string]any{"action": p.Action, "autonomy": t.brand.Autonomy}, "")
		t.say(reply{id: templates.PendingTMS})
		return
	}
	revision := t.conv.Revision
	if t.slots.Amending {
		revision = t.conv.Revision + 1
	}
	t.conv.State = store.StateWriting
	res, err := t.execute(p, t.slots.ConfirmHash, tms.P0, store.ActorAgent, "", revision)
	t.applyResult(p, res, err, revision)
}

func validateProposalDate(t *turn, p Proposal) bool {
	d := p.DateTime()
	if prob := datewinValidate(t, d, p.Slot); prob != nil {
		t.slots.clearProposal()
		t.dateProblem(prob)
		return true
	}
	return false
}

// applyResult maps a ledger outcome to state + reply (§5.2 step 7).
func (t *turn) applyResult(p Proposal, res writeback.Result, err error, revision int) {
	lang := t.lang()
	if err != nil {
		t.check("ledger_guard", false, err.Error())
		switch {
		case errors.Is(err, writeback.ErrSuppressed):
			t.conv.State = store.StateOptedOut
			t.conv.SetFlag(store.FlagOptedOut)
			t.slots.clearProposal()
		case errors.Is(err, writeback.ErrInFlight):
			t.conv.State = store.StatePendingTMS
			t.conv.SetFlag(store.FlagTMSPending)
			t.say(reply{id: templates.PendingTMS})
		case errors.Is(err, writeback.ErrAmendmentLimit), errors.Is(err, writeback.ErrTerminal):
			t.slots.clearProposal()
			t.handoff("ledger_guard", templates.AmendmentLimit)
		default:
			t.slots.clearProposal()
			t.e.log.Error("ledger execute", "conversation_id", t.conv.ID, "err", err)
			t.handoff("write_error", templates.HandoffHuman)
		}
		return
	}
	switch {
	case res.Status.Succeeded():
		t.landed(p, res, revision)
		t.doneReply(p, res)
	case res.Status == writeback.StatusPendingReconcile:
		t.conv.State = store.StatePendingTMS
		t.conv.Expected = string(nlu.ExpectNone)
		t.conv.SetFlag(store.FlagTMSPending)
		t.slots.PendingWriteKey = res.IdempotencyKey
		o := outcomeOf(p, OutcomePendingTMS)
		t.setOutcome(o)
		t.say(reply{id: templates.PendingTMS})
	case res.Status == writeback.StatusRejected:
		t.slots.clearProposal()
		o := outcomeOf(p, OutcomeRejected)
		t.setOutcome(o)
		t.check("tms_validation", false, res.ValidationError)
		switch res.ValidationError {
		case tms.CodeBadDate, tms.CodeBadSlot:
			t.slots.clearDate()
			valid := t.e.rules.ValidDays(t.now)
			days := optionDays(valid)
			var maxDay time.Time
			if len(valid) > 0 {
				maxDay = valid[len(valid)-1].Date
			}
			t.say(reply{id: templates.DateOutOfWindow, vars: templates.Vars{MaxDay: maxDay, Options: days}, chips: dateChips(days, lang)})
			t.collect(nlu.ExpectDateSlot, DecisionAsk)
		case tms.CodeNotServiceable:
			pin := p.Pincode
			t.slots.Pincode, t.slots.PincodeOK = "", ""
			t.say(reply{id: templates.PincodeNotServiceable, vars: templates.Vars{Pincode: pin}, echoes: true, chips: chips(lang, "return", "human")})
			t.collect(nlu.ExpectAddress, DecisionAsk)
		case tms.CodeBadPincode:
			pin := p.Pincode
			t.slots.Pincode, t.slots.PincodeOK = "", ""
			t.say(reply{id: templates.PincodeInvalidFormat, vars: templates.Vars{Pincode: pin}, echoes: true})
			t.collect(nlu.ExpectPincode, DecisionAsk)
		case tms.CodeOptedOut:
			t.conv.State = store.StateOptedOut
			t.conv.SetFlag(store.FlagOptedOut)
			t.conv.Expected = string(nlu.ExpectNone)
		default:
			t.handoff("tms_rejected", templates.HandoffHuman)
		}
	default: // FAILED
		t.slots.clearProposal()
		t.check("tms_write", false, "failed: "+res.LastError)
		t.handoff("write_failed", templates.HandoffHuman)
	}
}

// landed records a write that reached the TMS.
func (t *turn) landed(p Proposal, res writeback.Result, revision int) {
	if t.slots.Amending {
		t.conv.Amendments++
		t.slots.Amending = false
	}
	t.conv.Revision = revision
	t.slots.Written = append(t.slots.Written, p.Action)
	t.slots.clearProposal()
	t.slots.PendingWriteKey = ""
	t.slots.AwaitingApproval = false
	t.conv.ClearFlag(store.FlagTMSPending)
	t.conv.ClearFlag(store.FlagAwaitingApproval)
	o := outcomeOf(p, OutcomeWritten)
	if res.WriteResult != nil && res.WriteResult.PaymentLink != nil {
		o.PaymentLink = *res.WriteResult.PaymentLink
	}
	t.setOutcome(o)
	t.conv.State = store.StateResolved
	t.conv.Expected = string(nlu.ExpectNone)
	now := t.e.clock.Now()
	t.conv.ResolvedAt = &now
	t.conv.Clarifications = 0
	t.cancelTimers()
}

// doneReply tells the customer what was written.
func (t *turn) doneReply(p Proposal, res writeback.Result) {
	lang := t.lang()
	switch p.Action {
	case ActionReattempt:
		id := templates.ReattemptDone // "keep ₹X cash ready"
		if t.prepaid() {
			id = templates.ReattemptDonePrepaid
		}
		t.say(reply{id: id, vars: templates.Vars{Date: p.DateTime(), Slot: p.Slot}})
	case ActionAddressUpdate:
		// No automatic re-attempt write (§17 #2): the courier retries on its
		// next run; a day the customer picks becomes a reattempt write.
		var days []time.Time
		var cs []store.Chip
		if !t.dayKept() { // else that day is offered next, not all of them
			days, cs = dayChips(t.e.rules, t.now, lang, "")
		}
		t.say(reply{id: templates.AddressDone, vars: templates.Vars{Line1: p.Line1, Landmark: p.Landmark, City: p.City, Pincode: p.Pincode, Options: days},
			echoes: true, chips: cs})
		t.conv.Expected = string(nlu.ExpectDateSlot)
		t.offerKeptDay()
	case ActionPrepaid:
		link := ""
		if res.WriteResult != nil && res.WriteResult.PaymentLink != nil {
			link = *res.WriteResult.PaymentLink
		}
		if link == "" {
			if sh, err := t.shipment(); err == nil && sh.PaymentLink != nil {
				link = *sh.PaymentLink
			}
		}
		var card *store.Card
		if link != "" {
			card = &store.Card{Type: "payment_link", URL: link, AmountINR: t.ndr.CODAmount}
			o := decodeOutcome(t.conv.Outcome)
			o.PaymentLink = link
			t.setOutcome(o)
		}
		t.say(reply{id: templates.PrepaidDone, vars: templates.Vars{PaymentLink: link}, card: card})
	case ActionRTO:
		t.say(reply{id: templates.RTODone})
	}
}

// prepaid reports whether the order was switched to online payment in this
// conversation (a landed prepaid write): later messages must not ask for cash.
func (t *turn) prepaid() bool {
	return contains(t.slots.Written, ActionPrepaid)
}

func decodeOutcome(raw json.RawMessage) Outcome {
	var o Outcome
	_ = json.Unmarshal(raw, &o)
	return o
}

// optOut is the STOP flow: ledger opt-out write (idempotent), suppression
// row, one acknowledgement, every timer cancelled.
func (t *turn) optOut() {
	t.trace.Decision = DecisionClose
	t.slots.clearProposal()
	t.cancelTimers()
	t.conv.State = store.StateOptedOut
	t.conv.Expected = string(nlu.ExpectNone)
	t.conv.ClosedReason = "opted_out"
	t.conv.SetFlag(store.FlagOptedOut)
	t.conv.ClearFlag(store.FlagNeedsHuman)

	p := Proposal{Action: ActionOptOut}
	res, err := t.execute(p, writeback.ConfirmHash(p.Payload()), tms.P0, store.ActorAgent, "", 0)
	switch {
	case err != nil:
		t.check("opt_out_write", false, err.Error())
	case res.Status.Succeeded():
		t.check("opt_out_write", true, string(res.Status))
		t.slots.Written = append(t.slots.Written, ActionOptOut)
		t.setOutcome(Outcome{Action: ActionOptOut, Status: OutcomeWritten})
	default:
		t.check("opt_out_write", false, string(res.Status)+" "+res.LastError)
		t.setOutcome(Outcome{Action: ActionOptOut, Status: OutcomePendingTMS})
	}
	// Suppress locally whatever the TMS said: legal says stop now.
	ctx := context.WithoutCancel(t.ctx)
	now := t.e.clock.Now()
	if t.phoneHash != "" && t.optOutScope().PhoneWide() {
		if err := store.Suppress(ctx, t.e.st.Pool, t.conv.TenantID, t.phoneHash, "", "stop", now); err != nil {
			t.e.log.Error("suppress phone", "conversation_id", t.conv.ID, "err", err)
		}
	}
	if err := store.Suppress(ctx, t.e.st.Pool, t.conv.TenantID, t.phoneHash, t.conv.AWB, "stop", now); err != nil {
		t.e.log.Error("suppress awb", "conversation_id", t.conv.ID, "err", err)
	}
	t.event(store.ActorCustomer, "opted_out", map[string]any{"tms_status": string(res.Status)}, res.IdempotencyKey)
	if !t.slots.OptOutAckSent {
		t.slots.OptOutAckSent = true
		t.say(reply{id: templates.OptoutAck, final: true})
	}
}
