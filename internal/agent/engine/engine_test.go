package engine_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

func templatesOf(st enginetest.State) []string {
	var out []string
	for _, m := range st.Messages {
		if m.Direction == "out" {
			out = append(out, m.TemplateID)
		}
	}
	return out
}

func setBrand(t *testing.T, h *enginetest.Harness, brand string, mut func(*brands.Config)) {
	t.Helper()
	c, err := h.Brands.Get(t.Context(), brand)
	require.NoError(t, err)
	mut(&c)
	_, err = h.Brands.Put(t.Context(), c, "test")
	require.NoError(t, err)
}

// An agent turn in flight while a human takes over must not send anything
// after the takeover commits.
func TestTakeoverRace(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{Faults: tmsfake.Faults{Latency: 400 * time.Millisecond, WritesOnly: true}})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	require.NotEmpty(t, h.Send(id, "tomorrow evening"))

	var replies []enginetest.Msg
	var wg sync.WaitGroup
	before := h.Fake.Chaos().Stats().Eligible
	wg.Add(1)
	go func() {
		defer wg.Done()
		replies = h.Send(id, "Yes")
	}()
	// Take over while the write POST is in flight at the (slow) TMS.
	require.Eventually(t, func() bool { return h.Fake.Chaos().Stats().Eligible > before }, 5*time.Second, time.Millisecond)
	c, err := h.Engine.Takeover(t.Context(), id, "fatima")
	require.NoError(t, err)
	assert.Equal(t, store.OwnerHuman, c.Owner)
	wg.Wait()

	assert.Empty(t, replies, "no agent message after takeover")
	st := h.Get(id)
	assert.Equal(t, "HUMAN", st.State, "the finishing turn must not undo the takeover")
	assert.Equal(t, store.OwnerHuman, st.Owner)
	assert.NotContains(t, templatesOf(st), "REATTEMPT_DONE")
	// The write itself was already confirmed by the customer and lands once.
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))

	// A human-owned conversation stores customer messages, never answers.
	assert.Empty(t, h.Send(id, "hello?"))
	// Ops replies go out; hand back resumes the agent.
	m, err := h.Engine.OpsReply(t.Context(), id, "fatima", "Hi, I have updated your delivery.")
	require.NoError(t, err)
	assert.Equal(t, "ops:fatima", m.Sender)
	_, err = h.Engine.OpsReply(t.Context(), id, "fatima", "We will give you a 20% discount")
	require.ErrorIs(t, err, channels.ErrPromise, "ops replies are promise-guarded too")
	c, err = h.Engine.Handback(t.Context(), id, "fatima")
	require.NoError(t, err)
	assert.Equal(t, store.OwnerAgent, c.Owner)
	assert.Equal(t, "RESOLVED", c.State)
}

func TestSundayAndWindow(t *testing.T) {
	friday := time.Date(2026, 12, 25, 10, 0, 0, 0, clock.IST)
	h := enginetest.New(t, enginetest.Options{Now: friday})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, opener := h.Start(n.AWB)
	assert.NotContains(t, opener[0].Text, "Sun,", "no Sunday chip")

	r := h.Send(id, "day after tomorrow evening") // Sunday 27 Dec
	require.Len(t, r, 1)
	assert.Contains(t, r[0].Text, "Sunday")
	assert.Contains(t, r[0].Text, "Mon, 28 Dec")
	assert.Zero(t, h.WriteEvents(n.AWB), "never shift silently")

	r = h.Send(id, "next week")
	require.Len(t, r, 1)
	assert.Contains(t, r[0].Text, "latest day")
	assert.Zero(t, h.WriteEvents(n.AWB))

	r = h.Send(id, "tomorrow evening")
	assert.Contains(t, r[0].Text, "Sat, 26 Dec")
	h.Send(id, "yes")
	sh, _ := h.Fake.Shipment(n.AWB)
	require.NotNil(t, sh.NextAttempt)
	assert.Equal(t, "2026-12-26", sh.NextAttempt.Date)
}

func TestSlotPassed(t *testing.T) {
	late := time.Date(2026, 12, 22, 17, 0, 0, 0, clock.IST)
	h := enginetest.New(t, enginetest.Options{Now: late})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	r := h.Send(id, "today morning")
	require.Len(t, r, 1)
	assert.Equal(t, "PROPOSE_SLOT_OVER", lastTemplate(h.Get(id)))
	assert.Contains(t, r[0].Text, "Tue, 22 Dec, in the evening", "evening is still open today")
	assert.Zero(t, h.WriteEvents(n.AWB))
	h.Send(id, "Yes")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
}

// One amendment (revision+1, re-confirmed) then AMENDMENT_LIMIT + handoff.
func TestAmendmentThenLimit(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow morning")
	h.Send(id, "yes")
	require.Equal(t, "RESOLVED", h.Get(id).State)

	r := h.Send(id, "Actually change it to day after tomorrow afternoon")
	require.Len(t, r, 1)
	assert.Contains(t, r[0].Text, "Thu, 24 Dec")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled), "no write before re-confirm")
	h.Send(id, "yes")
	sh, _ := h.Fake.Shipment(n.AWB)
	assert.Equal(t, tms.NextAttempt{Date: "2026-12-24", Slot: "afternoon"}, *sh.NextAttempt)
	assert.Equal(t, 2, h.Events(n.AWB, tms.EventReattemptScheduled))

	r = h.Send(id, "sorry, make it tomorrow evening")
	require.Len(t, r, 1)
	st := h.Get(id)
	assert.Equal(t, "AMENDMENT_LIMIT", st.Messages[len(st.Messages)-1].TemplateID)
	assert.Equal(t, "HUMAN", st.State)
	assert.Contains(t, st.Flags, store.FlagNeedsHuman)
	assert.Equal(t, 2, h.Events(n.AWB, tms.EventReattemptScheduled))
}

func TestApproveWrites(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	setBrand(t, h, n.Brand, func(c *brands.Config) { c.Autonomy = brands.AutonomyApproveWrites })
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow evening")
	r := h.Send(id, "yes")
	require.Len(t, r, 1)
	st := h.Get(id)
	assert.Equal(t, "PENDING_TMS", st.State)
	assert.Contains(t, st.Flags, store.FlagAwaitingApproval)
	assert.Zero(t, h.WriteEvents(n.AWB), "shadow mode: no write before approval")

	res, err := h.Engine.Approve(t.Context(), id, "ritu")
	require.NoError(t, err)
	assert.True(t, res.Write.Status.Succeeded())
	st = h.Get(id)
	assert.Equal(t, "RESOLVED", st.State)
	assert.NotContains(t, st.Flags, store.FlagAwaitingApproval)
	assert.Contains(t, templatesOf(st), "REATTEMPT_DONE")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
	_, err = h.Engine.Approve(t.Context(), id, "ritu")
	assert.ErrorIs(t, err, engine.ErrNoApproval)
}

func TestDraftOnlyAndKillSwitch(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	setBrand(t, h, n.Brand, func(c *brands.Config) { c.Autonomy = brands.AutonomyDraftOnly })
	id, msgs := h.Start(n.AWB)
	assert.Empty(t, msgs, "draft_only sends nothing")
	var drafts int
	require.NoError(t, h.Pool.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE conversation_id = $1 AND status = 'draft'`, id).Scan(&drafts))
	assert.Equal(t, 1, drafts)

	setBrand(t, h, n.Brand, func(c *brands.Config) { c.Autonomy = brands.AutonomyAuto })
	live := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	lid, msgs := h.Start(live.AWB)
	require.NotEmpty(t, msgs)

	s := store.DefaultSettings()
	s.KilledBrands = []string{live.Brand}
	require.NoError(t, store.SetSettings(t.Context(), h.Pool, s, "ritu", h.Clock.Now()))
	assert.Empty(t, h.Send(lid, "tomorrow evening"), "kill switch: no agent messages")
	st := h.Get(lid)
	assert.Equal(t, "HANDED_TO_OPS", st.State)
	assert.Contains(t, st.Flags, store.FlagNeedsHuman)

	k := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	kid, msgs := h.Start(k.AWB)
	assert.Empty(t, msgs)
	assert.Equal(t, "QUEUED", h.Get(kid).State)
}

func TestHighValueRefusalAndHandoffs(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerRefused, "en")
	setBrand(t, h, n.Brand, func(c *brands.Config) { lim := 1; c.EscalateIfCODAbove = &lim })
	id, _ := h.Start(n.AWB)
	r := h.Send(id, "I never ordered this, cancel it")
	require.Len(t, r, 1)
	st := h.Get(id)
	assert.Equal(t, "HUMAN", st.State)
	assert.Contains(t, st.Flags, store.FlagHighValue)
	assert.Zero(t, h.WriteEvents(n.AWB))

	// Asking for a human: flag, owner stays agent.
	m := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	mid, _ := h.Start(m.AWB)
	h.Send(mid, "I want to talk to a human")
	st = h.Get(mid)
	assert.Equal(t, "HUMAN", st.State)
	assert.Equal(t, store.OwnerAgent, st.Owner)
	assert.Contains(t, st.Flags, store.FlagNeedsHuman)

	// Off-topic three times in a row: redirect, redirect, handoff.
	o := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	oid, _ := h.Start(o.AWB)
	assert.Len(t, h.Send(oid, "Who won the cricket match?"), 2, "redirect + pending question")
	assert.Len(t, h.Send(oid, "Can you recommend a good phone?"), 2)
	h.Send(oid, "What is the weather like today?")
	st = h.Get(oid)
	assert.Equal(t, "HUMAN", st.State)
	assert.Zero(t, h.WriteEvents(o.AWB))
}

func TestGhostDispute(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	r := h.Send(id, "Nobody came to my house today")
	require.Len(t, r, 1)
	assert.Contains(t, r[0].Text, "sorry")
	st := h.Get(id)
	assert.Contains(t, st.Flags, store.FlagGhostAttempt)
	h.Send(id, "tomorrow evening")
	h.Send(id, "yes")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
}

func TestAlreadyRTOAtStart(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerRefused, "en")
	_, err := h.Registry.Get(h.Tenant.APIKey).ConfirmRTO(t.Context(), tms.P0, n.AWB, tms.RTOReq{Reason: "test"}, "k-1")
	require.NoError(t, err)
	id, msgs := h.Start(n.AWB)
	require.Len(t, msgs, 1)
	assert.Equal(t, "CLOSED", h.Get(id).State)
	assert.Empty(t, h.Send(id, "please deliver tomorrow"), "followup only once")
	assert.Equal(t, 1, h.WriteEvents(n.AWB))
}

// The TMS refuses every write until the deadline: PENDING_TMS, then the
// reconciler lands it and the customer gets the confirmation.
func TestPendingThenReconciled(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{TurnDeadline: time.Second, Faults: tmsfake.Faults{P500: 1, WritesOnly: true}})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow evening")
	r := h.Send(id, "yes")
	require.Len(t, r, 1)
	st := h.Get(id)
	require.Equal(t, "PENDING_TMS", st.State)
	assert.Contains(t, st.Flags, store.FlagTMSPending)
	assert.Zero(t, h.WriteEvents(n.AWB))

	h.Fake.Chaos().Set(tmsfake.Faults{})
	done, err := h.Ledger.ReconcilePending(t.Context(), 10)
	require.NoError(t, err)
	require.Len(t, done, 1)
	require.NoError(t, h.Engine.HandleReconciled(t.Context(), done))
	st = h.Get(id)
	assert.Equal(t, "RESOLVED", st.State)
	assert.NotContains(t, st.Flags, store.FlagTMSPending)
	tpls := templatesOf(st)
	assert.Contains(t, tpls, "PENDING_TMS_DONE")
	assert.Contains(t, tpls, "REATTEMPT_DONE")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
}

func TestOpsActionThroughLedger(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonAddressIssue, "en")
	id, _ := h.Start(n.AWB)
	_, err := h.Engine.Takeover(t.Context(), id, "fatima")
	require.NoError(t, err)
	res, err := h.Engine.OpsAction(t.Context(), id, "fatima", engine.OpsActionInput{Action: "address", Line1: "9, Test Lane", Pincode: "560034"})
	require.NoError(t, err)
	assert.True(t, res.Write.Status.Succeeded())
	sh, _ := h.Fake.Shipment(n.AWB)
	assert.Equal(t, "Bengaluru", sh.Address.City)
	var by string
	require.NoError(t, h.Pool.QueryRow(t.Context(), `SELECT created_by FROM tms_writes WHERE conversation_id = $1`, id).Scan(&by))
	assert.Equal(t, "ops:fatima", by)
	_, err = h.Engine.OpsAction(t.Context(), id, "fatima", engine.OpsActionInput{Action: "refund"})
	assert.ErrorIs(t, err, engine.ErrBadAction)
}

// Not serviceable pincode: say so and ask again, no write.
func TestPincodeNotServiceable(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonAddressIssue, "en")
	id, _ := h.Start(n.AWB)
	r := h.Send(id, "Address: 4, River Road, near Old Mill, pincode 999999")
	require.NotEmpty(t, r)
	assert.Contains(t, r[0].Text, "999999")
	assert.Zero(t, h.WriteEvents(n.AWB))
	r = h.Send(id, "ok use 560034")
	require.NotEmpty(t, r)
	assert.Contains(t, r[0].Text, "4, River Road")
	h.Send(id, "yes")
	sh, _ := h.Fake.Shipment(n.AWB)
	assert.Equal(t, "560034", sh.Address.Pincode)
}

func TestBrokerEvents(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ch := h.Broker.Subscribe(ctx, nil)
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	h.Start(n.AWB)
	seen := map[string]bool{}
	timeout := time.After(2 * time.Second)
	for len(seen) < 3 {
		select {
		case e := <-ch:
			seen[e.Type] = true
		case <-timeout:
			t.Fatalf("events seen: %v", seen)
		}
	}
	assert.True(t, seen[channels.EventConversationUpdated] && seen[channels.EventMessageCreated] && seen[channels.EventTimelineAppended])
}

// The Decision Trace is stored per customer turn, masked.
func TestDecisionTrace(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow evening")
	h.Send(id, "yes")
	v, err := h.Engine.View(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, v.Trace, 2)
	var t0, t1 engine.TraceStep
	require.NoError(t, json.Unmarshal(v.Trace[0], &t0))
	require.NoError(t, json.Unmarshal(v.Trace[1], &t1))
	assert.Equal(t, "CONFIRM", t0.Decision)
	assert.Equal(t, "2026-12-23", t0.Rules.Date)
	assert.Equal(t, "WRITE", t1.Decision)
	require.Len(t, t1.TMSCalls, 1)
	assert.True(t, strings.HasPrefix(t1.TMSCalls[0].IdempotencyKey, "ndr-"))
	for _, tr := range v.Trace {
		assert.False(t, strings.Contains(string(tr), n.Customer.Phone))
	}
	_ = writeback.StatusSucceeded
}

// A null preferred language opens in English plus a native-script hint by
// pincode state (§5.4).
func TestLangHintForNullLanguage(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	c := h.Registry.Get(h.Tenant.APIKey)
	for range 20 {
		for _, awb := range h.Fake.AWBs(h.Tenant.APIKey) {
			n, err := c.GetNDRByAWB(t.Context(), tms.P0, awb)
			require.NoError(t, err)
			if n.Customer.PreferredLanguage != nil {
				continue
			}
			_, msgs := h.Start(awb)
			require.Len(t, msgs, 1)
			lines := strings.Split(msgs[0].Text, "\n")
			switch n.Address.Pincode[0] {
			case '6':
				assert.Equal(t, "tamil", enginetest.Script(lines[len(lines)-1]))
			case '1', '2', '8':
				assert.Equal(t, "devanagari", enginetest.Script(lines[len(lines)-1]))
			default:
				assert.Equal(t, "latin", enginetest.Script(msgs[0].Text))
			}
			return
		}
		h.FreshTenant()
		c = h.Registry.Get(h.Tenant.APIKey)
	}
	t.Skip("no NDR with a null preferred language generated")
}
