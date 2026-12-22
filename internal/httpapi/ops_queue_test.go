package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

type tsQueueStatus struct {
	Counts struct {
		Waiting            int   `json:"waiting"`
		Scheduled          int   `json:"scheduled"`
		InProgress         int   `json:"in_progress"`
		NeedsHuman         int   `json:"needs_human"`
		Done               int   `json:"done"`
		NotContactedCODINR int64 `json:"not_contacted_cod_inr"`
	} `json:"counts"`
	Starting int            `json:"starting"`
	Skipped  map[string]int `json:"skipped"`
	Intake   struct {
		Enabled      bool `json:"enabled"`
		AutoStart    bool `json:"autostart"`
		StartsPerMin int  `json:"starts_per_min"`
	} `json:"intake"`
	Window *struct {
		Open    bool      `json:"open"`
		Hours   string    `json:"hours"`
		OpensAt time.Time `json:"opens_at"`
	} `json:"window"`
}

type tsQueueUpdate struct {
	Added    []tsSummary `json:"added"`
	Starting []string    `json:"starting"`
	Stopped  []struct {
		ID      string `json:"id"`
		Reason  string `json:"reason"`
		Removed bool   `json:"removed"`
	} `json:"stopped"`
}

// withIntake wires a real ingestor (as cmd/server does) into the console.
func (e *opsEnv) withIntake(mod func(*ingest.Config)) *ingest.Ingestor {
	e.t.Helper()
	cfg := ingest.Config{Store: e.h.Store, Registry: e.h.Registry, Tenants: e.h.Tenants, APIKey: e.h.Tenant.APIKey,
		Secret: enginetest.Secret, Window: config.ContactWindow{Start: 8 * time.Hour, End: 21 * time.Hour},
		Start: ingest.EngineStarter(e.h.Engine), PagePause: -1, Broker: e.h.Broker, Clock: e.h.Clock, Logger: e.h.Log}
	if mod != nil {
		mod(&cfg)
	}
	ing, err := ingest.New(cfg)
	require.NoError(e.t, err)
	e.t.Cleanup(ing.Close)
	e.ops.Queue = ing
	return ing
}

func decodeEvent[T any](t *testing.T, ev sseEvent) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal([]byte(ev.Data), &v))
	return v
}

func TestOpsQueueListsAndStartsWaitingNDRs(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	ing := e.withIntake(nil)
	desk := e.desk()
	convID, _ := e.start(tms.ReasonAddressIssue) // a conversation from another channel
	st := desk.stream("/api/ops/stream", nil)

	res, err := ing.Poll(context.Background())
	require.NoError(t, err)
	require.Positive(t, res.New)

	// Live: the new rows arrive over SSE, ready to show.
	upd := decodeEvent[tsQueueUpdate](t, st.next(t, 5*time.Second, named("queue.updated")))
	require.Len(t, upd.Added, res.New)

	var all tsListResponse
	code, b := desk.do("GET", "/api/ops/conversations?limit=500", nil)
	require.Equal(t, 200, code)
	strictJSON(t, b, &all)
	assert.Equal(t, res.New+1, all.Total)
	assert.NotContains(t, string(b), "phone")
	var waiting []tsSummary
	for i, s := range all.Items {
		if i > 0 {
			assert.LessOrEqual(t, s.Priority, all.Items[i-1].Priority, "one order for the whole queue")
		}
		require.NotNil(t, s.PriorityFactors)
		f := s.PriorityFactors
		assert.InDelta(t, float64(f.CODINR)*f.RescueOdds*f.AttemptWeight, s.Priority, 0.01, "the shown factors explain the score")
		if s.Queue == nil {
			assert.Equal(t, convID, s.ID)
			assert.NotEmpty(t, s.ChatURL)
			continue
		}
		waiting = append(waiting, s)
		assert.Equal(t, "QUEUED", s.State)
		assert.Equal(t, "waiting", s.View)
		assert.Equal(t, s.ID, s.NDREventID)
		assert.Nil(t, s.OpenedAt)
		assert.Empty(t, s.ChatURL, "no chat link before there is a chat")
		require.NotNil(t, s.SLADueAt)
		assert.True(t, s.SLADueAt.Equal(e.h.Clock.Now().Add(30*time.Minute)), "first contact due 30 min after intake")
	}
	require.Len(t, waiting, res.New)
	assert.ElementsMatch(t, waiting, upd.Added)

	var qs tsQueueStatus
	code, b = desk.do("GET", "/api/ops/queue", nil)
	require.Equal(t, 200, code)
	strictJSON(t, b, &qs)
	assert.Equal(t, res.New, qs.Counts.Waiting)
	assert.Equal(t, 1, qs.Counts.InProgress)
	assert.True(t, qs.Intake.Enabled)
	assert.False(t, qs.Intake.AutoStart)
	require.NotNil(t, qs.Window)
	assert.True(t, qs.Window.Open)
	assert.Equal(t, "08:00-21:00", qs.Window.Hours)
	var filtered tsQueueStatus
	desk.json("GET", "/api/ops/queue?q="+waiting[0].AWB, nil, &filtered)
	assert.Equal(t, 1, filtered.Counts.Waiting, "counts follow the filters")
	assert.Zero(t, filtered.Counts.InProgress)

	// Start one: a real conversation with a working chat link.
	top := waiting[0]
	var s tsSummary
	code, b = desk.do("POST", "/api/ops/queue/"+top.ID+"/start", map[string]any{})
	require.Equal(t, 200, code, string(b))
	strictJSON(t, b, &s)
	assert.Equal(t, top.ID, s.NDREventID)
	assert.NotEqual(t, top.ID, s.ID)
	assert.Equal(t, "OPENED", s.State)
	assert.Equal(t, "in_progress", s.View)
	assert.Nil(t, s.Queue)
	var chat struct {
		Messages []tsMessage `json:"messages"`
	}
	e.anon().json("GET", chatPath(s.ID, ""), nil, &chat)
	require.NotEmpty(t, chat.Messages, "the opener is in the customer chat")
	ev := decodeEvent[tsSummary](t, st.next(t, 5*time.Second, func(x sseEvent) bool {
		return x.Name == "conversation.updated" && decodeEvent[tsSummary](t, x).ID == s.ID
	}))
	assert.Equal(t, top.ID, ev.NDREventID, "the console can replace the waiting row")

	var again tsSummary
	desk.json("POST", "/api/ops/queue/"+top.ID+"/start", map[string]any{}, &again)
	assert.Equal(t, s.ID, again.ID, "a double click opens nothing new")
	list := func(q string) tsListResponse {
		var r tsListResponse
		desk.json("GET", "/api/ops/conversations?"+q, nil, &r)
		return r
	}
	assert.Equal(t, res.New-1, list("view=waiting").Total)
	assert.Equal(t, res.New-1, list("state=QUEUED").Total)
	assert.Equal(t, 2, list("view=in_progress").Total)

	// Closed in the TMS meanwhile: a clear refusal, and the row leaves.
	_, err = e.h.Registry.Get(e.h.Tenant.APIKey).Reattempt(context.Background(), tms.P1, waiting[1].AWB,
		tms.ReattemptReq{Date: "2026-12-23", Slot: tms.SlotMorning}, "someone-else")
	require.NoError(t, err)
	code, b = desk.do("POST", "/api/ops/queue/"+waiting[1].ID+"/start", map[string]any{})
	assert.Equal(t, 409, code)
	assert.Contains(t, string(b), store.SkipClosedInTMS)
	gone := decodeEvent[tsQueueUpdate](t, st.next(t, 5*time.Second, func(x sseEvent) bool {
		return x.Name == "queue.updated" && len(decodeEvent[tsQueueUpdate](t, x).Stopped) > 0
	}))
	assert.Equal(t, waiting[1].ID, gone.Stopped[0].ID)
	assert.True(t, gone.Stopped[0].Removed)
	desk.json("GET", "/api/ops/queue", nil, &qs)
	assert.Equal(t, map[string]int{store.SkipClosedInTMS: 1}, qs.Skipped)

	code, _ = desk.do("POST", "/api/ops/queue/not-a-uuid/start", map[string]any{})
	assert.Equal(t, 409, code)
	for _, bad := range []string{"view=nope", "sort=nope", "resolved_from=soon"} {
		code, _ = desk.do("GET", "/api/ops/conversations?"+bad, nil)
		assert.Equal(t, 400, code, bad)
	}

	audit, err := store.ListAudit(context.Background(), e.h.Pool, top.ID, 10)
	require.NoError(t, err)
	require.NotEmpty(t, audit)
	assert.Equal(t, "queue.start", audit[0].Action)
	assert.Equal(t, "fatima", audit[0].Actor)
}

func TestOpsQueueStartBatchIsLeadOnlyAndInTheBackground(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	ing := e.withIntake(func(c *ingest.Config) { c.StartsPerMin = 30 })
	_, err := ing.Poll(context.Background())
	require.NoError(t, err)
	desk, lead := e.desk(), e.lead()
	var l tsListResponse
	lead.json("GET", "/api/ops/conversations?view=waiting", nil, &l)
	require.GreaterOrEqual(t, l.Total, 3)

	code, _ := desk.do("POST", "/api/ops/queue/start", map[string]any{"n": 2})
	assert.Equal(t, 403, code)
	for _, bad := range []map[string]any{{}, {"n": 51}, {"n": -1}, {"n": 1, "ids": []string{l.Items[0].ID}}} {
		code, _ = lead.do("POST", "/api/ops/queue/start", bad)
		assert.Equal(t, 400, code, fmt.Sprint(bad))
	}

	type accepted struct {
		Accepted     []string `json:"accepted"`
		StartsPerMin int      `json:"starts_per_min"`
	}
	var res accepted
	code, b := lead.do("POST", "/api/ops/queue/start", map[string]any{"ids": []string{l.Items[1].ID, "x", l.Items[2].ID}})
	require.Equal(t, 202, code, string(b))
	strictJSON(t, b, &res)
	assert.Equal(t, accepted{Accepted: []string{l.Items[1].ID, l.Items[2].ID}, StartsPerMin: 30}, res)
	inProgress := func() int {
		var r tsListResponse
		lead.json("GET", "/api/ops/conversations?view=in_progress", nil, &r)
		return r.Total
	}
	require.Eventually(t, func() bool { return inProgress() == 2 }, 10*time.Second, 20*time.Millisecond)

	code, b = lead.do("POST", "/api/ops/queue/start", map[string]any{"n": 1})
	require.Equal(t, 202, code, string(b))
	res = accepted{}
	strictJSON(t, b, &res)
	assert.Equal(t, []string{l.Items[0].ID}, res.Accepted, "n = most ₹ at risk first")
	require.Eventually(t, func() bool { return inProgress() == 3 }, 10*time.Second, 20*time.Millisecond)
}

func TestOpsQueueOutsideContactWindow(t *testing.T) {
	night := time.Date(2026, 12, 22, 23, 30, 0, 0, clock.IST)
	opens := time.Date(2026, 12, 23, 8, 0, 0, 0, clock.IST)
	e := newOpsEnv(t, enginetest.Options{Now: night})
	ing := e.withIntake(nil)
	_, err := ing.Poll(context.Background())
	require.NoError(t, err)
	lead := e.lead()
	var qs tsQueueStatus
	lead.json("GET", "/api/ops/queue", nil, &qs)
	assert.Zero(t, qs.Counts.Waiting)
	assert.Positive(t, qs.Counts.Scheduled)
	assert.False(t, qs.Window.Open)
	assert.True(t, qs.Window.OpensAt.Equal(opens))

	var l tsListResponse
	lead.json("GET", "/api/ops/conversations?view=scheduled", nil, &l)
	require.Equal(t, qs.Counts.Scheduled, l.Total)
	row := l.Items[0]
	assert.True(t, row.Queue.ContactAt.Equal(opens))
	assert.True(t, row.SLADueAt.Equal(opens.Add(30*time.Minute)), "the SLA clock does not run overnight")

	for p, body := range map[string]map[string]any{"/api/ops/queue/" + row.ID + "/start": {}, "/api/ops/queue/start": {"n": 1}} {
		code, b := lead.do("POST", p, body)
		assert.Equal(t, 409, code)
		assert.Contains(t, string(b), "outside_contact_window")
	}
	lead.json("GET", "/api/ops/queue", nil, &qs)
	assert.Zero(t, qs.Counts.InProgress, "nobody was messaged at night")

	var s tsSummary
	lead.json("POST", "/api/ops/queue/"+row.ID+"/start", map[string]any{"outside_window": true}, &s)
	assert.Equal(t, "in_progress", s.View)
}

func TestOpsQueueWithIntakeOff(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	e.start(tms.ReasonCODNotReady)
	lead := e.lead()
	var qs tsQueueStatus
	lead.json("GET", "/api/ops/queue", nil, &qs)
	assert.False(t, qs.Intake.Enabled)
	assert.Nil(t, qs.Window)
	assert.Equal(t, 1, qs.Counts.InProgress)
	code, b := lead.do("POST", "/api/ops/queue/start", map[string]any{"n": 1})
	assert.Equal(t, 404, code)
	assert.Contains(t, string(b), "intake_off")
}
