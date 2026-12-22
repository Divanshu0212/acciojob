package writeback_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

func baseIntent(p writeback.Payload) writeback.Intent {
	return writeback.Intent{TenantID: "t1", TenantFP: "fp1", ConversationID: "c1", AWB: "AWB1", NDRID: "N1",
		Action: p.Action(), Payload: p}
}

func guard(in writeback.Intent, prior ...writeback.PriorWrite) error {
	return writeback.Guard(context.Background(), writeback.GuardState{Intent: in, ConfirmedHash: writeback.ConfirmHash(in.Payload), Prior: prior})
}

func TestGuardUnit(t *testing.T) {
	re := baseIntent(reattempt(goodDate, "morning"))
	landed := func(a writeback.Action, rev int) writeback.PriorWrite {
		return writeback.PriorWrite{Key: "k-" + string(a), Action: a, NDRID: "N1", Revision: rev, Status: store.WriteStatusSucceeded}
	}

	assert.NoError(t, guard(re))
	assert.ErrorIs(t, writeback.Guard(context.Background(), writeback.GuardState{Intent: re}), writeback.ErrNotConfirmed)
	assert.ErrorIs(t, writeback.Guard(context.Background(), writeback.GuardState{Intent: re,
		ConfirmedHash: writeback.ConfirmHash(reattempt(goodDate, "evening"))}), writeback.ErrNotConfirmed)

	assert.ErrorIs(t, guard(re, landed(writeback.ActionRTO, 0)), writeback.ErrTerminal)
	addr := baseIntent(writeback.AddressPayload{Line1: "x", City: "y", Pincode: "411001"})
	assert.ErrorIs(t, guard(addr, landed(writeback.ActionRTO, 0)), writeback.ErrTerminal)
	assert.NoError(t, guard(baseIntent(writeback.OptOutPayload{}), landed(writeback.ActionRTO, 0)), "STOP after RTO is fine")

	oo := landed(writeback.ActionOptOut, 0)
	for _, p := range []writeback.Payload{reattempt(goodDate, "morning"), writeback.PrepaidPayload{}, writeback.RTOPayload{}, writeback.OptOutPayload{}} {
		assert.ErrorIs(t, guard(baseIntent(p), oo), writeback.ErrTerminal, "%T after opt-out", p)
	}
	rejectedOO := writeback.PriorWrite{Key: "k9", Action: writeback.ActionPrepaid, Status: store.WriteStatusRejected, RejectCode: tms.CodeOptedOut}
	assert.ErrorIs(t, guard(re, rejectedOO), writeback.ErrSuppressed)

	// Amendments.
	assert.ErrorIs(t, guard(re, landed(writeback.ActionReattempt, 0)), writeback.ErrAmendmentLimit)
	am := re
	am.Payload, am.Revision = reattempt("2026-12-24", "evening"), 1
	assert.NoError(t, guard(am, landed(writeback.ActionReattempt, 0)))
	am2 := am
	am2.Revision = 2
	second := landed(writeback.ActionReattempt, 1)
	second.Key = "k-second"
	assert.ErrorIs(t, guard(am2, landed(writeback.ActionReattempt, 0), second), writeback.ErrAmendmentLimit)
	assert.ErrorIs(t, writeback.Guard(context.Background(), writeback.GuardState{Intent: am, ConfirmedHash: writeback.ConfirmHash(am.Payload),
		Prior: []writeback.PriorWrite{landed(writeback.ActionReattempt, 0)}, Policy: writeback.Policy{MaxAmendments: -1}}), writeback.ErrAmendmentLimit)
	// Ops corrections: no amendment limit, still a higher revision.
	ops := func(in writeback.Intent, pol writeback.Policy, prior ...writeback.PriorWrite) error {
		pol.OpsCorrection = true
		return writeback.Guard(context.Background(), writeback.GuardState{Intent: in, ConfirmedHash: writeback.ConfirmHash(in.Payload), Prior: prior, Policy: pol})
	}
	assert.NoError(t, ops(am2, writeback.Policy{}, landed(writeback.ActionReattempt, 0), second), "ops beats the customer limit")
	assert.NoError(t, ops(am2, writeback.Policy{MaxAmendments: -1}, landed(writeback.ActionReattempt, 0), second))
	assert.ErrorIs(t, ops(am, writeback.Policy{}, landed(writeback.ActionReattempt, 0), second), writeback.ErrAmendmentLimit, "still needs a new revision")
	opsRow := landed(writeback.ActionReattempt, 1)
	opsRow.Key, opsRow.CreatedBy = "k-ops", "ops:fatima"
	assert.NoError(t, guard(am2, landed(writeback.ActionReattempt, 0), opsRow), "ops writes do not use up customer amendments")
	// RTO override: only an RTO we wrote, only with OverrideRTO, never after opt-out.
	rto := landed(writeback.ActionRTO, 0)
	assert.ErrorIs(t, ops(re, writeback.Policy{}, rto), writeback.ErrTerminal)
	assert.NoError(t, ops(re, writeback.Policy{OverrideRTO: true}, rto))
	assert.ErrorIs(t, guard(re, rto), writeback.ErrTerminal, "override is ops-only")
	assert.ErrorIs(t, ops(addr, writeback.Policy{OverrideRTO: true}, rto), writeback.ErrTerminal, "reattempt only")
	assert.ErrorIs(t, ops(re, writeback.Policy{OverrideRTO: true}, rto, oo), writeback.ErrTerminal, "opt-out wins")
	extRTO := &tms.Shipment{Status: tms.StatusRTOConfirmed}
	assert.ErrorIs(t, writeback.Guard(context.Background(), writeback.GuardState{Intent: re, ConfirmedHash: writeback.ConfirmHash(re.Payload),
		Baseline: extRTO, Policy: writeback.Policy{OpsCorrection: true, OverrideRTO: true}}), writeback.ErrTerminal, "an RTO outside our system blocks")
	assert.NoError(t, writeback.Guard(context.Background(), writeback.GuardState{Intent: re, ConfirmedHash: writeback.ConfirmHash(re.Payload),
		Prior: []writeback.PriorWrite{rto}, Baseline: extRTO, Policy: writeback.Policy{OpsCorrection: true, OverrideRTO: true}}))
	otherNDR := landed(writeback.ActionReattempt, 0)
	otherNDR.NDRID = "N0"
	assert.NoError(t, guard(re, otherNDR), "a new NDR gets a fresh reattempt")
	rejected := writeback.PriorWrite{Key: "kr", Action: writeback.ActionReattempt, NDRID: "N1", Status: store.WriteStatusRejected, RejectCode: "BAD_DATE"}
	assert.NoError(t, guard(re, rejected), "a rejected write did not land")

	// The intent's own row is a replay, not a prior write.
	self := landed(writeback.ActionReattempt, 0)
	self.Key = re.Key()
	assert.NoError(t, guard(re, self))

	// In flight.
	pending := writeback.PriorWrite{Key: "kp", Action: writeback.ActionAddressUpdate, Status: store.WriteStatusPendingReconcile}
	assert.ErrorIs(t, guard(re, pending), writeback.ErrInFlight)
	assert.NoError(t, guard(baseIntent(writeback.OptOutPayload{}), pending))

	// Suppression and policy.
	err := writeback.Guard(context.Background(), writeback.GuardState{Intent: re, ConfirmedHash: writeback.ConfirmHash(re.Payload), Suppressed: true})
	assert.ErrorIs(t, err, writeback.ErrSuppressed)
	err = writeback.Guard(context.Background(), writeback.GuardState{Intent: baseIntent(writeback.OptOutPayload{}),
		ConfirmedHash: writeback.ConfirmHash(writeback.OptOutPayload{}), Suppressed: true})
	assert.NoError(t, err, "local STOP still reaches the TMS")
	err = writeback.Guard(context.Background(), writeback.GuardState{Intent: re, ConfirmedHash: writeback.ConfirmHash(re.Payload),
		Policy: writeback.Policy{AllowedActions: []writeback.Action{writeback.ActionRTO}}})
	assert.ErrorIs(t, err, writeback.ErrActionNotAllowed)

	// Malformed.
	bad := re
	bad.Payload = reattempt("23-12-2026", "morning")
	assert.ErrorIs(t, guard(bad), writeback.ErrInvalidIntent)
	bad = re
	bad.Payload = reattempt(goodDate, "night")
	assert.ErrorIs(t, guard(bad), writeback.ErrInvalidIntent)
	bad = re
	bad.Action = writeback.ActionRTO
	assert.ErrorIs(t, guard(bad), writeback.ErrInvalidIntent)
}

func TestIdempotencyKey(t *testing.T) {
	in := baseIntent(reattempt(goodDate, "morning"))
	k := in.Key()
	require.True(t, strings.HasPrefix(k, "ndr-"))
	assert.Len(t, k, 36)
	assert.Equal(t, k, baseIntent(reattempt(" "+goodDate+" ", "MORNING")).Key(), "normalized")

	variants := []writeback.Intent{}
	v := in
	v.AWB = "AWB2"
	variants = append(variants, v)
	v = in
	v.NDRID = "N2"
	variants = append(variants, v)
	v = in
	v.TenantFP = "fp2"
	variants = append(variants, v)
	v = in
	v.Revision = 1
	variants = append(variants, v)
	v = in
	v.Payload = reattempt(goodDate, "evening")
	variants = append(variants, v)
	for _, x := range variants {
		assert.NotEqual(t, k, x.Key())
	}
	assert.Equal(t, "ndr-agent:"+k[4:16], in.NoteTag())

	withKey := in
	withKey.TenantFP, withKey.APIKey = "", "sk_test"
	assert.Equal(t, func() string { x := in; x.TenantFP = tms.KeyFingerprint("sk_test"); return x.Key() }(), withKey.Key())

	// Canonical JSON has sorted keys; landmark omitted when empty.
	assert.Equal(t, `{"city":"Pune","line1":"1, A Road","pincode":"411001"}`,
		string(writeback.CanonicalPayload(writeback.AddressPayload{Pincode: "411001", City: " Pune", Line1: "1,  A Road"})))
	assert.Equal(t, writeback.ConfirmHash(writeback.AddressPayload{Line1: "1, A Road", City: "Pune", Pincode: "411001"}),
		writeback.ConfirmHash(writeback.AddressPayload{Line1: " 1, A  Road", City: "Pune", Pincode: "411001"}))

	for _, a := range writeback.Actions {
		var p writeback.Payload
		switch a {
		case writeback.ActionReattempt:
			p = reattempt(goodDate, "morning")
		case writeback.ActionAddressUpdate:
			p = writeback.AddressPayload{Line1: "x", City: "y", Pincode: "411001", Landmark: "z"}
		case writeback.ActionPrepaid:
			p = writeback.PrepaidPayload{}
		case writeback.ActionRTO:
			p = writeback.RTOPayload{Reason: "R"}
		case writeback.ActionOptOut:
			p = writeback.OptOutPayload{}
		}
		got, err := writeback.DecodePayload(a, writeback.CanonicalPayload(p))
		require.NoError(t, err)
		assert.Equal(t, p, got)
	}
}

func TestMatches(t *testing.T) {
	lm := "Near Temple"
	cases := []struct {
		p    writeback.Payload
		good tms.WriteResult
		bad  tms.WriteResult
	}{
		{reattempt(goodDate, "morning"),
			tms.WriteResult{AWB: "AWB1", NextAttempt: &tms.NextAttempt{Date: goodDate, Slot: "morning"}},
			tms.WriteResult{AWB: "AWB1", NextAttempt: &tms.NextAttempt{Date: goodDate, Slot: "evening"}}},
		{writeback.AddressPayload{Line1: "1, A Road", Landmark: lm, City: "Pune", Pincode: "411001"},
			tms.WriteResult{AWB: "AWB1", Address: tms.Address{Line1: "1, a road", Landmark: &lm, City: "PUNE", Pincode: "411001"}},
			tms.WriteResult{AWB: "AWB1", Address: tms.Address{Line1: "1, A Road", City: "Pune", Pincode: "411002"}}},
		{writeback.PrepaidPayload{}, tms.WriteResult{AWB: "AWB1", PaymentMode: tms.PaymentPrepaidPending}, tms.WriteResult{AWB: "AWB1", PaymentMode: "COD"}},
		{writeback.RTOPayload{}, tms.WriteResult{AWB: "AWB1", Status: tms.StatusRTOConfirmed}, tms.WriteResult{AWB: "AWB1", Status: tms.StatusNDR}},
		{writeback.OptOutPayload{}, tms.WriteResult{AWB: "AWB1", OptedOut: true}, tms.WriteResult{AWB: "AWB1"}},
	}
	for _, tc := range cases {
		in := baseIntent(tc.p)
		assert.True(t, writeback.Matches(in, tc.good), "%T good", tc.p)
		assert.False(t, writeback.Matches(in, tc.bad), "%T bad", tc.p)
		wrongAWB := tc.good
		wrongAWB.AWB = "AWB2"
		assert.False(t, writeback.Matches(in, wrongAWB), "%T wrong AWB", tc.p)
	}
}

func TestGuardBaseline(t *testing.T) {
	g := func(p writeback.Payload, b *tms.Shipment) error {
		in := baseIntent(p)
		return writeback.Guard(context.Background(), writeback.GuardState{Intent: in, ConfirmedHash: writeback.ConfirmHash(p), Baseline: b})
	}
	addr := writeback.AddressPayload{Line1: "x", City: "y", Pincode: "411001"}
	rto := &tms.Shipment{AWB: "AWB1", Status: tms.StatusRTOConfirmed}
	oo := &tms.Shipment{AWB: "AWB1", Status: tms.StatusNDR, OptedOut: true}
	clean := &tms.Shipment{AWB: "AWB1", Status: tms.StatusNDR}
	for _, p := range []writeback.Payload{reattempt(goodDate, "morning"), addr, writeback.PrepaidPayload{}} {
		assert.ErrorIs(t, g(p, rto), writeback.ErrTerminal, "%T after outside RTO", p)
		err := g(p, oo)
		assert.ErrorIs(t, err, writeback.ErrTerminal, "%T after outside opt-out", p)
		assert.ErrorIs(t, err, writeback.ErrSuppressed)
		assert.NoError(t, g(p, clean))
		assert.NoError(t, g(p, nil), "no baseline: no check")
	}
	assert.NoError(t, g(writeback.OptOutPayload{}, rto), "STOP always allowed")
	assert.NoError(t, g(writeback.OptOutPayload{}, oo))
	assert.NoError(t, g(writeback.RTOPayload{}, rto), "RTO replay on an RTO'd shipment is not blocked here")
}
