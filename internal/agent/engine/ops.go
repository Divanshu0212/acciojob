package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

func opsActor(user string) string {
	user = strings.TrimSpace(user)
	if user == "" {
		user = "unknown"
	}
	if strings.HasPrefix(user, "ops:") {
		return user
	}
	return "ops:" + user
}

// Takeover gives the conversation to a human immediately. It deliberately
// does NOT wait for the turn lock: the gateway re-reads ownership (FOR
// SHARE) before every send, so an agent turn in flight cannot send after
// this commits, and SaveConversation never overwrites a human's state.
func (e *Engine) Takeover(ctx context.Context, convID, user string) (store.Conversation, error) {
	actor := opsActor(user)
	c, err := store.SetOwner(ctx, e.st.Pool, convID, store.OwnerHuman, actor, store.StateHuman, e.clock.Now())
	if errors.Is(err, store.ErrNotFound) {
		return store.Conversation{}, ErrNotFound
	}
	if err != nil {
		return store.Conversation{}, err
	}
	if err := e.sched.Cancel(ctx, convID); err != nil {
		e.log.Warn("cancel timers", "err", err)
	}
	if _, err := e.st.Pool.Exec(ctx, `UPDATE conversations SET reminder_at = NULL, handoff_at = NULL WHERE id = $1`, convID); err != nil {
		return store.Conversation{}, err
	}
	c.ReminderAt, c.HandoffAt = nil, nil
	e.appendEvent(ctx, c, actor, "takeover.started", map[string]any{"by": actor}, "")
	e.publishConv(c)
	return c, nil
}

// Handback returns the conversation to the agent (state follows whatever
// is still open: a pending confirm-back or collection).
func (e *Engine) Handback(ctx context.Context, convID, user string) (store.Conversation, error) {
	actor := opsActor(user)
	unlock, err := e.locks.lock(ctx, convID)
	if err != nil {
		return store.Conversation{}, err
	}
	defer unlock()
	t, err := e.load(ctx, convID)
	if err != nil {
		return store.Conversation{}, err
	}
	state := store.StateCollecting
	switch {
	case store.Closed(t.conv.State):
		state = t.conv.State
	case t.slots.AwaitingApproval || t.slots.PendingWriteKey != "":
		state = store.StatePendingTMS
	case t.slots.Proposal != nil:
		state = store.StateConfirming
	case len(t.slots.Written) > 0:
		state = store.StateResolved
	}
	c, err := store.SetOwner(ctx, e.st.Pool, convID, store.OwnerAgent, "", state, e.clock.Now())
	if err != nil {
		return store.Conversation{}, err
	}
	t.conv = c
	t.startState = c.State
	t.conv.ClearFlag(store.FlagNeedsHuman)
	if t.conv.Expected == string(nlu.ExpectNone) && state == store.StateCollecting {
		t.conv.Expected = string(playbookFor(t.conv.ReasonCode).Expected(t.ndr))
	}
	if err := t.persist(); err != nil {
		return store.Conversation{}, err
	}
	e.appendEvent(ctx, t.conv, actor, "takeover.ended", map[string]any{"by": actor, "state": state}, "")
	return t.conv, nil
}

// OpsReply sends a human's free-text reply (promise-guarded, suppression
// checked). Replying takes the conversation over if the agent still owns it.
func (e *Engine) OpsReply(ctx context.Context, convID, user, text string) (store.Message, error) {
	actor := opsActor(user)
	text = strings.TrimSpace(text)
	if text == "" {
		return store.Message{}, fmt.Errorf("%w: empty reply", ErrBadInput)
	}
	c, err := store.GetConversation(ctx, e.st.Pool, convID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Message{}, ErrNotFound
	}
	if err != nil {
		return store.Message{}, err
	}
	if c.Owner != store.OwnerHuman {
		if _, err := e.Takeover(ctx, convID, user); err != nil {
			return store.Message{}, err
		}
	}
	t, err := e.load(ctx, convID)
	if err != nil {
		return store.Message{}, err
	}
	m, err := e.cfg.Gateway.Send(ctx, t.conv, channels.Recipient{PhoneHash: t.phoneHash, Vault: t.vault}, channels.OutMessage{
		Sender: actor, SenderName: strings.TrimPrefix(actor, "ops:"), Text: text, Language: t.lang(),
		ForbiddenPhrases: t.brand.ForbiddenPhrases,
	})
	if err != nil {
		return store.Message{}, err
	}
	_, _ = e.st.Pool.Exec(ctx, `UPDATE conversations SET last_activity_at = $2 WHERE id = $1`, convID, e.clock.Now())
	return m, nil
}

// OpsActionInput is a manual action from the console (through the ledger).
type OpsActionInput struct {
	Action   string // reattempt | address_update (or "address") | prepaid | rto
	Date     string // YYYY-MM-DD
	Slot     string
	Line1    string
	Landmark string
	City     string
	Pincode  string
	Reason   string
	// Override: re-attempt delivery after an RTO this system wrote. Ignored
	// for other actions; without it such a reattempt is refused (ErrTerminal).
	Override bool
}

// OpsActionResult is the ledger result plus the updated conversation.
type OpsActionResult struct {
	Write        writeback.Result
	Conversation store.Conversation
	// Supersedes is the landed action this write replaced ("" = none): the
	// same action (a correction) or "rto" for an overridden RTO.
	Supersedes string
}

// OpsAction writes an ops-chosen outcome through the ledger (lane P1, actor
// ops:<user>). The human is the confirmer. No customer message is sent:
// ops replies themselves.
//
// An ops write is a correction, not a customer amendment: the brand's
// max_amendments does not apply and it does not count towards it. It is
// still exactly-once per intent (superseding a landed write takes the next
// revision, so a new idempotency key; repeating the same correction replays
// it) and still refused after an opt-out, while another write is in flight,
// and after an RTO unless in.Override (reattempt only, RTO written by us).
func (e *Engine) OpsAction(ctx context.Context, convID, user string, in OpsActionInput) (OpsActionResult, error) {
	actor := opsActor(user)
	p := Proposal{Action: in.Action, Date: in.Date, Slot: strings.ToLower(in.Slot), Line1: in.Line1, Landmark: in.Landmark,
		City: in.City, Pincode: in.Pincode, Reason: in.Reason}
	if p.Action == "address" {
		p.Action = ActionAddressUpdate
	}
	switch p.Action {
	case ActionReattempt:
		if _, err := time.Parse("2006-01-02", p.Date); err != nil || !tms.ValidSlot(p.Slot) {
			return OpsActionResult{}, fmt.Errorf("%w: reattempt needs date YYYY-MM-DD and slot", ErrBadAction)
		}
	case ActionAddressUpdate:
		if p.Line1 == "" || !nlu.ValidFormat(p.Pincode) {
			return OpsActionResult{}, fmt.Errorf("%w: address needs line1 and a 6-digit pincode", ErrBadAction)
		}
	case ActionPrepaid:
	case ActionRTO:
		if p.Reason == "" {
			p.Reason = "OPS_CONFIRMED"
		}
	default:
		return OpsActionResult{}, fmt.Errorf("%w: %q", ErrBadAction, in.Action)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cfg.TurnDeadline+10*time.Second)
	defer cancel()
	unlock, err := e.locks.lock(ctx, convID)
	if err != nil {
		return OpsActionResult{}, err
	}
	defer unlock()
	t, err := e.load(ctx, convID)
	if err != nil {
		return OpsActionResult{}, err
	}
	if p.Action == ActionAddressUpdate && p.City == "" {
		if c, ok := nlu.CityForPincode(p.Pincode); ok {
			p.City = c
		} else {
			p.City = t.ndr.City
		}
	}
	revision, supersedes, err := t.opsRevision(p, actor)
	if err != nil {
		return OpsActionResult{}, err
	}
	pol := t.policy()
	pol.OpsCorrection = true
	pol.OverrideRTO = in.Override && p.Action == ActionReattempt
	t.event(actor, "outcome.confirmed", maskedProposal(p), "")
	res, err := t.executeWith(p, writeback.ConfirmHash(p.Payload()), tms.P1, actor, actor, revision, pol)
	if err != nil {
		return OpsActionResult{Conversation: t.conv}, err
	}
	if supersedes != "" && !res.Replayed {
		t.event(actor, "ops.override", map[string]any{"action": p.Action, "supersedes": supersedes, "revision": revision,
			"override_rto": supersedes == ActionRTO, "status": string(res.Status), "payload": maskedProposal(p)}, res.IdempotencyKey)
	}
	// An ops correction never counts as a customer amendment.
	t.slots.Amending = false
	if res.Status.Succeeded() {
		t.landed(p, res, revision)
	} else if res.Status == writeback.StatusPendingReconcile {
		t.slots.PendingWriteKey = res.IdempotencyKey
		t.conv.SetFlag(store.FlagTMSPending)
		t.conv.State = store.StatePendingTMS
		t.setOutcome(outcomeOf(p, OutcomePendingTMS))
	} else {
		t.setOutcome(outcomeOf(p, OutcomeRejected))
	}
	if err := t.persist(); err != nil {
		return OpsActionResult{}, err
	}
	return OpsActionResult{Write: res, Conversation: t.conv, Supersedes: supersedes}, nil
}

// opsRevision picks the revision for an ops write from the ledger: the
// current one for a first write of this action (or a repeat of the exact
// same correction, which the ledger replays), else the next one, so a
// correction is a new intent with a new idempotency key. supersedes names
// the landed action it replaces.
func (t *turn) opsRevision(p Proposal, actor string) (revision int, supersedes string, err error) {
	if _, err := t.client(); err != nil { // resolves t.apiKey (part of the key)
		return 0, "", err
	}
	rows, err := store.ListWritesByAWB(t.ctx, t.e.st.Pool, t.conv.TenantID, t.conv.AWB)
	if err != nil {
		return 0, "", err
	}
	revision = t.conv.Revision
	same, rto := false, false
	for _, r := range rows {
		revision = max(revision, r.Revision)
		landed := r.Status == store.WriteStatusSucceeded || r.Status == store.WriteStatusSucceededReconciled
		if !landed {
			continue
		}
		switch {
		case r.Action == p.Action && (p.Action != ActionReattempt || r.NDRID == t.ndr.NDRID):
			same = true
		case r.Action == ActionRTO && p.Action == ActionReattempt:
			rto = true
		}
	}
	switch {
	case same:
		supersedes = p.Action
	case rto:
		supersedes = ActionRTO
	}
	if !same {
		return revision, supersedes, nil
	}
	key := t.intent(p, revision, actor).Key()
	for _, r := range rows {
		if r.IdempotencyKey == key {
			return revision, supersedes, nil // the same correction again: replay
		}
	}
	return revision + 1, supersedes, nil
}

// Approve executes the write a customer confirmed while the brand is in
// approve_writes (shadow) mode, then tells the customer.
func (e *Engine) Approve(ctx context.Context, convID, user string) (OpsActionResult, error) {
	actor := opsActor(user)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cfg.TurnDeadline+10*time.Second)
	defer cancel()
	unlock, err := e.locks.lock(ctx, convID)
	if err != nil {
		return OpsActionResult{}, err
	}
	defer unlock()
	t, err := e.load(ctx, convID)
	if err != nil {
		return OpsActionResult{}, err
	}
	if !t.slots.AwaitingApproval || t.slots.Proposal == nil {
		return OpsActionResult{Conversation: t.conv}, ErrNoApproval
	}
	p := *t.slots.Proposal
	t.event(actor, "approval.granted", map[string]any{"action": p.Action}, "")
	revision := t.conv.Revision
	if t.slots.Amending {
		revision++
	}
	res, err := t.execute(p, t.slots.ConfirmHash, tms.P1, actor, "agent", revision)
	t.slots.AwaitingApproval = false
	t.conv.ClearFlag(store.FlagAwaitingApproval)
	t.applyResult(p, res, err, revision)
	if err := t.persist(); err != nil {
		return OpsActionResult{}, err
	}
	return OpsActionResult{Write: res, Conversation: t.conv}, nil
}

// HandleReconciled finishes conversations whose PENDING_RECONCILE write the
// reconciler settled: confirmation to the customer, or a handoff.
func (e *Engine) HandleReconciled(ctx context.Context, results []writeback.Result) error {
	var errs []error
	for _, r := range results {
		if r.ConversationID == "" || !r.Status.Final() {
			continue
		}
		if err := e.settle(ctx, r); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) settle(ctx context.Context, r writeback.Result) error {
	unlock, err := e.locks.lock(ctx, r.ConversationID)
	if err != nil {
		return err
	}
	defer unlock()
	t, err := e.load(ctx, r.ConversationID)
	if err != nil {
		return err
	}
	if t.slots.PendingWriteKey != r.IdempotencyKey {
		return nil
	}
	o := decodeOutcome(t.conv.Outcome)
	p := Proposal{Action: o.Action, Date: o.Date, Slot: o.Slot, Line1: o.Line1, Landmark: o.Landmark, City: o.City, Pincode: o.Pincode}
	t.slots.PendingWriteKey = ""
	t.conv.ClearFlag(store.FlagTMSPending)
	switch {
	case r.Status.Succeeded():
		t.landed(p, r, t.conv.Revision)
		if p.Action != ActionOptOut {
			t.say(reply{id: templates.PendingTMSDone})
			t.doneReply(p, r)
		}
	case r.Status == writeback.StatusRejected && r.ValidationError == tms.CodeOptedOut:
		t.conv.State = store.StateOptedOut
		t.conv.SetFlag(store.FlagOptedOut)
	default:
		t.setOutcome(outcomeOf(p, OutcomeRejected))
		t.handoff("reconcile_"+strings.ToLower(string(r.Status)), templates.HandoffHuman)
	}
	return t.persist()
}

// HandoffSummary is the console's handoff card: LLM-written when available
// (masked history only), otherwise a rules summary.
func (e *Engine) HandoffSummary(ctx context.Context, convID string) (Summary, error) {
	t, err := e.load(ctx, convID)
	if err != nil {
		return Summary{}, err
	}
	hist := t.history(10)
	if t.llmEnabled() {
		if budget, ok := t.llmBudget(); ok {
			sctx, cancel := context.WithTimeout(ctx, budget)
			s, u, err := e.llm.Summarize(sctx, SummaryInput{ConversationID: convID, ReasonCode: t.conv.ReasonCode,
				Language: t.replyLanguage(), State: t.conv.State + ", expecting " + t.conv.Expected,
				Blocker: strings.Join(t.conv.Flags, ","), History: hist})
			cancel()
			t.recordLLMCall("summary", u, "", err)
			if err == nil {
				s.Reason, s.CustomerSaid, s.Blocked = t.vault.Unmask(s.Reason), t.vault.Unmask(s.CustomerSaid), t.vault.Unmask(s.Blocked)
				s.SuggestedReply = t.vault.Unmask(s.SuggestedReply)
				return s, nil
			}
		}
	}
	said := ""
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].Role == "customer" {
			said = hist[i].Text
			break
		}
	}
	return Summary{
		Reason:       fmt.Sprintf("%s for %s (COD ₹%d, attempt %d)", t.conv.ReasonCode, t.conv.Brand, t.ndr.CODAmount, t.ndr.AttemptNo),
		CustomerSaid: said,
		Blocked:      fmt.Sprintf("state %s, flags %s", t.conv.State, strings.Join(t.conv.Flags, ", ")),
	}, nil
}
