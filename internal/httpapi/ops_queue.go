package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// The waiting queue: NDRs pulled from the TMS that nobody has contacted yet.
// They are rows of GET /api/ops/conversations (state QUEUED, `queue` set);
// this file has the status strip above the list and the start buttons.

// QueueStarter is the slice of *ingest.Ingestor the console uses.
type QueueStarter interface {
	Scope(ctx context.Context) (store.WaitingScope, error)
	Window() config.ContactWindow
	AutoStart() bool
	Budget() *ingest.Budget
	StartOne(ctx context.Context, ndrEventID string, o ingest.StartOptions) (ingest.Started, error)
	RequestStarts(ctx context.Context, ids []string, o ingest.StartOptions) (ingest.StartRequest, error)
	TopWaiting(ctx context.Context, n int, o ingest.StartOptions) ([]string, error)
	Starting() []string
}

var _ QueueStarter = (*ingest.Ingestor)(nil)

// FirstContactSLA is the first-contact target (docs/discovery.md "Contact
// SLA"), counted in minutes inside the contact window.
const FirstContactSLA = 30 * time.Minute

// MaxStartBatch bounds one "Start top N".
const MaxStartBatch = 50

// QueueRow is set on list rows that are NDRs without a conversation.
type QueueRow struct {
	// ContactAt is when the first message may go out: the next opening of
	// the contact window while it is closed.
	ContactAt     time.Time `json:"contact_at"`
	Source        string    `json:"source"` // poll | webhook
	GhostSignals  []string  `json:"ghost_signals"`
	LanguageKnown bool      `json:"language_known"`
	Starting      bool      `json:"starting"`     // a start was requested and is pending
	StartFailed   bool      `json:"start_failed"` // automatic starts gave up; a person can retry
}

// QueueStatus is GET /api/ops/queue: the counts behind the queue tabs and
// what the intake is doing.
type QueueStatus struct {
	Counts   store.QueueCounts `json:"counts"`
	Starting int               `json:"starting"`
	// Skipped NDRs left the queue without a conversation, by reason.
	Skipped map[string]int `json:"skipped"`
	Intake  QueueIntake    `json:"intake"`
	Window  *QueueWindow   `json:"window"` // null when intake is off
}

// QueueIntake is the ingestion configuration the queue page explains.
type QueueIntake struct {
	Enabled      bool `json:"enabled"`
	AutoStart    bool `json:"autostart"`
	StartsPerMin int  `json:"starts_per_min"`
}

// QueueWindow is the contact window (IST).
type QueueWindow struct {
	Open    bool      `json:"open"`
	Hours   string    `json:"hours"` // "08:00-21:00"
	OpensAt time.Time `json:"opens_at"`
}

// QueueUpdate is the queue.updated SSE event.
type QueueUpdate struct {
	Added    []ConversationSummary `json:"added"`
	Starting []string              `json:"starting"`
	Stopped  []ingest.StartStop    `json:"stopped"`
}

// scope selects the waiting NDRs that belong in the queue (none when
// ingestion is off: they could neither be refreshed nor started).
func (m *OpsModule) scope(ctx context.Context) (store.WaitingScope, error) {
	if m.Queue == nil {
		return store.WaitingScope{}, nil
	}
	return m.Queue.Scope(ctx)
}

func (m *OpsModule) startingSet() map[string]bool {
	out := map[string]bool{}
	if m.Queue != nil {
		for _, id := range m.Queue.Starting() {
			out[id] = true
		}
	}
	return out
}

// queueRow completes the summary of a waiting NDR.
func (m *OpsModule) queueRow(out *ConversationSummary, w store.WaitingInfo, scope store.WaitingScope, starting map[string]bool) {
	at := w.ContactableAt
	if scope.OpensAt.After(at) {
		at = scope.OpensAt
	}
	due := ingest.FirstContactDue(m.Queue.Window(), w.ContactableAt, FirstContactSLA).UTC()
	out.SLADueAt, out.OpenedAt, out.ChatURL = &due, nil, ""
	out.Queue = &QueueRow{ContactAt: at.UTC(), Source: w.Source, GhostSignals: w.GhostSignals, LanguageKnown: w.LanguageKnown,
		Starting: starting[out.ID], StartFailed: w.StartFailed}
}

// WaitingRows renders waiting NDRs for the queue.updated event.
func (m *OpsModule) WaitingRows(ctx context.Context, ids []string) ([]ConversationSummary, error) {
	scope, err := m.scope(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := store.ListWaitingByID(ctx, m.Store.Pool, scope, ids)
	if err != nil {
		return nil, err
	}
	return m.summaries(rows, scope), nil
}

func (m *OpsModule) summaries(rows []store.ConvSummaryRow, scope store.WaitingScope) []ConversationSummary {
	starting := m.startingSet()
	out := make([]ConversationSummary, 0, len(rows))
	for _, r := range rows {
		s := m.ToSummary(r)
		if r.Waiting != nil && m.Queue != nil {
			m.queueRow(&s, *r.Waiting, scope, starting)
		}
		out = append(out, s)
	}
	return out
}

// queueStatus serves the tab counts for the current filters (view, state,
// flag and outcome are ignored: the tabs are the state filter).
func (m *OpsModule) queueStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	scope, err := m.scope(ctx)
	if err != nil {
		m.internal(w, err)
		return
	}
	out := QueueStatus{}
	out.Counts, err = store.CountQueueViews(ctx, m.Store.Pool, store.ConvFilter{Reasons: splitList(q.Get("reason")),
		Languages: splitList(q.Get("language")), Brands: splitList(q.Get("brand")), AWBPrefix: strings.TrimSpace(q.Get("q")), Waiting: scope})
	if err == nil {
		out.Skipped, err = store.CountSkippedNDRs(ctx, m.Store.Pool, scope.TenantID)
	}
	if err != nil {
		m.internal(w, err)
		return
	}
	if m.Queue != nil {
		out.Starting = len(m.Queue.Starting())
		out.Intake = QueueIntake{Enabled: true, AutoStart: m.Queue.AutoStart(), StartsPerMin: m.Queue.Budget().PerMinute()}
		out.Window = &QueueWindow{Open: !scope.OpensAt.After(scope.Now), Hours: m.Queue.Window().String(), OpensAt: scope.OpensAt.UTC()}
	}
	WriteJSON(w, http.StatusOK, out)
}

type queueStartReq struct {
	// IDs of waiting rows to start, in order; or N = the N with the most ₹ at risk.
	IDs []string `json:"ids"`
	N   int      `json:"n"`
	// OutsideWindow confirms messaging customers outside the contact window.
	OutsideWindow bool `json:"outside_window"`
}

func (m *OpsModule) queueOff(w http.ResponseWriter) bool {
	if m.Queue != nil {
		return false
	}
	WriteError(w, http.StatusNotFound, "intake_off", "NDR intake is off (INGEST_ENABLED and TMS_API_KEY)")
	return true
}

// queueStartOne opens the conversation of one waiting NDR and returns it.
func (m *OpsModule) queueStartOne(w http.ResponseWriter, r *http.Request) {
	if m.queueOff(w) {
		return
	}
	var req queueStartReq
	if !decodeOptional(w, r, &req) {
		return
	}
	id := chi.URLParam(r, "id")
	st, err := m.Queue.StartOne(r.Context(), id, ingest.StartOptions{IgnoreWindow: req.OutsideWindow})
	m.audit(r, user(r), "queue.start", id, map[string]any{"ok": err == nil, "conversation_id": st.ConversationID,
		"outside_window": req.OutsideWindow})
	if err != nil {
		m.startError(w, err)
		return
	}
	m.summaryOrError(w, r, st.ConversationID)
}

// queueStart (lead) queues up to MaxStartBatch starts and returns at once;
// they run in the background within the start budget.
func (m *OpsModule) queueStart(w http.ResponseWriter, r *http.Request) {
	if m.queueOff(w) {
		return
	}
	var req queueStartReq
	if !decodeOptional(w, r, &req) {
		return
	}
	if (len(req.IDs) == 0) == (req.N == 0) || req.N < 0 || req.N > MaxStartBatch || len(req.IDs) > MaxStartBatch {
		WriteError(w, http.StatusBadRequest, "bad_request", "send either ids (1 to 50) or n (1 to 50)")
		return
	}
	o := ingest.StartOptions{IgnoreWindow: req.OutsideWindow}
	ids, err := req.IDs, error(nil)
	if req.N > 0 {
		ids, err = m.Queue.TopWaiting(r.Context(), req.N, o)
	}
	var res ingest.StartRequest
	if err == nil {
		res, err = m.Queue.RequestStarts(r.Context(), ids, o)
	}
	m.audit(r, user(r), "queue.start_batch", "", map[string]any{"requested": max(req.N, len(req.IDs)), "accepted": len(res.Accepted),
		"ok": err == nil, "outside_window": req.OutsideWindow})
	if err != nil {
		m.startError(w, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, res)
}

// skipMessages explains to the desk why an NDR could not be started.
var skipMessages = map[string]string{
	store.SkipClosedInTMS: "This NDR is already closed in the TMS, so nobody was contacted.",
	store.SkipOptedOut:    "The customer opted out, so nobody was contacted.",
	store.SkipNotFound:    "The TMS no longer knows this NDR.",
	store.SkipStartFailed: "The conversation could not be started. Try again.",
}

func (m *OpsModule) startError(w http.ResponseWriter, err error) {
	var skip *ingest.SkipError
	switch {
	case errors.As(err, &skip):
		WriteError(w, http.StatusConflict, skip.Reason, skipMessages[skip.Reason])
	case errors.Is(err, ingest.ErrNotWaiting):
		WriteError(w, http.StatusConflict, "not_waiting", "This shipment is no longer waiting for a first contact.")
	case errors.Is(err, ingest.ErrOutsideWindow):
		WriteError(w, http.StatusConflict, "outside_contact_window",
			"It is outside the contact window ("+m.Queue.Window().String()+" IST).")
	case errors.Is(err, ingest.ErrTMSUnavailable):
		WriteError(w, http.StatusServiceUnavailable, "tms_unavailable", "The TMS did not answer. The shipment is still in the queue; try again.")
	default:
		m.internal(w, err)
	}
}
