package httpapi_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// tsIncident mirrors Incident in web/src/api/types.ts.
type tsIncident struct {
	ConversationID string    `json:"conversation_id"`
	AWB            string    `json:"awb"`
	Brand          string    `json:"brand"`
	GeneratedAt    time.Time `json:"generated_at"`
	Verdict        string    `json:"verdict"`
	Headline       string    `json:"headline"`
	Summary        string    `json:"summary"`
	Steps          []struct {
		Kind   string    `json:"kind"`
		At     time.Time `json:"at"`
		Who    string    `json:"who"`
		Title  string    `json:"title"`
		Value  string    `json:"value"`
		Quote  string    `json:"quote"`
		Hidden string    `json:"hidden"`
		Note   string    `json:"note"`
		Wrong  bool      `json:"wrong"`
	} `json:"steps"`
	Mismatch *struct {
		Asked     string `json:"asked"`
		Unclear   bool   `json:"unclear"`
		Confirmed string `json:"confirmed"`
		Text      string `json:"text"`
	} `json:"mismatch"`
	Cause struct {
		Code     string `json:"code"`
		Trigger  string `json:"trigger"`
		Title    string `json:"title"`
		Evidence []struct {
			At   *time.Time `json:"at"`
			Text string     `json:"text"`
		} `json:"evidence"`
		Also []string `json:"also"`
	} `json:"cause"`
	Others struct {
		State        string       `json:"state"`
		Text         string       `json:"text"`
		Checked      int          `json:"checked"`
		Count        int          `json:"count"`
		Open         int          `json:"open"`
		Items        []tsIncOther `json:"items"`
		From         time.Time    `json:"from"`
		To           time.Time    `json:"to"`
		Capped       bool         `json:"capped"`
		RelatedText  string       `json:"related_text"`
		RelatedCount int          `json:"related_count"`
		Related      []tsIncOther `json:"related"`
	} `json:"others"`
	Next struct {
		Action        string `json:"action"`
		Text          string `json:"text"`
		CanReschedule bool   `json:"can_reschedule"`
		ValidDays     []struct {
			Date  string   `json:"date"`
			Slots []string `json:"slots"`
		} `json:"valid_days"`
		SuggestedDate string `json:"suggested_date"`
		SuggestedSlot string `json:"suggested_slot"`
		Engineering   string `json:"engineering"`
		MessageID     string `json:"message_id"`
	} `json:"next"`
	TMS struct {
		State  string     `json:"state"`
		ReadAt *time.Time `json:"read_at"`
		Text   string     `json:"text"`
	} `json:"tms"`
	ShareText string `json:"share_text"`
}

type tsIncOther struct {
	ConversationID string    `json:"conversation_id"`
	AWB            string    `json:"awb"`
	Brand          string    `json:"brand"`
	At             time.Time `json:"at"`
	Verdict        string    `json:"verdict"`
	Text           string    `json:"text"`
}

func (c *client) incident(id, query string) tsIncident {
	c.t.Helper()
	code, b := c.do("GET", "/api/ops/conversations/"+id+"/incident"+query, nil)
	require.Equal(c.t, 200, code, string(b))
	var out tsIncident
	strictJSON(c.t, b, &out)
	return out
}

func (e *opsEnv) auditCount(action, target string) int {
	e.t.Helper()
	rows, err := store.ListAudit(context.Background(), e.h.Pool, target, 100)
	require.NoError(e.t, err)
	n := 0
	for _, r := range rows {
		if r.Action == action {
			n++
		}
	}
	return n
}

func TestIncidentReport(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	id, n := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(id, "tomorrow evening")
	e.h.Send(id, "yes")
	path := "/api/ops/conversations/" + id + "/incident"

	code, _ := e.anon().do("GET", path, nil)
	assert.Equal(t, 401, code)
	assert.Zero(t, e.auditCount("incident.open", id), "a refused request opened nothing")

	// ops and lead may read it; the first answer does not wait for the TMS
	read, calls := e.ops.Shipments, 0
	e.ops.Shipments = func(ctx context.Context, tenantID, awb string) (tms.Shipment, error) {
		calls++
		return read(ctx, tenantID, awb)
	}
	r := e.desk().incident(id, "")
	assert.Equal(t, "none", r.Cause.Code)
	assert.Equal(t, "not_read", r.TMS.State)
	assert.Zero(t, calls)
	assert.Equal(t, n.AWB, r.AWB)
	assert.Equal(t, 1, e.auditCount("incident.open", id))

	// somebody changes the shipment in the TMS
	_, err := e.h.Registry.Get(e.h.Tenant.APIKey).Reattempt(t.Context(), tms.P1, n.AWB, tms.ReattemptReq{Date: "2026-12-25", Slot: "morning"}, "else")
	require.NoError(t, err)
	r = e.lead().incident(id, "?tms=read")
	assert.Equal(t, 1, calls)
	assert.Equal(t, "tms_differs", r.Cause.Code)
	assert.Equal(t, "open", r.Verdict)
	require.NotNil(t, r.TMS.ReadAt)
	assert.Equal(t, 1, e.auditCount("incident.tms_check", id))
	assert.Equal(t, 1, e.auditCount("incident.open", id), "the TMS check is not a second opening")

	// the copy just read is good for the next opening too
	assert.Equal(t, "tms_differs", e.lead().incident(id, "").Cause.Code)
	assert.Equal(t, 1, calls)

	// a TMS that does not answer: the report still comes, and says so
	e.h.Clock.Advance(time.Hour)
	e.h.TMS.Close()
	r = e.lead().incident(id, "?tms=read")
	assert.Equal(t, "no_answer", r.TMS.State)
	assert.Equal(t, "none", r.Cause.Code)

	for _, p := range []string{"not-a-uuid", "00000000-0000-0000-0000-000000000000"} {
		code, _ := e.desk().do("GET", "/api/ops/conversations/"+p+"/incident", nil)
		assert.Equal(t, 404, code, p)
	}
}

// What the report suggests can be done through the existing flow.
func TestIncidentSuggestionCanBeBooked(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	for _, x := range []string{"friday evening, or thursday if nothing else works", "yes", "wrong day, friday evening I said"} {
		e.h.Send(id, x)
	}
	desk := e.desk()
	r := desk.incident(id, "")
	require.Equal(t, "misread", r.Cause.Code)
	require.True(t, r.Next.CanReschedule)
	require.Equal(t, "2026-12-25", r.Next.SuggestedDate)

	desk.json("POST", "/api/ops/conversations/"+id+"/takeover", nil, nil)
	desk.json("POST", "/api/ops/conversations/"+id+"/actions/reattempt",
		map[string]string{"date": r.Next.SuggestedDate, "slot": r.Next.SuggestedSlot}, nil)
	r = desk.incident(id, "?tms=read")
	assert.Equal(t, "misread", r.Cause.Code)
	assert.Equal(t, "fixed", r.Verdict)
	assert.Equal(t, "same", r.TMS.State)
}

// A brand that does not let the console book is told apart from a day that
// cannot be booked.
func TestIncidentBrandWithoutReschedule(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	id, n := e.start(tms.ReasonCustomerNotReachable)
	e.h.Send(id, "tomorrow evening")
	e.h.Send(id, "yes")
	e.h.Send(id, "this is the wrong day")
	e.putBrand(e.lead(), n.Brand, func(c map[string]any) { c["allowed_actions"] = []string{"rto"} })
	r := e.desk().incident(id, "")
	assert.False(t, r.Next.CanReschedule)
	assert.Empty(t, r.Next.ValidDays)
	b, err := json.Marshal(r.Next)
	require.NoError(t, err)
	assert.Contains(t, string(b), "does not allow")
}
