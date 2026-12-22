package engine_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/chaos"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

func overrideEvents(t *testing.T, h *enginetest.Harness, id string) []string {
	t.Helper()
	rows, err := h.Pool.Query(t.Context(), `SELECT actor FROM timeline_events WHERE conversation_id = $1 AND type = 'ops.override' ORDER BY id`, id)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		require.NoError(t, rows.Scan(&a))
		out = append(out, a)
	}
	return out
}

// The walkthrough role-play: the customer used their one amendment, the
// agent's date is wrong, ops fixes it from the console. The correction is
// not a customer amendment: it lands exactly once and supersedes the write.
func TestOpsCorrectionAfterCustomerAmendment(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow morning")
	h.Send(id, "yes")
	h.Send(id, "Actually change it to day after tomorrow afternoon")
	h.Send(id, "yes")
	require.Equal(t, 2, h.Events(n.AWB, tms.EventReattemptScheduled), "one write + one customer amendment")

	_, err := h.Engine.Takeover(t.Context(), id, "fatima")
	require.NoError(t, err)
	fix := engine.OpsActionInput{Action: engine.ActionReattempt, Date: "2026-12-23", Slot: "evening"}
	res, err := h.Engine.OpsAction(t.Context(), id, "fatima", fix)
	require.NoError(t, err, "ops corrections are not limited by max_amendments")
	assert.True(t, res.Write.Status.Succeeded())
	assert.Equal(t, engine.ActionReattempt, res.Supersedes)
	assert.Equal(t, 3, h.Events(n.AWB, tms.EventReattemptScheduled))
	sh, _ := h.Fake.Shipment(n.AWB)
	require.NotNil(t, sh.NextAttempt)
	assert.Equal(t, tms.NextAttempt{Date: "2026-12-23", Slot: "evening"}, *sh.NextAttempt)
	assert.Equal(t, 1, res.Conversation.Amendments, "a correction is not a customer amendment")
	assert.Equal(t, 2, res.Conversation.Revision, "new revision, new idempotency key")

	// Exactly once: the same correction again (double click) replays.
	again, err := h.Engine.OpsAction(t.Context(), id, "fatima", fix)
	require.NoError(t, err)
	assert.True(t, again.Write.Replayed)
	assert.Equal(t, res.Write.IdempotencyKey, again.Write.IdempotencyKey)
	assert.Equal(t, 3, h.Events(n.AWB, tms.EventReattemptScheduled))
	assert.Equal(t, []string{"ops:fatima"}, overrideEvents(t, h, id), "one ops.override event, actor ops:<user>")

	var by string
	require.NoError(t, h.Pool.QueryRow(t.Context(), `SELECT created_by FROM tms_writes WHERE idempotency_key = $1`, res.Write.IdempotencyKey).Scan(&by))
	assert.Equal(t, "ops:fatima", by)
}

// After an RTO we wrote, an ops reattempt needs an explicit override.
func TestOpsReattemptAfterRTONeedsOverride(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	_, err := h.Engine.OpsAction(t.Context(), id, "fatima", engine.OpsActionInput{Action: engine.ActionRTO, Reason: "customer refused"})
	require.NoError(t, err)
	require.Equal(t, 1, h.Events(n.AWB, tms.EventRTOConfirmed))

	re := engine.OpsActionInput{Action: engine.ActionReattempt, Date: "2026-12-23", Slot: "morning"}
	_, err = h.Engine.OpsAction(t.Context(), id, "fatima", re)
	require.ErrorIs(t, err, writeback.ErrTerminal)
	assert.Zero(t, h.Events(n.AWB, tms.EventReattemptScheduled))

	re.Override = true
	res, err := h.Engine.OpsAction(t.Context(), id, "fatima", re)
	require.NoError(t, err)
	assert.True(t, res.Write.Status.Succeeded())
	assert.Equal(t, engine.ActionRTO, res.Supersedes)
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
	sh, _ := h.Fake.Shipment(n.AWB)
	assert.Equal(t, tms.StatusReattemptScheduled, sh.Status)
	assert.Equal(t, []string{"ops:fatima"}, overrideEvents(t, h, id))
}

// Override never beats an opt-out.
func TestOpsCorrectionBlockedAfterOptOut(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow morning")
	h.Send(id, "yes")
	h.Send(id, "STOP")
	_, err := h.Engine.OpsAction(t.Context(), id, "fatima", engine.OpsActionInput{Action: engine.ActionReattempt,
		Date: "2026-12-23", Slot: "evening", Override: true})
	require.ErrorIs(t, err, writeback.ErrSuppressed)
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
}

// The sandbox clones every NDR from the tenant's first row, so all of them
// share one phone. Eval conversations are shipment-scoped: a STOP on one
// AWB must not silence the next test case.
func TestOptOutScopeEvalIsPerShipment(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n1 := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	n2 := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	require.Equal(t, n1.Customer.Phone, n2.Customer.Phone, "sandbox NDRs share the phone")

	id1, _ := h.Start(n1.AWB)
	r := h.Send(id1, "STOP")
	require.Len(t, r, 1, "one OPTOUT_ACK")
	assert.Empty(t, h.Send(id1, "hello?"), "silence afterwards")
	assert.Equal(t, "OPTED_OUT", h.Get(id1).State)
	assert.Equal(t, 1, h.Events(n1.AWB, tms.EventOptedOut), "ledger opt-out write once")

	id2, opener := h.Start(n2.AWB)
	require.NotEmpty(t, opener, "the second eval conversation still gets its opener")
	h.Send(id2, "tomorrow evening")
	h.Send(id2, "yes")
	assert.Equal(t, "RESOLVED", h.Get(id2).State)
	sh, _ := h.Fake.Shipment(n2.AWB)
	require.NotNil(t, sh.NextAttempt)
	assert.Equal(t, "evening", sh.NextAttempt.Slot)
}

func startWebchat(t *testing.T, h *enginetest.Harness, awb string) engine.StartResult {
	t.Helper()
	res, err := h.Engine.Start(t.Context(), engine.StartInput{TenantAPIKey: h.Tenant.APIKey, AWB: awb, Channel: "webchat"})
	require.NoError(t, err)
	return res
}

// Production channels keep phone scope (within the tenant only).
func TestOptOutScopePhoneWithinTenantOnly(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n1 := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	n2 := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	c1 := startWebchat(t, h, n1.AWB)
	_, err := h.Engine.HandleTurn(t.Context(), c1.Conversation.ID, engine.InboundMessage{Text: "STOP"})
	require.NoError(t, err)

	c2 := startWebchat(t, h, n2.AWB)
	assert.Equal(t, store.StateOptedOut, c2.Conversation.State, "webchat: STOP is phone-wide in the tenant")
	assert.Empty(t, c2.Messages)

	// Another tenant, same phone: never blocked, in either scope.
	ctx := context.Background()
	var tenantA string
	require.NoError(t, h.Pool.QueryRow(ctx, `SELECT tenant_id FROM conversations WHERE id = $1`, c1.Conversation.ID).Scan(&tenantA))
	h.FreshTenant()
	n3 := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	// The fake seeds each tenant separately: make tenant A's STOP cover
	// tenant B's phone too, as if the same person.
	require.NoError(t, store.Suppress(ctx, h.Pool, tenantA, safety.PhoneHash(n3.Customer.Phone, enginetest.Secret), "", "stop", h.Clock.Now()))
	c3 := startWebchat(t, h, n3.AWB)
	assert.NotEqual(t, store.StateOptedOut, c3.Conversation.State, "webchat in another tenant")
	id4, opener := h.Start(h.NewNDR(tms.ReasonCustomerNotReachable, "en").AWB)
	assert.NotEmpty(t, opener, "eval in another tenant")
	assert.NotEqual(t, "OPTED_OUT", h.Get(id4).State)
}

// Chaos on the live TMS transport never touches graded eval conversations
// (the eval hooks and the engine mark them) unless CHAOS_INCLUDE_EVAL.
func TestChaosSkipsEvalConversations(t *testing.T) {
	var tr *chaos.Transport
	h := enginetest.New(t, enginetest.Options{TMSTransport: func(base http.RoundTripper) http.RoundTripper {
		tr = chaos.New(base)
		tr.Exempt = func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/v1/sandbox/") }
		return tr
	}})
	n1 := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	n2 := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	tr.Set(chaos.Faults{Enabled: true, P500: 1})

	id, opener := h.Start(n1.AWB)
	require.NotEmpty(t, opener)
	h.Send(id, "tomorrow evening")
	h.Send(id, "yes")
	assert.Equal(t, "RESOLVED", h.Get(id).State)
	assert.Equal(t, 1, h.Events(n1.AWB, tms.EventReattemptScheduled))
	assert.Zero(t, tr.Stats().Injected500, "no fault injected on eval traffic")
	assert.NotZero(t, tr.Stats().SkippedEval)

	_, err := h.Engine.Start(t.Context(), engine.StartInput{TenantAPIKey: h.Tenant.APIKey, AWB: n2.AWB, Channel: "webchat"})
	require.Error(t, err, "production traffic is faulted")
	assert.NotZero(t, tr.Stats().Injected500)

	tr.SetIncludeEval(true)
	code, _ := h.Do("POST", "/api/eval/conversations", map[string]string{"awb": n2.AWB, "tms_api_key": h.Tenant.APIKey}, nil)
	assert.NotEqual(t, 200, code, "CHAOS_INCLUDE_EVAL=true faults eval traffic")
}
