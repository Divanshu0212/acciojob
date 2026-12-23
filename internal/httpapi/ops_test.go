package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/httpapi"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// ---- Go mirrors of web/src/api/types.ts (strict decoding) -------------------

type tsOutcome struct {
	Action      string `json:"action"`
	Date        string `json:"date,omitempty"`
	Slot        string `json:"slot,omitempty"`
	Line1       string `json:"line1,omitempty"`
	Landmark    string `json:"landmark,omitempty"`
	City        string `json:"city,omitempty"`
	Pincode     string `json:"pincode,omitempty"`
	PaymentLink string `json:"payment_link,omitempty"`
	Status      string `json:"status"`
}

type tsChip struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type tsCard struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	AmountINR int    `json:"amount_inr"`
}

type tsMessage struct {
	ID         string    `json:"id"`
	Direction  string    `json:"direction"`
	Sender     string    `json:"sender"`
	SenderName string    `json:"sender_name"`
	Text       string    `json:"text"`
	Language   string    `json:"language"`
	Channel    string    `json:"channel"`
	TemplateID string    `json:"template_id"`
	Chips      []tsChip  `json:"chips"`
	Card       *tsCard   `json:"card"`
	CreatedAt  time.Time `json:"created_at"`
	Status     string    `json:"status"` // extension: "draft"
}

type tsTimelineEvent struct {
	ID            int64          `json:"id"`
	At            time.Time      `json:"at"`
	Actor         string         `json:"actor"`
	Type          string         `json:"type"`
	Payload       map[string]any `json:"payload"`
	CorrelationID string         `json:"correlation_id"`
}

type tsQueueRow struct {
	ContactAt     time.Time `json:"contact_at"`
	Source        string    `json:"source"`
	GhostSignals  []string  `json:"ghost_signals"`
	LanguageKnown bool      `json:"language_known"`
	Starting      bool      `json:"starting"`
	StartFailed   bool      `json:"start_failed"`
}

type tsPriorityFactors struct {
	CODINR        int64   `json:"cod_inr"`
	RescueOdds    float64 `json:"rescue_odds"`
	AttemptWeight float64 `json:"attempt_weight"`
}

type tsSummary struct {
	ID                 string     `json:"id"`
	NDREventID         string     `json:"ndr_event_id"`
	View               string     `json:"view"`
	AWB                string     `json:"awb"`
	Brand              string     `json:"brand"`
	ReasonCode         string     `json:"reason_code"`
	CourierRemark      string     `json:"courier_remark"`
	Language           string     `json:"language"`
	State              string     `json:"state"`
	Owner              string     `json:"owner"`
	Outcome            *tsOutcome `json:"outcome"`
	CODAmount          float64    `json:"cod_amount"`
	AttemptNo          int        `json:"attempt_no"`
	Priority           float64    `json:"priority"`
	Flags              []string   `json:"flags"`
	AttemptedAt        time.Time  `json:"attempted_at"`
	OpenedAt           *time.Time `json:"opened_at"`
	LastMessageAt      *time.Time `json:"last_message_at"`
	LastMessagePreview *string    `json:"last_message_preview"`
	SLADueAt           *time.Time `json:"sla_due_at"`
	ResolvedAt         *time.Time `json:"resolved_at"`
	ChatURL            string     `json:"chat_url"`

	PriorityFactors *tsPriorityFactors `json:"priority_factors"`
	Queue           *tsQueueRow        `json:"queue"`
}

type tsListResponse struct {
	Items      []tsSummary `json:"items"`
	NextCursor *string     `json:"next_cursor"`
	Total      int         `json:"total"`
}

type tsWrite struct {
	ID             string         `json:"id"`
	Action         string         `json:"action"`
	IdempotencyKey string         `json:"idempotency_key"`
	Status         string         `json:"status"`
	Attempts       int            `json:"attempts"`
	LastError      string         `json:"last_error"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
	Payload        map[string]any `json:"payload"`
	CourierNote    string         `json:"courier_note"`
}

type tsTraceStep struct {
	MessageID  string `json:"message_id"`
	At         string `json:"at"`
	MaskedText string `json:"masked_text"`
	Rules      struct {
		Intents   []string          `json:"intents"`
		Date      string            `json:"date"`
		Slot      string            `json:"slot"`
		Address   map[string]string `json:"address"`
		Reasons   []string          `json:"reasons"`
		Confident bool              `json:"confident"` // extension
	} `json:"rules"`
	LLM        map[string]any `json:"llm"`
	Validation []struct {
		Check  string `json:"check"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	} `json:"validation"`
	Decision   string `json:"decision"`
	TemplateID string `json:"template_id"`
	TMSCalls   []struct {
		Method         string `json:"method"`
		Path           string `json:"path"`
		Status         int    `json:"status"`
		Attempt        int    `json:"attempt"`
		IdempotencyKey string `json:"idempotency_key"`
	} `json:"tms_calls"`
	State    string `json:"state"`    // extension
	Language string `json:"language"` // extension
}

type tsDetail struct {
	Conversation struct {
		tsSummary
		CustomerName string `json:"customer_name"`
		PhoneMasked  string `json:"phone_masked"`
		Address      string `json:"address"`
		OnOrder      string `json:"address_on_order"`
		Items        string `json:"items"`
	} `json:"conversation"`
	Messages []tsMessage       `json:"messages"`
	Timeline []tsTimelineEvent `json:"timeline"`
	Writes   []tsWrite         `json:"writes"`
	Trace    []tsTraceStep     `json:"trace"`
}

type tsTMSTimeline struct {
	Entries []struct {
		At     time.Time `json:"at"`
		Event  string    `json:"event"`
		Detail string    `json:"detail"`
	} `json:"entries"`
	ReadAt *time.Time `json:"read_at"`
	Stale  bool       `json:"stale"`
}

type tsHandoff struct {
	Handoff *struct {
		Summary        string `json:"summary"`
		SuggestedReply string `json:"suggested_reply"`
		Source         string `json:"source"`
	} `json:"handoff"`
}

type tsActionResponse struct {
	Write        tsWrite   `json:"write"`
	Conversation tsSummary `json:"conversation"`
}

// ---- auth ----------------------------------------------------------------------

func TestOpsAuthAndRoles(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	anon := e.anon()
	for _, p := range []string{"/api/ops/me", "/api/ops/conversations", "/api/ops/metrics", "/api/ops/settings", "/api/ops/stream"} {
		code, b := anon.do("GET", p, nil)
		assert.Equal(t, 401, code, p)
		assert.Contains(t, string(b), `"unauthenticated"`)
	}
	code, _ := anon.do("POST", "/api/ops/login", map[string]string{"username": "ritu", "password": "wrong"})
	assert.Equal(t, 401, code)
	code, _ = anon.do("POST", "/api/ops/login", map[string]string{"username": "nobody", "password": "lead-pass"})
	assert.Equal(t, 401, code)

	desk := e.desk()
	var me httpapi.OpsIdentity
	desk.json("GET", "/api/ops/me", nil, &me)
	assert.Equal(t, httpapi.OpsIdentity{Username: "fatima", Role: "ops"}, me)

	// cookie flags
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/ops/login", strings.NewReader(`{"username":"Ritu","password":"lead-pass"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, 200, resp.StatusCode)
	sc := resp.Header.Get("Set-Cookie")
	assert.Contains(t, sc, httpapi.SessionCookie+"=")
	assert.Contains(t, sc, "HttpOnly")
	assert.Contains(t, sc, "SameSite=Lax")
	assert.Contains(t, sc, "Max-Age=43200")

	// lead-only routes
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	for _, rq := range []struct{ m, p string }{
		{"PUT", "/api/ops/brands/Plum"}, {"POST", "/api/ops/settings/kill-switch"},
		{"POST", "/api/ops/settings/chaos"}, {"GET", "/api/ops/privacy/" + id},
	} {
		var body any
		if rq.m != "GET" {
			body = map[string]any{}
		}
		code, b := desk.do(rq.m, rq.p, body)
		assert.Equal(t, 403, code, "%s %s: %s", rq.m, rq.p, b)
	}
	lead := e.lead()
	lead.json("GET", "/api/ops/privacy/"+id, nil, nil)
	lead.json("GET", "/api/ops/me", nil, &me)
	assert.Equal(t, "lead", me.Role)

	// CSRF guard: a form post with a valid cookie is refused
	u, _ := url.Parse(e.srv.URL)
	cookies := desk.hc.Jar.Cookies(u)
	require.NotEmpty(t, cookies)
	req, _ = http.NewRequest("POST", e.srv.URL+"/api/ops/conversations/"+id+"/takeover", strings.NewReader("a=b"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookies[0])
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 415, resp.StatusCode)

	// tampered cookie
	bad := e.anon()
	bad.hc.Jar.SetCookies(u, []*http.Cookie{{Name: httpapi.SessionCookie, Value: strings.Replace(cookies[0].Value, "a", "b", 1) + "x"}})
	code, _ = bad.do("GET", "/api/ops/me", nil)
	assert.Equal(t, 401, code)

	// logout ends the session
	desk.json("POST", "/api/ops/logout", map[string]any{}, nil)
	code, _ = desk.do("GET", "/api/ops/me", nil)
	assert.Equal(t, 401, code)

	// unknown /api route: JSON 404
	code, b := lead.do("GET", "/api/ops/nope", nil)
	assert.Equal(t, 404, code)
	assert.Contains(t, string(b), `"not_found"`)

	// login is audited
	var n int
	require.NoError(t, e.h.Pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = 'login'`).Scan(&n))
	assert.GreaterOrEqual(t, n, 3)
}

func TestAuthSessionExpiry(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	a := httpapi.NewAuth(testUsers, enginetest.Secret, 0, func() time.Time { return now })
	v, exp := a.Issue("ritu")
	assert.Equal(t, now.Add(12*time.Hour), exp)
	id, ok := a.Verify(v)
	require.True(t, ok)
	assert.Equal(t, "lead", id.Role)
	now = now.Add(12*time.Hour + time.Second)
	_, ok = a.Verify(v)
	assert.False(t, ok, "expired")
	// a session for a user no longer in OPS_USERS is invalid
	b := httpapi.NewAuth(testUsers[1:], enginetest.Secret, 0, func() time.Time { return now.Add(-time.Hour) })
	_, ok = b.Verify(v)
	assert.False(t, ok)
	// another secret cannot verify
	c := httpapi.NewAuth(testUsers, "another-secret-another-secret-another", 0, func() time.Time { return now.Add(-time.Hour) })
	_, ok = c.Verify(v)
	assert.False(t, ok)
}

// ---- queue -----------------------------------------------------------------------

func TestOpsListFiltersAndPagination(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	lead := e.lead()
	var ids []string
	reasons := []string{tms.ReasonCustomerNotReachable, tms.ReasonAddressIssue, tms.ReasonCODNotReady,
		tms.ReasonCustomerNotReachable, tms.ReasonCustomerRefused}
	awbs := map[string]string{}
	for _, r := range reasons {
		id, n := e.start(r)
		ids = append(ids, id)
		awbs[id] = n.AWB
	}
	// rescue the first one
	e.h.Send(ids[0], "Missed the courier, please bring it tomorrow in the morning")
	e.h.Send(ids[0], "Yes that's right")
	// take over the second
	lead.json("POST", "/api/ops/conversations/"+ids[1]+"/takeover", map[string]any{}, nil)

	var all tsListResponse
	code, b := lead.do("GET", "/api/ops/conversations?limit=100", nil)
	require.Equal(t, 200, code)
	strictJSON(t, b, &all)
	assert.Equal(t, 5, all.Total)
	assert.Len(t, all.Items, 5)
	assert.Nil(t, all.NextCursor)
	for _, s := range all.Items {
		assert.True(t, strings.HasPrefix(s.ChatURL, "https://ndr.example.test/c/"+s.ID+"?t="), s.ChatURL)
		assert.NotNil(t, s.Flags)
		assert.False(t, s.AttemptedAt.IsZero())
	}

	list := func(q string) tsListResponse {
		var r tsListResponse
		lead.json("GET", "/api/ops/conversations?"+q, nil, &r)
		return r
	}
	assert.Equal(t, 2, list("reason="+tms.ReasonCustomerNotReachable).Total)
	assert.Equal(t, 3, list("reason="+tms.ReasonCustomerNotReachable+","+tms.ReasonCODNotReady).Total)
	r := list("state=RESOLVED,HUMAN")
	assert.Equal(t, 2, r.Total)
	r = list("outcome=rescued")
	require.Equal(t, 1, r.Total)
	assert.Equal(t, ids[0], r.Items[0].ID)
	require.NotNil(t, r.Items[0].Outcome)
	assert.Equal(t, "reattempt", r.Items[0].Outcome.Action)
	assert.Equal(t, "written", r.Items[0].Outcome.Status)
	assert.NotNil(t, r.Items[0].ResolvedAt)
	assert.Equal(t, 1, list("outcome=reattempt").Total)
	assert.Equal(t, 4, list("outcome=none").Total)
	assert.Equal(t, 1, list("state=HUMAN&reason="+tms.ReasonAddressIssue).Total)
	assert.Equal(t, 0, list("state=HUMAN&reason="+tms.ReasonCODNotReady).Total)
	assert.Equal(t, 5, list("language=en").Total)
	assert.Equal(t, 0, list("flag=ghost_attempt").Total)
	// AWB prefix search (case-insensitive), LIKE metacharacters are literal
	awb := awbs[ids[2]]
	r = list("q=" + strings.ToLower(awb[:len(awb)-2]))
	assert.GreaterOrEqual(t, r.Total, 1)
	found := false
	for _, s := range r.Items {
		found = found || s.ID == ids[2]
		assert.True(t, strings.HasPrefix(s.AWB, awb[:len(awb)-2]))
	}
	assert.True(t, found)
	assert.Equal(t, 1, list("q="+awb).Total)
	assert.Equal(t, 0, list("q=%25").Total)

	// keyset pagination: limit 2 visits every row once, in order
	var seen []tsSummary
	cursor := ""
	for page := 0; page < 10; page++ {
		q := "limit=2"
		if cursor != "" {
			q += "&cursor=" + url.QueryEscape(cursor)
		}
		p := list(q)
		assert.Equal(t, 5, p.Total)
		seen = append(seen, p.Items...)
		if p.NextCursor == nil {
			break
		}
		cursor = *p.NextCursor
	}
	require.Len(t, seen, 5)
	uniq := map[string]bool{}
	for i, s := range seen {
		uniq[s.ID] = true
		assert.Equal(t, all.Items[i].ID, s.ID, "page order matches the full list")
		if i > 0 {
			assert.GreaterOrEqual(t, seen[i-1].Priority, s.Priority)
		}
	}
	assert.Len(t, uniq, 5)

	code, _ = lead.do("GET", "/api/ops/conversations?cursor=garbage", nil)
	assert.Equal(t, 400, code)
	code, _ = lead.do("GET", "/api/ops/conversations?limit=0", nil)
	assert.Equal(t, 400, code)
}

// ---- detail ------------------------------------------------------------------------

func TestOpsDetailShape(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	desk := e.desk()
	id, n := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(id, "Missed the courier, please bring it tomorrow in the morning")
	e.h.Send(id, "Yes that's right")

	code, b := desk.do("GET", "/api/ops/conversations/"+id, nil)
	require.Equal(t, 200, code, string(b))
	var d tsDetail
	strictJSON(t, b, &d)
	c := d.Conversation
	assert.Equal(t, id, c.ID)
	assert.Equal(t, n.AWB, c.AWB)
	assert.Equal(t, enginetest.CustomerName, c.CustomerName)
	assert.Regexp(t, `^\d{2}X{6}\d{2}$`, c.PhoneMasked)
	assert.NotContains(t, string(b), n.Customer.Phone, "raw phone never leaves the API")
	assert.Contains(t, c.Address, n.Address.Pincode)
	assert.NotEmpty(t, c.Items)
	assert.Equal(t, "RESOLVED", c.State)

	require.GreaterOrEqual(t, len(d.Messages), 4)
	assert.Equal(t, "out", d.Messages[0].Direction)
	assert.Equal(t, "agent", d.Messages[0].Sender)
	assert.Equal(t, "customer", d.Messages[1].Sender)

	require.NotEmpty(t, d.Timeline)
	types := map[string]bool{}
	for _, ev := range d.Timeline {
		types[ev.Type] = true
		_, offset := ev.At.Zone()
		assert.Zero(t, offset, "timestamps are UTC, like the TMS's own")
	}
	assert.True(t, types["ndr.received"])
	assert.True(t, types["tms.write.succeeded"])
	assert.False(t, types["turn.trace"], "trace is served separately")

	require.Len(t, d.Trace, 2)
	assert.Equal(t, "CONFIRM", d.Trace[0].Decision)
	assert.Equal(t, "WRITE", d.Trace[1].Decision)
	assert.NotEmpty(t, d.Trace[1].TMSCalls)

	require.Len(t, d.Writes, 1)
	assert.Equal(t, "reattempt", d.Writes[0].Action)
	assert.Equal(t, "SUCCEEDED", d.Writes[0].Status)
	assert.True(t, strings.HasPrefix(d.Writes[0].IdempotencyKey, "ndr-"))
	rows, err := store.ListWritesByConversation(context.Background(), e.h.Pool, id)
	require.NoError(t, err)
	require.NotEmpty(t, rows[0].CourierNote)
	assert.Equal(t, rows[0].CourierNote, d.Writes[0].CourierNote, "the desk sees what the courier sees")

	// the shipment's own history comes from the TMS, on its own endpoint
	var tl tsTMSTimeline
	code, b = desk.do("GET", "/api/ops/conversations/"+id+"/tms-timeline", nil)
	require.Equal(t, 200, code, string(b))
	strictJSON(t, b, &tl)
	booked := ""
	for _, x := range tl.Entries {
		if x.Event == tms.EventReattemptScheduled {
			booked = x.Detail
		}
	}
	assert.Contains(t, booked, d.Writes[0].CourierNote, "and the TMS timeline carries it")
	assert.False(t, tl.Stale)
	require.NotNil(t, tl.ReadAt)

	code, _ = desk.do("GET", "/api/ops/conversations/00000000-0000-0000-0000-000000000000", nil)
	assert.Equal(t, 404, code)
	for _, p := range []string{"not-a-uuid", "not-a-uuid/tms-timeline", "not-a-uuid/handoff"} {
		code, _ = desk.do("GET", "/api/ops/conversations/"+p, nil)
		assert.Equal(t, 404, code, p)
	}
}

// The page shows where the courier goes now, not only what the order said.
func TestOpsDetailShowsTheNewAddress(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	desk := e.desk()
	id, n := e.start(tms.ReasonAddressIssue)
	detail := func() (address, onOrder string) {
		var d tsDetail
		desk.json("GET", "/api/ops/conversations/"+id, nil, &d)
		return d.Conversation.Address, d.Conversation.OnOrder
	}
	before, onOrder := detail()
	assert.Contains(t, before, n.Address.Line1)
	assert.Empty(t, onOrder)

	e.h.Send(id, "Flat 7C, Nandini Heights, Baner Road, near the post office, "+n.Address.Pincode)
	now, onOrder := detail()
	assert.Equal(t, before, now, "read back, not written yet")
	assert.Empty(t, onOrder)

	e.h.Send(id, "yes")
	now, onOrder = detail()
	assert.Contains(t, now, "Flat 7C, Nandini Heights, Baner Road")
	assert.Contains(t, now, n.Address.Pincode)
	assert.Equal(t, before, onOrder)
}

// A slow TMS (a sweep holding the request budget) must not hold up the page.
func TestOpsDetailDoesNotWaitForTheTMS(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	desk := e.desk()
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	read, calls := e.ops.Shipments, 0
	release := make(chan struct{})
	e.ops.Shipments = func(ctx context.Context, tenantID, awb string) (tms.Shipment, error) {
		calls++
		select {
		case <-release:
			return read(ctx, tenantID, awb)
		case <-ctx.Done():
			return tms.Shipment{}, ctx.Err()
		}
	}
	e.ops.TMSTimelineTimeout = 50 * time.Millisecond

	var d tsDetail
	desk.json("GET", "/api/ops/conversations/"+id, nil, &d)
	assert.NotEmpty(t, d.Messages)
	assert.Zero(t, calls, "the detail never reads the TMS")

	path := "/api/ops/conversations/" + id + "/tms-timeline"
	var tl tsTMSTimeline
	desk.json("GET", path, nil, &tl)
	assert.True(t, tl.Stale)
	assert.Nil(t, tl.ReadAt, "never read: not the same as an empty history")
	assert.NotNil(t, tl.Entries)

	close(release)
	e.ops.TMSTimelineTimeout = 5 * time.Second
	var ok tsTMSTimeline
	desk.json("GET", path, nil, &ok)
	assert.False(t, ok.Stale)
	assert.NotEmpty(t, ok.Entries)

	// TMS down after a change: the last copy, marked as such.
	e.h.TMS.Close()
	e.h.Clock.Advance(time.Minute)
	desk.json("POST", "/api/ops/conversations/"+id+"/takeover", map[string]any{}, nil)
	var old tsTMSTimeline
	desk.json("GET", path, nil, &old)
	assert.True(t, old.Stale)
	assert.Equal(t, ok.Entries, old.Entries)
	require.NotNil(t, old.ReadAt)
	assert.True(t, old.ReadAt.Equal(*ok.ReadAt))
}

func TestOpsHandoffCard(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	desk := e.desk()
	card := func(id string) tsHandoff {
		var h tsHandoff
		code, b := desk.do("GET", "/api/ops/conversations/"+id+"/handoff", nil)
		require.Equal(t, 200, code, string(b))
		strictJSON(t, b, &h)
		return h
	}
	takeover := func(id string) {
		desk.json("POST", "/api/ops/conversations/"+id+"/takeover", map[string]any{}, nil)
	}
	lines := func(h tsHandoff) []string {
		require.NotNil(t, h.Handoff)
		ls := strings.Split(h.Handoff.Summary, "\n")
		require.Len(t, ls, 3, "a three-line summary")
		return ls
	}

	id, n := e.start(tms.ReasonFutureDeliveryRequested)
	assert.Nil(t, card(id).Handoff, "no card while the agent handles it")
	takeover(id)
	h := card(id)
	ls := lines(h)
	assert.Contains(t, ls[0], n.CourierRemark)
	assert.Contains(t, ls[1], "has not replied")
	assert.Contains(t, ls[2], "day and time")
	assert.Equal(t, "record", h.Handoff.Source)
	assert.NotContains(t, h.Handoff.Summary, n.Customer.Phone)

	// The card follows the conversation: what the customer wrote, and the
	// proposal that still needs their yes, in their language.
	hiNDR := e.h.NewNDR(tms.ReasonCustomerNotReachable, "hi")
	hi, _ := e.h.Start(hiNDR.AWB)
	e.h.Send(hi, "कल शाम को भेज दीजिए")
	takeover(hi)
	h = card(hi)
	ls = lines(h)
	assert.Contains(t, ls[1], "कल शाम को भेज दीजिए")
	assert.Contains(t, ls[2], "evening")
	assert.Regexp(t, `[\x{0900}-\x{097F}]`, h.Handoff.SuggestedReply, "suggested in the customer's language")

	// The agent gave up: the card says why.
	ask, _ := e.start(tms.ReasonCustomerRefused)
	e.h.Send(ask, "I want to talk to a human")
	ls = lines(card(ask))
	assert.Contains(t, ls[2], "asked for a person")

	// Booked, but the customer calls it wrong: not "Done, it is booked".
	wrong, _ := e.start(tms.ReasonCustomerNotReachable)
	for _, m := range []string{"tomorrow evening", "yes", "wrong day"} {
		e.h.Send(wrong, m)
	}
	takeover(wrong)
	h = card(wrong)
	assert.Contains(t, lines(h)[2], "wants a change")
	assert.Contains(t, h.Handoff.SuggestedReply, "Which day")

	// Returned because nobody answered: no "thank you for letting us know",
	// and the ledger refuses every later change.
	silent, _ := e.start(tms.ReasonCustomerNotReachable)
	takeover(silent)
	assert.NotEmpty(t, card(silent).Handoff.SuggestedReply)
	e.h.Clock.Advance(time.Second)
	desk.json("POST", "/api/ops/conversations/"+silent+"/actions/rto", map[string]any{"reason": "unreachable"}, nil)
	h = card(silent)
	assert.Contains(t, lines(h)[2], "already in the TMS: the return to the brand")
	assert.Empty(t, h.Handoff.SuggestedReply)
	for a, body := range map[string]map[string]any{"prepaid": {}, "rto": {"reason": "not_ordered"},
		"address": {"line1": "9, Test Lane", "pincode": "560034", "city": "Bengaluru"}, "reattempt": {"date": "2026-12-23", "slot": "morning"}} {
		code, b := desk.do("POST", "/api/ops/conversations/"+silent+"/actions/"+a, body)
		assert.Equal(t, 409, code, a+" "+string(b))
	}

	// Handed back: no card, nothing is waiting for the desk.
	desk.json("POST", "/api/ops/conversations/"+hi+"/handback", map[string]any{}, nil)
	assert.Nil(t, card(hi).Handoff)
}

// inventingLLM writes a handoff card with a blocker that does not exist.
type inventingLLM struct {
	engine.NoopFallback
	asked *atomic.Int32
}

func (l inventingLLM) Summarize(context.Context, engine.SummaryInput) (engine.Summary, engine.Usage, error) {
	l.asked.Add(1)
	return engine.Summary{Reason: "model reason", CustomerSaid: "model quote", Blocked: "invented blocker", SuggestedReply: "model reply"}, engine.Usage{}, nil
}

// What is open comes from the record, never from the model.
func TestOpsHandoffCardWithLLM(t *testing.T) {
	var asked atomic.Int32
	e := newOpsEnv(t, enginetest.Options{Fallback: inventingLLM{asked: &asked}, LLMMode: engine.LLMModeFallback})
	e.ops.LLM.Mode = engine.LLMModeFallback
	desk := e.desk()
	card := func(id string) httpapi.Handoff {
		desk.json("POST", "/api/ops/conversations/"+id+"/takeover", map[string]any{}, nil)
		var h tsHandoff
		desk.json("GET", "/api/ops/conversations/"+id+"/handoff", nil, &h)
		require.NotNil(t, h.Handoff)
		assert.NotContains(t, h.Handoff.Summary, "invented blocker")
		return httpapi.Handoff{Summary: h.Handoff.Summary, SuggestedReply: h.Handoff.SuggestedReply, Source: h.Handoff.Source}
	}
	booked := func() string {
		id, _ := e.start(tms.ReasonCustomerNotReachable)
		e.h.Send(id, "tomorrow evening")
		e.h.Send(id, "yes")
		return id
	}

	done := card(booked())
	assert.Equal(t, "record", done.Source, "nothing is open: the model is not asked")
	assert.Contains(t, done.Summary, "already in the TMS")
	assert.Zero(t, asked.Load())

	wrong := booked()
	e.h.Send(wrong, "wrong day")
	h := card(wrong)
	assert.Contains(t, h.Summary, "already in the TMS")
	assert.Contains(t, h.Summary, "wants a change; delivery day and time still missing")

	open, _ := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(open, "tomorrow evening")
	h = card(open)
	assert.Equal(t, "llm", h.Source)
	assert.Contains(t, h.Summary, "model reason")
	assert.Contains(t, h.Summary, "waiting for the customer's yes")
	assert.Equal(t, "model reply", h.SuggestedReply)

	// A neighbour's order: the model would agree to cancel it, so the card
	// and the reply come from the record and speak of this order only.
	before := asked.Load()
	other, n := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(other, "please cancel "+n.AWB[:3]+"X9Y8Z7W6, it is my neighbour's order")
	h = card(other)
	assert.Equal(t, "record", h.Source)
	assert.Equal(t, before, asked.Load(), "the model is not asked")
	assert.Contains(t, h.Summary, "a different shipment number")
	assert.Contains(t, h.SuggestedReply, "only help with your")
	assert.Contains(t, h.SuggestedReply, "Which day")
	assert.NotContains(t, strings.ToLower(h.SuggestedReply), "cancel")
}

// ---- human controls -------------------------------------------------------------------

func TestOpsTakeoverReplyHandback(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	desk := e.desk()
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	var s tsSummary
	code, b := desk.do("POST", "/api/ops/conversations/"+id+"/takeover", map[string]any{})
	require.Equal(t, 200, code, string(b))
	strictJSON(t, b, &s)
	assert.Equal(t, "human", s.Owner)
	assert.Equal(t, "HUMAN", s.State)

	// the agent no longer answers the customer
	var mr struct {
		Messages []tsMessage `json:"messages"`
	}
	anon := e.anon()
	anon.json("POST", chatPath(id, "/messages"), map[string]string{"text": "hello? when will it come", "client_msg_id": "c1"}, &mr)
	assert.Empty(t, mr.Messages)

	// ops reply reaches the customer chat
	var m tsMessage
	code, b = desk.do("POST", "/api/ops/conversations/"+id+"/reply", map[string]string{"text": "Hi, Fatima here. Which day suits you?"})
	require.Equal(t, 200, code, string(b))
	strictJSON(t, b, &m)
	assert.Equal(t, "ops", m.Sender)
	assert.Equal(t, "fatima", m.SenderName)
	assert.Equal(t, "out", m.Direction)
	var cv struct {
		Messages []tsMessage `json:"messages"`
	}
	anon.json("GET", chatPath(id, ""), nil, &cv)
	last := cv.Messages[len(cv.Messages)-1]
	assert.Equal(t, m.ID, last.ID)
	assert.Equal(t, "ops", last.Sender)

	// a promise is blocked
	code, b = desk.do("POST", "/api/ops/conversations/"+id+"/reply", map[string]string{"text": "I guarantee a free delivery and 50% discount"})
	assert.Equal(t, 422, code, string(b))

	// hand back: the agent answers again
	desk.json("POST", "/api/ops/conversations/"+id+"/handback", map[string]any{}, &s)
	assert.Equal(t, "agent", s.Owner)
	anon.json("POST", chatPath(id, "/messages"), map[string]string{"text": "tomorrow morning please", "client_msg_id": "c2"}, &mr)
	assert.NotEmpty(t, mr.Messages)

	// audited
	rows, err := store.ListAudit(context.Background(), e.h.Pool, id, 10)
	require.NoError(t, err)
	acts := []string{}
	for _, r := range rows {
		acts = append(acts, r.Actor+":"+r.Action)
		assert.NotContains(t, string(r.Payload), "Fatima here", "audit rows carry no message text")
	}
	assert.Contains(t, acts, "fatima:takeover")
	assert.Contains(t, acts, "fatima:reply")
	assert.Contains(t, acts, "fatima:handback")
}

func TestOpsActionThroughLedgerExactlyOnce(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	desk := e.desk()
	id, n := e.start(tms.ReasonCustomerNotReachable)
	desk.json("POST", "/api/ops/conversations/"+id+"/takeover", map[string]any{}, nil)

	var r tsActionResponse
	code, b := desk.do("POST", "/api/ops/conversations/"+id+"/actions/reattempt", map[string]string{"date": "2026-12-23", "slot": "evening"})
	require.Equal(t, 200, code, string(b))
	strictJSON(t, b, &r)
	assert.Equal(t, "reattempt", r.Write.Action)
	assert.Equal(t, "SUCCEEDED", r.Write.Status)
	assert.Equal(t, "2026-12-23", r.Write.Payload["date"])
	assert.Equal(t, id, r.Conversation.ID)
	require.NotNil(t, r.Conversation.Outcome)
	assert.Equal(t, "written", r.Conversation.Outcome.Status)
	assert.Equal(t, 1, e.h.Events(n.AWB, tms.EventReattemptScheduled))
	sh, _ := e.h.Fake.Shipment(n.AWB)
	require.NotNil(t, sh.NextAttempt)
	assert.Equal(t, "evening", sh.NextAttempt.Slot)

	var wc int
	require.NoError(t, e.h.Pool.QueryRow(context.Background(), `SELECT count(*) FROM tms_writes WHERE conversation_id = $1 AND created_by = 'ops:fatima'`, id).Scan(&wc))
	assert.Equal(t, 1, wc)

	// invalid input
	code, _ = desk.do("POST", "/api/ops/conversations/"+id+"/actions/reattempt", map[string]string{"date": "tomorrow", "slot": "x"})
	assert.Equal(t, 422, code)
	code, _ = desk.do("POST", "/api/ops/conversations/"+id+"/actions/teleport", map[string]string{})
	assert.Equal(t, 404, code)
	code, _ = desk.do("POST", "/api/ops/conversations/"+id+"/approve", map[string]string{"write_id": "approval-" + id})
	assert.Equal(t, 409, code)

	// RTO through the ledger: exactly one RTO event
	desk.json("POST", "/api/ops/conversations/"+id+"/actions/rto", map[string]string{"reason": "customer asked"}, &r)
	assert.Equal(t, "rto", r.Write.Action)
	assert.Equal(t, 1, e.h.Events(n.AWB, tms.EventRTOConfirmed))
}

// Role-play: the customer used their one amendment and the date is still
// wrong; ops corrects it from the console. Allowed, exactly once, audited.
func TestOpsCorrectionAfterAmendmentAudited(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	desk := e.desk()
	id, n := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(id, "tomorrow morning")
	e.h.Send(id, "yes")
	e.h.Send(id, "Actually change it to day after tomorrow afternoon")
	e.h.Send(id, "yes")
	require.Equal(t, 2, e.h.Events(n.AWB, tms.EventReattemptScheduled))
	desk.json("POST", "/api/ops/conversations/"+id+"/takeover", map[string]any{}, nil)

	var r tsActionResponse
	body := map[string]string{"date": "2026-12-23", "slot": "evening"}
	code, b := desk.do("POST", "/api/ops/conversations/"+id+"/actions/reattempt", body)
	require.Equal(t, 200, code, string(b))
	strictJSON(t, b, &r)
	assert.Equal(t, "SUCCEEDED", r.Write.Status)
	assert.Equal(t, 3, e.h.Events(n.AWB, tms.EventReattemptScheduled))
	sh, _ := e.h.Fake.Shipment(n.AWB)
	require.NotNil(t, sh.NextAttempt)
	assert.Equal(t, tms.NextAttempt{Date: "2026-12-23", Slot: "evening"}, *sh.NextAttempt)

	// Same correction again: replayed, nothing new on the TMS.
	code, b = desk.do("POST", "/api/ops/conversations/"+id+"/actions/reattempt", body)
	require.Equal(t, 200, code, string(b))
	assert.Equal(t, 3, e.h.Events(n.AWB, tms.EventReattemptScheduled))

	rows, err := store.ListAudit(context.Background(), e.h.Pool, id, 20)
	require.NoError(t, err)
	overrides := 0
	for _, row := range rows {
		if row.Action == "ops.override" {
			overrides++
			assert.Equal(t, "fatima", row.Actor)
			assert.Contains(t, string(row.Payload), `"supersedes": "reattempt"`)
		}
	}
	assert.Equal(t, 1, overrides, "one ops.override audit row")
	var ev int
	require.NoError(t, e.h.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM timeline_events WHERE conversation_id = $1 AND type = 'ops.override' AND actor = 'ops:fatima'`, id).Scan(&ev))
	assert.Equal(t, 1, ev)

	// RTO then reattempt: refused without override, allowed with it.
	desk.json("POST", "/api/ops/conversations/"+id+"/actions/rto", map[string]string{"reason": "customer asked"}, &r)
	code, _ = desk.do("POST", "/api/ops/conversations/"+id+"/actions/reattempt", map[string]any{"date": "2026-12-24", "slot": "morning"})
	assert.Equal(t, 409, code)
	code, b = desk.do("POST", "/api/ops/conversations/"+id+"/actions/reattempt", map[string]any{"date": "2026-12-24", "slot": "morning", "override": true})
	require.Equal(t, 200, code, string(b))
	assert.Equal(t, 4, e.h.Events(n.AWB, tms.EventReattemptScheduled))
}

func TestOpsApproveFlow(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	lead := e.lead()
	n0 := e.h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	e.putBrand(lead, n0.Brand, func(c map[string]any) { c["autonomy"] = "approve_writes" })

	id, _ := e.h.Start(n0.AWB)
	e.h.Send(id, "Missed the courier, please bring it tomorrow in the morning")
	e.h.Send(id, "Yes that's right")
	assert.Zero(t, e.h.Events(n0.AWB, tms.EventReattemptScheduled), "nothing written before approval")

	var d tsDetail
	lead.json("GET", "/api/ops/conversations/"+id, nil, &d)
	assert.Contains(t, d.Conversation.Flags, "awaiting_approval")
	var pending *tsWrite
	for i := range d.Writes {
		if d.Writes[i].Status == "AWAITING_APPROVAL" {
			pending = &d.Writes[i]
		}
	}
	require.NotNil(t, pending, "a pending write is listed: %+v", d.Writes)
	assert.Equal(t, "reattempt", pending.Action)
	assert.Equal(t, "2026-12-23", pending.Payload["date"])
	assert.Equal(t, "needs_human", d.Conversation.View)
	var card tsHandoff
	lead.json("GET", "/api/ops/conversations/"+id+"/handoff", nil, &card)
	require.NotNil(t, card.Handoff, "awaiting approval shows the card")
	assert.Contains(t, card.Handoff.Summary, "waits for your approval")

	var r tsActionResponse
	lead.json("POST", "/api/ops/conversations/"+id+"/approve", map[string]string{"write_id": pending.ID}, &r)
	assert.Equal(t, pending.ID, r.Write.ID, "reported under the pending row's id")
	assert.Equal(t, "SUCCEEDED", r.Write.Status)
	assert.NotContains(t, r.Conversation.Flags, "awaiting_approval")
	assert.Equal(t, 1, e.h.Events(n0.AWB, tms.EventReattemptScheduled))

	// approving twice is refused and writes nothing
	code, _ := lead.do("POST", "/api/ops/conversations/"+id+"/approve", map[string]string{"write_id": pending.ID})
	assert.Equal(t, 409, code)
	assert.Equal(t, 1, e.h.Events(n0.AWB, tms.EventReattemptScheduled))
}

// ---- dashboards ----------------------------------------------------------------------------

type tsKpis struct {
	Contacted         int      `json:"contacted"`
	Replied           int      `json:"replied"`
	ReplyRate         float64  `json:"reply_rate"`
	Resolved          int      `json:"resolved"`
	Rescued           int      `json:"rescued"`
	RescuedPct        float64  `json:"rescued_pct"`
	RTOConfirmed      int      `json:"rto_confirmed"`
	MedianTTRS        *float64 `json:"median_ttr_s"`
	P90TTRS           *float64 `json:"p90_ttr_s"`
	TakeoverPct       float64  `json:"takeover_pct"`
	OptoutPct         float64  `json:"optout_pct"`
	CostTotalINR      float64  `json:"cost_total_inr"`
	LLMCostINR        float64  `json:"llm_cost_inr"`
	CostPerRescueINR  *float64 `json:"cost_per_rescue_inr"`
	RTOCostAvoidedINR float64  `json:"rto_cost_avoided_inr"`
	LLMTurnShare      float64  `json:"llm_turn_share"`
	ReattemptSuccess  *float64 `json:"reattempt_success"`
	ReattemptResults  int      `json:"reattempt_results"`
	ReattemptsWaiting int      `json:"reattempts_waiting"`
}

type tsBreakdown struct {
	Key        string  `json:"key"`
	Contacted  int     `json:"contacted"`
	Resolved   int     `json:"resolved"`
	Rescued    int     `json:"rescued"`
	RescuedPct float64 `json:"rescued_pct"`
}

type tsMetrics struct {
	Kpis       tsKpis        `json:"kpis"`
	ByReason   []tsBreakdown `json:"by_reason"`
	ByLanguage []tsBreakdown `json:"by_language"`
	ByBrand    []tsBreakdown `json:"by_brand"`
	Funnel     []struct {
		Stage string `json:"stage"`
		Count int    `json:"count"`
	} `json:"funnel"`
	TTRHistogram []struct {
		BucketS int `json:"bucket_s"`
		Count   int `json:"count"`
	} `json:"ttr_histogram"`
}

func TestOpsMetricsSeededScenario(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	lead := e.lead()
	ctx := context.Background()

	// A: rescued (reattempt); B: RTO; C: no reply; D: taken over; E: STOP
	a, _ := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(a, "Missed the courier, please bring it tomorrow in the morning")
	e.h.Clock.Advance(90 * time.Second)
	e.h.Send(a, "Yes that's right")
	b, _ := e.start(tms.ReasonCustomerRefused)
	e.h.Send(b, "I did not order anything like this")
	e.h.Send(b, "Yes that's right")
	e.start(tms.ReasonCODNotReady)
	d, _ := e.start(tms.ReasonAddressIssue)
	lead.json("POST", "/api/ops/conversations/"+d+"/takeover", map[string]any{}, nil)
	e.h.FreshTenant()
	stop, _ := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(stop, "STOP")

	// one LLM call on A's first customer turn
	var msgID string
	require.NoError(t, e.h.Pool.QueryRow(ctx, `SELECT id FROM messages WHERE conversation_id = $1 AND direction = 'in' ORDER BY seq LIMIT 1`, a).Scan(&msgID))
	require.NoError(t, store.InsertLLMCall(ctx, e.h.Pool, store.LLMCall{ConversationID: a, MessageID: msgID, Provider: "fake",
		Model: "m", Purpose: "extract", CostINR: 0.5, At: e.h.Clock.Now()}))

	var outbound, inbound int
	require.NoError(t, e.h.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE direction = 'out' AND status = 'sent'),
		count(*) FILTER (WHERE direction = 'in') FROM messages`).Scan(&outbound, &inbound))

	var m tsMetrics
	code, body := lead.do("GET", "/api/ops/metrics", nil)
	require.Equal(t, 200, code, string(body))
	strictJSON(t, body, &m)
	k := m.Kpis
	assert.Equal(t, 5, k.Contacted)
	assert.Equal(t, 3, k.Replied)
	assert.InDelta(t, 0.6, k.ReplyRate, 1e-9)
	assert.Equal(t, 2, k.Resolved, "reattempt + rto")
	assert.Equal(t, 1, k.Rescued)
	assert.InDelta(t, 0.2, k.RescuedPct, 1e-9)
	assert.Equal(t, 1, k.RTOConfirmed)
	assert.InDelta(t, 0.2, k.TakeoverPct, 1e-9)
	assert.InDelta(t, 0.2, k.OptoutPct, 1e-9)
	wantCost := 0.5 + float64(outbound)*0.136
	assert.InDelta(t, wantCost, k.CostTotalINR, 0.006)
	assert.InDelta(t, 0.5, k.LLMCostINR, 1e-9)
	require.NotNil(t, k.CostPerRescueINR)
	assert.InDelta(t, wantCost, *k.CostPerRescueINR, 0.006)
	assert.InDelta(t, 175, k.RTOCostAvoidedINR, 1e-9)
	assert.InDelta(t, 1/float64(inbound), k.LLMTurnShare, 1e-9)
	require.NotNil(t, k.MedianTTRS)
	require.NotNil(t, k.P90TTRS)
	assert.InDelta(t, 45, *k.MedianTTRS, 1, "median of {90s, 0s}")
	assert.InDelta(t, 81, *k.P90TTRS, 1)

	hist := 0
	for _, h := range m.TTRHistogram {
		hist += h.Count
	}
	assert.Equal(t, 2, hist)
	assert.Equal(t, 60, m.TTRHistogram[0].BucketS)
	assert.Equal(t, 1, m.TTRHistogram[0].Count, "0s")
	assert.Equal(t, 1, m.TTRHistogram[1].Count, "90s ≤ 300s")

	stages := map[string]int{}
	for _, f := range m.Funnel {
		stages[f.Stage] = f.Count
	}
	assert.Equal(t, 5, stages["contacted"])
	assert.GreaterOrEqual(t, stages["ndr"], 5)
	assert.Equal(t, 3, stages["replied"])
	assert.Equal(t, 2, stages["confirmed"])
	assert.Equal(t, 2, stages["written"])

	reasons := map[string]tsBreakdown{}
	for _, r := range m.ByReason {
		reasons[r.Key] = r
	}
	assert.Equal(t, 2, reasons[tms.ReasonCustomerNotReachable].Contacted)
	assert.Equal(t, 1, reasons[tms.ReasonCustomerNotReachable].Rescued)
	assert.InDelta(t, 0.5, reasons[tms.ReasonCustomerNotReachable].RescuedPct, 1e-9)
	require.Len(t, m.ByLanguage, 1)
	assert.Equal(t, "en", m.ByLanguage[0].Key)
	assert.NotEmpty(t, m.ByBrand)

	// window and brand filters
	var empty tsMetrics
	lead.json("GET", "/api/ops/metrics?from=2030-01-01", nil, &empty)
	assert.Zero(t, empty.Kpis.Contacted)
	assert.Nil(t, empty.Kpis.MedianTTRS)
	assert.Nil(t, empty.Kpis.CostPerRescueINR)
	lead.json("GET", "/api/ops/metrics?brand=NoSuchBrand", nil, &empty)
	assert.Zero(t, empty.Kpis.Contacted)
	code, _ = lead.do("GET", "/api/ops/metrics?from=yesterday", nil)
	assert.Equal(t, 400, code)
}

type tsResilience struct {
	Keys []struct {
		KeyFP   string  `json:"key_fp"`
		Tokens  float64 `json:"tokens"`
		Burst   int     `json:"burst"`
		RPM     int     `json:"rpm"`
		Waiting struct {
			P0 int `json:"p0"`
			P1 int `json:"p1"`
			P2 int `json:"p2"`
		} `json:"waiting"`
		PausedUntil *time.Time `json:"paused_until"`
		Breaker     string     `json:"breaker"`
	} `json:"keys"`
	Calls struct {
		Total    int            `json:"total"`
		ByStatus map[string]int `json:"by_status"`
		Retries  int            `json:"retries"`
	} `json:"calls"`
	Writes struct {
		Succeeded           int `json:"succeeded"`
		Reconciled          int `json:"reconciled"`
		Pending             int `json:"pending"`
		Rejected            int `json:"rejected"`
		Failed              int `json:"failed"` // extension
		DuplicatesPrevented int `json:"duplicates_prevented"`
	} `json:"writes"`
	Recent []struct {
		At        time.Time `json:"at"`
		Method    string    `json:"method"`
		Path      string    `json:"path"`
		Status    int       `json:"status"`
		Attempt   int       `json:"attempt"`
		LatencyMS int       `json:"latency_ms"`
	} `json:"recent"`
	Chaos struct {
		Enabled       bool    `json:"enabled"`
		P500          float64 `json:"p500"`
		PLostResponse float64 `json:"p_lost_response"`
		P429          float64 `json:"p429"`
		LatencyMS     int     `json:"latency_ms"`
	} `json:"chaos"`
	LLM struct {
		Mode  string   `json:"mode"`
		Chain []string `json:"chain"`
		Keys  []struct {
			FP            string     `json:"fp"`
			Provider      string     `json:"provider"`
			State         string     `json:"state"`
			CooldownUntil *time.Time `json:"cooldown_until"`
			Requests1m    int        `json:"requests_1m"`
			Requests24h   int        `json:"requests_24h"`
			RPMLimit      int        `json:"rpm_limit"`
			RPDLimit      int        `json:"rpd_limit"`
			Errors        int        `json:"errors"`
			LastErrorCode string     `json:"last_error_code"`
		} `json:"keys"`
	} `json:"llm"`
}

func TestOpsResilienceAndChaosSettings(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	lead := e.lead()
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(id, "Missed the courier, please bring it tomorrow in the morning")
	e.h.Send(id, "Yes that's right")
	ctx := context.Background()
	now := time.Now()
	for i, st := range []any{200, 200, 500, 429, nil} {
		_, err := e.h.Pool.Exec(ctx, `INSERT INTO tms_calls (key_fp, method, path, lane, status, latency_ms, attempt, at)
			VALUES ('abcd1234', 'POST', '/v1/shipments/X/reattempt', 'P1', $1, 40, $2, $3)`, st, 1+i%2, now.Add(time.Duration(i)*time.Millisecond))
		require.NoError(t, err)
	}
	var r tsResilience
	code, b := lead.do("GET", "/api/ops/resilience", nil)
	require.Equal(t, 200, code)
	strictJSON(t, b, &r)
	require.NotEmpty(t, r.Keys)
	assert.Equal(t, tms.KeyFingerprint(e.h.Tenant.APIKey), r.Keys[0].KeyFP)
	assert.Equal(t, "closed", r.Keys[0].Breaker)
	assert.Equal(t, 5, r.Calls.Total)
	assert.Equal(t, map[string]int{"200": 2, "500": 1, "429": 1, "error": 1}, r.Calls.ByStatus)
	assert.Equal(t, 2, r.Calls.Retries)
	assert.Equal(t, 1, r.Writes.Succeeded)
	// the llm block: mode, failover chain, pooled keys by fingerprint only
	assert.Equal(t, "off", r.LLM.Mode)
	assert.Equal(t, []string{"gemini", "groq"}, r.LLM.Chain)
	require.Len(t, r.LLM.Keys, 1)
	assert.Equal(t, llm.KeyFingerprint(testLLMKey), r.LLM.Keys[0].FP)
	assert.Equal(t, "gemini", r.LLM.Keys[0].Provider)
	assert.Equal(t, "ready", r.LLM.Keys[0].State)
	assert.Equal(t, 10, r.LLM.Keys[0].RPMLimit)
	assert.NotContains(t, string(b), testLLMKey, "raw LLM key must never be served")
	require.Len(t, r.Recent, 5)
	assert.Equal(t, 0, r.Recent[0].Status, "newest first; no response = 0")
	assert.False(t, r.Chaos.Enabled)

	// chaos settings: validated, persisted, applied
	code, _ = lead.do("POST", "/api/ops/settings/chaos", map[string]any{"enabled": true, "p500": 0.7, "p_lost_response": 0.5, "p429": 0, "latency_ms": 0})
	assert.Equal(t, 422, code, "probabilities sum > 1")
	var s struct {
		AgentEnabled bool     `json:"agent_enabled"`
		KilledBrands []string `json:"killed_brands"`
		Chaos        struct {
			Enabled       bool    `json:"enabled"`
			PLostResponse float64 `json:"p_lost_response"`
		} `json:"chaos"`
		EvalHooks bool `json:"eval_hooks"`
		LLM       struct {
			Mode, Provider, Model string
		} `json:"llm"`
		ReminderDelayS int `json:"reminder_delay_s"`
		HandoffDelayS  int `json:"handoff_delay_s"`
	}
	lead.json("POST", "/api/ops/settings/chaos", map[string]any{"enabled": true, "p500": 0.1, "p_lost_response": 0.3, "p429": 0.05, "latency_ms": 20}, &s)
	assert.True(t, s.Chaos.Enabled)
	assert.InDelta(t, 0.3, s.Chaos.PLostResponse, 1e-9)
	assert.True(t, e.ops.Chaos.T.Get().Enabled)
	st, err := store.GetSettings(ctx, e.h.Pool)
	require.NoError(t, err)
	assert.True(t, st.Chaos.Enabled)
	lead.json("GET", "/api/ops/resilience", nil, &r)
	assert.True(t, r.Chaos.Enabled)
	assert.Equal(t, 20, r.Chaos.LatencyMS)
	assert.True(t, s.EvalHooks)
	assert.Equal(t, 60, s.ReminderDelayS)
}

func TestOpsKillSwitch(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	lead := e.lead()
	id, n := e.start(tms.ReasonCustomerNotReachable)
	e.putBrand(lead, n.Brand, func(map[string]any) {})

	type settings struct {
		AgentEnabled bool     `json:"agent_enabled"`
		KilledBrands []string `json:"killed_brands"`
	}
	var s settings
	code, b := lead.do("POST", "/api/ops/settings/kill-switch", map[string]any{"brand": n.Brand})
	assert.Equal(t, 400, code, "enabled is required: %s", b)
	lead.json("POST", "/api/ops/settings/kill-switch", map[string]any{"brand": n.Brand, "enabled": false}, &s)
	assert.True(t, s.AgentEnabled)
	assert.Contains(t, s.KilledBrands, n.Brand)
	var bc map[string]any
	lead.json("GET", "/api/ops/brands/"+url.PathEscape(n.Brand), nil, &bc)
	assert.Equal(t, false, bc["agent_enabled"])

	// the agent stops talking and routes to ops
	var mr struct {
		Messages []tsMessage `json:"messages"`
	}
	e.anon().json("POST", chatPath(id, "/messages"), map[string]string{"text": "tomorrow morning", "client_msg_id": "k1"}, &mr)
	assert.Empty(t, mr.Messages)
	var d tsDetail
	lead.json("GET", "/api/ops/conversations/"+id, nil, &d)
	assert.Equal(t, "HANDED_TO_OPS", d.Conversation.State)
	assert.Contains(t, d.Conversation.Flags, "needs_human")

	lead.json("POST", "/api/ops/settings/kill-switch", map[string]any{"brand": n.Brand, "enabled": true}, &s)
	assert.NotContains(t, s.KilledBrands, n.Brand)
	lead.json("POST", "/api/ops/settings/kill-switch", map[string]any{"enabled": false}, &s)
	assert.False(t, s.AgentEnabled)
	st, err := store.GetSettings(context.Background(), e.h.Pool)
	require.NoError(t, err)
	assert.True(t, st.BrandKilled("AnyBrand"))
	lead.json("POST", "/api/ops/settings/kill-switch", map[string]any{"enabled": true}, &s)
	assert.True(t, s.AgentEnabled)
	code, _ = lead.do("POST", "/api/ops/settings/kill-switch", map[string]any{"brand": "NoSuchBrand", "enabled": false})
	assert.Equal(t, 404, code)

	rows, err := store.ListAudit(context.Background(), e.h.Pool, "", 50)
	require.NoError(t, err)
	kills := 0
	for _, r := range rows {
		if r.Action == "kill_switch" {
			kills++
			assert.Equal(t, "ritu", r.Actor)
		}
	}
	assert.Equal(t, 4, kills)
}

func TestOpsBrandsValidation(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	lead := e.lead()
	var list []map[string]any
	lead.json("GET", "/api/ops/brands", nil, &list)
	require.NotEmpty(t, list)
	for _, b := range list {
		assert.NotEqual(t, "default", b["brand"])
		assert.NotNil(t, b["languages"])
		assert.NotNil(t, b["forbidden_phrases"])
	}
	brand := list[0]["brand"].(string)
	cfg := list[0]
	cfg["tone"] = "shouty"
	code, b := lead.do("PUT", "/api/ops/brands/"+url.PathEscape(brand), cfg)
	assert.Equal(t, 422, code, string(b))
	cfg["tone"] = "crisp"
	cfg["unknown_key"] = 1
	code, _ = lead.do("PUT", "/api/ops/brands/"+url.PathEscape(brand), cfg)
	assert.Equal(t, 422, code, "unknown keys rejected")
	delete(cfg, "unknown_key")
	cfg["reminder_delay_s"] = 90
	var out map[string]any
	lead.json("PUT", "/api/ops/brands/"+url.PathEscape(brand), cfg, &out)
	assert.Equal(t, float64(90), out["reminder_delay_s"])
	assert.Equal(t, "crisp", out["tone"])
	code, _ = lead.do("GET", "/api/ops/brands/NoSuchBrand", nil)
	assert.Equal(t, 404, code)
	code, _ = lead.do("POST", "/api/ops/queue/start", map[string]int{"n": 3})
	assert.Equal(t, 404, code, "ingestion not wired")
	code, _ = e.desk().do("POST", "/api/ops/queue/start", map[string]int{"n": 3})
	assert.Equal(t, 403, code)
}

func TestOpsTickInsightsAndCall(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	desk := e.desk()
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	e.h.Clock.Advance(2 * time.Minute)
	var tk struct {
		Fired int `json:"fired"`
	}
	desk.json("POST", "/api/ops/tick", map[string]any{}, &tk)
	assert.Equal(t, 1, tk.Fired, "the due reminder fires")

	var ins struct {
		Ghost struct {
			Finding string `json:"finding"`
			ByHour  []struct {
				Hour     int `json:"hour"`
				NDRs     int `json:"ndrs"`
				Replied  int `json:"replied"`
				Disputed int `json:"disputed"`
			} `json:"by_hour"`
			ByPincode []map[string]any `json:"by_pincode"`
		} `json:"ghost"`
		AddressHotspots []map[string]any `json:"address_hotspots"`
		Recommendations []map[string]any `json:"recommendations"`
	}
	code, b := desk.do("GET", "/api/ops/insights", nil)
	require.Equal(t, 200, code)
	strictJSON(t, b, &ins)
	require.Len(t, ins.Ghost.ByHour, 24)
	total := 0
	for _, h := range ins.Ghost.ByHour {
		total += h.NDRs
	}
	assert.Equal(t, 1, total)
	assert.NotNil(t, ins.Recommendations)
	assert.Contains(t, ins.Ghost.Finding, "No customer has replied yet")
	e.h.Send(id, "Nobody came to my house and nobody called")
	time.Sleep(2 * time.Millisecond) // insights cache TTL in tests
	desk.json("GET", "/api/ops/insights", nil, &ins)
	assert.Contains(t, ins.Ghost.Finding, "1 of 1 customer who replied disputed")

	// browser voice call: call event on the chat stream, then a voice turn
	anon := e.anon()
	st := anon.stream(chatPath(id, "/stream"), nil)
	var cr struct {
		CallID string `json:"call_id"`
	}
	desk.json("POST", "/api/ops/conversations/"+id+"/call", map[string]any{}, &cr)
	require.True(t, strings.HasPrefix(cr.CallID, "call-"))
	ev := st.next(t, 5*time.Second, named("call"))
	var ce httpapi.CallEvent
	require.NoError(t, json.Unmarshal([]byte(ev.Data), &ce))
	assert.Equal(t, cr.CallID, ce.CallID)
	assert.Equal(t, "en", ce.Language)
	assert.Contains(t, ce.Greeting, "Dellivery")

	var turn struct {
		Messages []tsMessage `json:"messages"`
		Speak    string      `json:"speak"`
		End      bool        `json:"end"`
	}
	code, _ = anon.do("POST", chatPath(id, "/call/call-nope/turn"), map[string]string{"transcript": "hi", "language": "en"})
	assert.Equal(t, 404, code)
	anon.json("POST", chatPath(id, "/call/"+cr.CallID+"/turn"), map[string]string{"transcript": "", "language": "en"}, &turn)
	assert.NotEmpty(t, turn.Speak, "silence repeats the last question")
	assert.False(t, turn.End)
	anon.json("POST", chatPath(id, "/call/"+cr.CallID+"/turn"), map[string]string{"transcript": "tomorrow morning please", "language": "en"}, &turn)
	require.NotEmpty(t, turn.Messages)
	assert.NotContains(t, turn.Speak, "Options:")
	assert.False(t, turn.End)
	anon.json("POST", chatPath(id, "/call/"+cr.CallID+"/turn"), map[string]string{"transcript": "yes that's right", "language": "en"}, &turn)
	assert.True(t, turn.End, "resolved: the call ends")
	code, _ = anon.do("POST", chatPath(id, "/call/"+cr.CallID+"/turn"), map[string]string{"transcript": "hello", "language": "en"})
	assert.Equal(t, 404, code, "an ended call is gone")
}

func TestOpsPrivacyLeadOnly(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	lead, desk := e.lead(), e.desk()
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(id, "Missed the courier, please bring it tomorrow in the morning")
	code, _ := desk.do("GET", "/api/ops/privacy/"+id, nil)
	assert.Equal(t, 403, code)

	type privacy struct {
		LLMCalls []struct {
			At           time.Time      `json:"at"`
			MaskedPrompt string         `json:"masked_prompt"`
			RawPrompt    string         `json:"raw_prompt"`
			ResponseJSON map[string]any `json:"response_json"`
			Provider     string         `json:"provider"`
			Model        string         `json:"model"`
			Purpose      string         `json:"purpose"`
		} `json:"llm_calls"`
		PIICanary string `json:"pii_canary"`
	}
	var p privacy
	code, b := lead.do("GET", "/api/ops/privacy/"+id, nil)
	require.Equal(t, 200, code)
	strictJSON(t, b, &p)
	assert.Empty(t, p.LLMCalls)
	assert.Equal(t, "pass", p.PIICanary)

	ctx := context.Background()
	var msgID string
	require.NoError(t, e.h.Pool.QueryRow(ctx, `SELECT id FROM messages WHERE conversation_id = $1 AND direction = 'in'`, id).Scan(&msgID))
	require.NoError(t, store.InsertLLMCall(ctx, e.h.Pool, store.LLMCall{ConversationID: id, MessageID: msgID, Provider: "fake", Model: "m",
		Purpose: "extract", At: time.Now()}))
	lead.json("GET", "/api/ops/privacy/"+id, nil, &p)
	require.Len(t, p.LLMCalls, 1)
	assert.Contains(t, p.LLMCalls[0].MaskedPrompt, "bring it tomorrow")
	assert.Empty(t, p.LLMCalls[0].RawPrompt)
	assert.Equal(t, "pass", p.PIICanary)

	// a leaked name in what was sent fails the canary
	var leak string
	require.NoError(t, e.h.Pool.QueryRow(ctx, `INSERT INTO messages (conversation_id, direction, channel, sender, text, masked_text, status)
		VALUES ($1, 'in', 'webchat', 'customer', 'x', $2, 'received') RETURNING id`, id, "I am "+enginetest.CustomerName).Scan(&leak))
	require.NoError(t, store.InsertLLMCall(ctx, e.h.Pool, store.LLMCall{ConversationID: id, MessageID: leak, Provider: "fake", Model: "m",
		Purpose: "extract", At: time.Now()}))
	lead.json("GET", "/api/ops/privacy/"+id, nil, &p)
	assert.Equal(t, "fail", p.PIICanary)
}

// POST /api/ops/reconcile settles an open write once, tells the customer, and
// a second press finds nothing to do.
func TestOpsReconcileNow(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{TurnDeadline: time.Second, Faults: tmsfake.Faults{P500: 1, WritesOnly: true}})
	desk := e.desk()
	n := e.h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := e.h.Start(n.AWB)
	e.h.Send(id, "tomorrow evening")
	e.h.Send(id, "yes")
	require.Equal(t, "PENDING_TMS", e.h.Get(id).State)

	type resp struct{ Settled, Succeeded, Failed, Open int }
	var r resp
	desk.json("POST", "/api/ops/reconcile", map[string]any{}, &r)
	assert.Equal(t, resp{Open: 1}, r, "the TMS still refuses: nothing settled, still open")

	e.h.Fake.Chaos().Set(tmsfake.Faults{})
	desk.json("POST", "/api/ops/reconcile", map[string]any{}, &r)
	assert.Equal(t, resp{Settled: 1, Succeeded: 1}, r)
	assert.Equal(t, "RESOLVED", e.h.Get(id).State)
	assert.Equal(t, 1, e.h.Events(n.AWB, tms.EventReattemptScheduled))

	desk.json("POST", "/api/ops/reconcile", nil, &r)
	assert.Equal(t, resp{}, r)
	assert.Equal(t, 1, e.h.Events(n.AWB, tms.EventReattemptScheduled), "never twice")

	res, err := http.Post(e.srv.URL+"/api/ops/reconcile", "application/json", nil)
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
}
