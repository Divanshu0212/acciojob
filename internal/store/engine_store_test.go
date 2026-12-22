package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func TestConversationMessagesSettingsSuppression(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 4, 30, 0, 0, time.UTC)

	ten, created, err := store.InsertTenantIfAbsent(ctx, pool, "fp000001", []byte{1, 2}, "", now)
	require.NoError(t, err)
	require.True(t, created)
	again, created, err := store.InsertTenantIfAbsent(ctx, pool, "fp000001", []byte{9}, "", now)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, ten.ID, again.ID)

	lang := "hi"
	n := tms.NDR{NDRID: "N1", AWB: "DLVX1", Brand: "Plum", ReasonCode: tms.ReasonAddressIssue, CODAmount: 499,
		Customer: tms.Customer{Name: "Test Person", Phone: "9000000001", PreferredLanguage: &lang},
		Address:  tms.Address{Line1: "1, Road", City: "Pune", Pincode: "411001"}, Items: []tms.Item{{Name: "Kurta", Qty: 1}}}
	ev, err := store.UpsertNDR(ctx, pool, ten.ID, n, "eval", now)
	require.NoError(t, err)
	ev2, err := store.UpsertNDR(ctx, pool, ten.ID, n, "eval", now)
	require.NoError(t, err)
	require.Equal(t, ev.ID, ev2.ID, "upsert is idempotent")
	assert.Equal(t, "hi", ev.PreferredLanguage)
	assert.Equal(t, "Kurta", ev.ItemNames())

	c, err := store.InsertConversation(ctx, pool, store.NewConversation{TenantID: ten.ID, NDREventID: ev.ID, AWB: n.AWB,
		Brand: n.Brand, ReasonCode: n.ReasonCode, Channel: "eval", Language: "hi", Script: "devanagari",
		State: store.StateQueued, Expected: "address", Now: now})
	require.NoError(t, err)
	assert.Equal(t, store.StateQueued, c.State)

	_, err = store.GetConversation(ctx, pool, "nope")
	require.ErrorIs(t, err, store.ErrNotFound)

	// Human ownership survives an engine save.
	_, err = store.SetOwner(ctx, pool, c.ID, store.OwnerHuman, "ops:a", store.StateHuman, now)
	require.NoError(t, err)
	c.State = store.StateConfirming
	c.Slots = json.RawMessage(`{"date":"2026-12-23"}`)
	due := now.Add(time.Minute)
	c.ReminderAt = &due
	saved, err := store.SaveConversation(ctx, pool, c, now)
	require.NoError(t, err)
	assert.Equal(t, store.StateHuman, saved.State)
	assert.Equal(t, store.OwnerHuman, saved.Owner)
	assert.JSONEq(t, `{"date":"2026-12-23"}`, string(saved.Slots))

	ids, err := store.ListDueTimers(ctx, pool, now.Add(2*time.Minute), 10)
	require.NoError(t, err)
	assert.Equal(t, []string{c.ID}, ids)

	// Messages: client_msg_id dedupe and reply listing.
	in, ok, err := store.InsertMessage(ctx, pool, store.Message{ConversationID: c.ID, Direction: "in", Channel: "eval",
		Sender: "customer", Text: "hi", ClientMsgID: "k1", Status: store.MessageReceived})
	require.NoError(t, err)
	require.True(t, ok)
	dup, ok, err := store.InsertMessage(ctx, pool, store.Message{ConversationID: c.ID, Direction: "in", Channel: "eval",
		Sender: "customer", Text: "hi", ClientMsgID: "k1"})
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, in.ID, dup.ID)
	_, _, err = store.InsertMessage(ctx, pool, store.Message{ConversationID: c.ID, Direction: "out", Channel: "eval",
		Sender: "agent", Text: "reply", InReplyTo: in.ID, TemplateID: "X", Chips: []store.Chip{{Label: "a", Value: "a"}},
		Card: &store.Card{Type: "payment_link", URL: "u", AmountINR: 5}})
	require.NoError(t, err)
	rs, err := store.ListReplies(ctx, pool, in.ID)
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, "a", rs[0].Chips[0].Label)
	assert.Equal(t, "u", rs[0].Card.URL)
	cnt, err := store.CountOutboundByTemplate(ctx, pool, c.ID, "X")
	require.NoError(t, err)
	assert.Equal(t, 1, cnt)

	// Settings default + round trip.
	s, err := store.GetSettings(ctx, pool)
	require.NoError(t, err)
	assert.True(t, s.AgentEnabled)
	assert.False(t, s.BrandKilled("Plum"))
	s.KilledBrands = []string{"plum"}
	require.NoError(t, store.SetSettings(ctx, pool, s, "ritu", now))
	s, err = store.GetSettings(ctx, pool)
	require.NoError(t, err)
	assert.True(t, s.BrandKilled("Plum"))

	// Suppression: phone-wide and AWB rows, scoped by tenant and scope.
	other, _, err := store.InsertTenantIfAbsent(ctx, pool, "fp000002", []byte{3}, "", now)
	require.NoError(t, err)
	phone, ship := store.OptOutPhone, store.OptOutShipment
	sup, err := store.IsSuppressed(ctx, pool, ten.ID, "ph1", "DLVX1", phone)
	require.NoError(t, err)
	assert.False(t, sup)
	require.NoError(t, store.Suppress(ctx, pool, ten.ID, "ph1", "", "stop", now))
	require.NoError(t, store.Suppress(ctx, pool, ten.ID, "ph1", "", "stop", now))
	sup, _ = store.IsSuppressed(ctx, pool, ten.ID, "ph1", "OTHER", phone)
	assert.True(t, sup, "phone-wide")
	sup, _ = store.IsSuppressed(ctx, pool, ten.ID, "ph1", "OTHER", ship)
	assert.False(t, sup, "shipment scope ignores phone-wide rows")
	require.NoError(t, store.Suppress(ctx, pool, ten.ID, "", "DLVX2", "tms_opted_out", now))
	sup, _ = store.Suppressor{DB: pool, TenantID: ten.ID, Scope: ship}.IsSuppressed(ctx, "ph2", "DLVX2")
	assert.True(t, sup, "awb row")
	for _, sc := range []store.OptOutScope{phone, ship} {
		sup, err = store.IsSuppressed(ctx, pool, other.ID, "ph1", "DLVX2", sc)
		require.NoError(t, err)
		assert.False(t, sup, "never across tenants (%s)", sc)
	}
	_, err = store.IsSuppressed(ctx, pool, "", "ph1", "DLVX2", phone)
	assert.ErrorIs(t, err, store.ErrNoTenant)
	sc, err := store.ParseOptOutScope("Shipment")
	require.NoError(t, err)
	assert.Equal(t, ship, sc)
	_, err = store.ParseOptOutScope("galaxy")
	assert.Error(t, err)
	assert.Equal(t, ship, store.ScopeForChannel("eval", phone))
	assert.Equal(t, phone, store.ScopeForChannel("webchat", ""))

	// Idempotent responses.
	require.NoError(t, store.PutIdempotentResponse(ctx, pool, "s", "k", c.ID, json.RawMessage(`{"a":1}`)))
	require.NoError(t, store.PutIdempotentResponse(ctx, pool, "s", "k", c.ID, json.RawMessage(`{"a":2}`)))
	raw, err := store.GetIdempotentResponse(ctx, pool, "s", "k")
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, string(raw))
}
