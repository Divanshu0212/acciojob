package ingest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tenants"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// ---- Queue events -------------------------------------------------------------

// EventQueueUpdated is the broker event type of a QueueEvent.
const EventQueueUpdated = "queue.updated"

// QueueEvent says how the waiting queue changed. (A conversation starting is
// the engine's own conversation.updated event.)
type QueueEvent struct {
	Added    []string    // NDR event ids that joined the queue
	Starting []string    // ids whose start was requested and is pending
	Stopped  []StartStop // requested starts that ended without a conversation
}

// StartStop is one start that did not produce a conversation.
type StartStop struct {
	NDREventID string `json:"id"`
	Reason     string `json:"reason"`  // store.Skip*, Defer* or StopNotWaiting
	Removed    bool   `json:"removed"` // true: the NDR left the queue for good
}

func (i *Ingestor) publish(ev QueueEvent) {
	if i.cfg.Broker == nil || len(ev.Added)+len(ev.Starting)+len(ev.Stopped) == 0 {
		return
	}
	i.cfg.Broker.Publish(channels.Event{Type: EventQueueUpdated, At: i.clock.Now(), Data: ev})
}

// ---- Starting conversations -----------------------------------------------------

// StartOptions tune a start.
type StartOptions struct {
	// IgnoreWindow starts even outside CONTACT_WINDOW (explicit ops action).
	IgnoreWindow bool
	// IgnoreBudget does not consume or respect INGEST_STARTS_PER_MIN.
	IgnoreBudget bool
}

// Started is one conversation opened for an NDR.
type Started struct {
	NDREventID     string  `json:"ndr_event_id"`
	AWB            string  `json:"awb"`
	ConversationID string  `json:"conversation_id"`
	Priority       float64 `json:"priority_score"`
}

// Deferral reasons (StartReport.Deferred, StartStop.Reason).
const (
	DeferQuietHours = "quiet_hours"
	DeferBudget     = "budget"
	DeferTMS        = "tms_unavailable"
	DeferNoStarter  = "no_starter"
	// StopNotWaiting: the NDR left the queue before its requested start came up.
	StopNotWaiting = "not_waiting"
)

// Errors of the explicit start API.
var (
	ErrNoStarter      = errors.New("ingest: starting conversations is not configured")
	ErrNotWaiting     = errors.New("ingest: this NDR is not waiting for a first contact")
	ErrOutsideWindow  = errors.New("ingest: outside the contact window")
	ErrTMSUnavailable = errors.New("ingest: the TMS did not answer")

	errBudget         = errors.New("ingest: start budget used up")
	errAlreadyStarted = errors.New("ingest: conversation already open")
)

// SkipError says an NDR left the queue instead of being started.
type SkipError struct{ Reason string } // store.Skip*

func (e *SkipError) Error() string { return "ingest: NDR skipped: " + e.Reason }

// StartReport is the outcome of one start round.
type StartReport struct {
	Started []Started      `json:"started"`
	Skipped map[string]int `json:"skipped"` // reason → count
	Failed  int            `json:"failed"`
	// Deferred says why the round stopped early ("" = ran out of work or hit n).
	Deferred   string    `json:"deferred,omitempty"`
	NextWindow time.Time `json:"next_window,omitzero"`
	BudgetLeft int       `json:"budget_left"`
}

// Dispatch is the automatic start round (INGEST_AUTOSTART): inside the
// contact window, start as many top-priority NDRs as the budget allows.
func (i *Ingestor) Dispatch(ctx context.Context) (StartReport, error) {
	if !i.AutoStart() {
		return StartReport{Skipped: map[string]int{}, BudgetLeft: i.budget.Available()}, nil
	}
	return i.StartTop(ctx, i.budget.PerMinute(), StartOptions{})
}

// StartTop opens conversations for up to n of the highest-priority queued
// NDRs, in priority order. It never starts an NDR that already has a
// conversation, is closed in the TMS (checked live on lane P2) or is opted
// out, and (unless overridden) only inside the contact window and within
// the per-minute budget. Engine-independent: it only needs Config.Start.
func (i *Ingestor) StartTop(ctx context.Context, n int, o StartOptions) (rep StartReport, err error) {
	rep = StartReport{Skipped: map[string]int{}}
	defer func() { rep.BudgetLeft = i.budget.Available() }()
	if i.cfg.Start == nil {
		rep.Deferred = DeferNoStarter
		return rep, nil
	}
	if n <= 0 {
		return rep, nil
	}
	now := i.clock.Now()
	if !o.IgnoreWindow && !i.cfg.Window.Contains(now.In(clock.IST)) {
		rep.Deferred, rep.NextWindow = DeferQuietHours, ContactableAt(i.cfg.Window, now)
		return rep, nil
	}
	ten, _, err := i.resolve(ctx)
	if err != nil {
		return rep, err
	}
	cands, err := i.startable(ctx, ten.ID, now, o, n*2+10)
	if err != nil {
		return rep, err
	}
	for _, c := range cands {
		if len(rep.Started) >= n || ctx.Err() != nil {
			break
		}
		st, err := i.startOne(ctx, ten, c, tms.P2, !o.IgnoreBudget)
		var skip *SkipError
		switch {
		case err == nil:
			rep.Started = append(rep.Started, st)
		case errors.Is(err, errAlreadyStarted):
		case errors.As(err, &skip):
			rep.Skipped[skip.Reason]++
			i.publish(QueueEvent{Stopped: []StartStop{{NDREventID: c.ID, Reason: skip.Reason, Removed: removed(skip.Reason)}}})
		case errors.Is(err, errBudget):
			rep.Deferred = DeferBudget
			return rep, nil
		case errors.Is(err, ErrTMSUnavailable):
			rep.Deferred = DeferTMS
			return rep, nil
		case errors.Is(err, errStartFailed):
			rep.Failed++
		default:
			return rep, err
		}
	}
	return rep, nil
}

func (i *Ingestor) startable(ctx context.Context, tenantID string, now time.Time, o StartOptions, limit int) ([]store.QueuedNDR, error) {
	if o.IgnoreWindow {
		now = now.Add(24 * time.Hour) // also NDRs waiting for the next window
	}
	return store.ListStartable(ctx, i.st.Pool, tenantID, now, limit)
}

// removed: a start_failed NDR stays in the console queue for a person to retry.
func removed(reason string) bool { return reason != store.SkipStartFailed }

var errStartFailed = errors.New("ingest: start failed")

// startOne opens the conversation of one NDR: no conversation yet, not opted
// out, within the budget, and still open in the TMS (read live on lane).
// Returns errAlreadyStarted, *SkipError (recorded on the NDR), errBudget,
// ErrTMSUnavailable or errStartFailed; anything else is our own failure.
func (i *Ingestor) startOne(ctx context.Context, ten tenants.Tenant, c store.QueuedNDR, lane tms.Lane, budget bool) (Started, error) {
	i.startMu.Lock()
	defer i.startMu.Unlock()
	skip := func(reason, status string) (Started, error) {
		i.log.Info("ingest start skipped", "ndr_event_id", c.ID, "awb", c.AWB, "reason", reason)
		if err := store.MarkNDRSkipped(ctx, i.st.Pool, c.ID, reason, status, i.clock.Now()); err != nil {
			return Started{}, err
		}
		return Started{}, &SkipError{Reason: reason}
	}
	mask := safety.LogMasker()

	if has, err := store.HasConversation(ctx, i.st.Pool, c.ID); err != nil {
		return Started{}, err
	} else if has {
		return Started{}, errAlreadyStarted
	}
	ph := ""
	if c.Phone != "" {
		ph = safety.PhoneHash(c.Phone, i.cfg.Secret)
	}
	sup, err := store.IsSuppressed(ctx, i.st.Pool, ten.ID, ph, c.AWB, store.ScopeForChannel("webchat", i.cfg.OptOutScope))
	if err != nil {
		return Started{}, err
	}
	if sup {
		return skip(store.SkipOptedOut, "")
	}
	if budget && !i.budget.Take() {
		return Started{}, errBudget
	}
	live, err := i.cfg.Registry.GetForTenant(ten.APIKey, ten.ID).GetNDRByAWB(ctx, lane, c.AWB)
	switch {
	case errors.Is(err, tms.ErrNotFound):
		return skip(store.SkipNotFound, "")
	case err != nil:
		i.log.Warn("ingest start: TMS check failed", "awb", c.AWB, "err", mask(err.Error()))
		return Started{}, ErrTMSUnavailable
	case live.Status == tms.NDRStatusClosed:
		return skip(store.SkipClosedInTMS, tms.NDRStatusClosed)
	}
	convID, err := i.cfg.Start(ctx, ten.APIKey, c.AWB, c.Source)
	switch {
	case err == nil:
		i.log.Info("ingest conversation started", "ndr_event_id", c.ID, "awb", c.AWB, "conversation_id", convID,
			"priority", c.Priority, "ghost", c.Ghost)
		return Started{NDREventID: c.ID, AWB: c.AWB, ConversationID: convID, Priority: c.Priority}, nil
	case errors.Is(err, engine.ErrNDRNotFound):
		return skip(store.SkipNotFound, "")
	case errors.Is(err, engine.ErrTMSUnavailable), errors.Is(err, engine.ErrTMSAuth):
		i.log.Warn("ingest start: TMS unavailable", "awb", c.AWB, "err", mask(err.Error()))
		return Started{}, ErrTMSUnavailable
	}
	i.log.Warn("ingest start failed", "ndr_event_id", c.ID, "awb", c.AWB, "err", mask(err.Error()))
	k, nerr := store.NoteStartFailure(ctx, i.st.Pool, c.ID)
	if nerr != nil {
		return Started{}, nerr
	}
	if k >= MaxStartAttempts {
		return skip(store.SkipStartFailed, "")
	}
	return Started{}, fmt.Errorf("%w (attempt %d)", errStartFailed, k)
}

// ---- Starts a person asked for ----------------------------------------------------

// waitingNDR loads one of the tenant's NDRs; waiting reports whether it may
// still get a first contact.
func (i *Ingestor) waitingNDR(ctx context.Context, tenantID, id string) (c store.QueuedNDR, waiting bool, err error) {
	c, err = store.GetQueuedNDR(ctx, i.st.Pool, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && c.TenantID != tenantID {
		return c, false, ErrNotWaiting
	}
	if err != nil {
		return c, false, err
	}
	return c, c.ContactableAt != nil && c.TMSStatus != tms.NDRStatusClosed &&
		(c.ContactSkipped == "" || !removed(c.ContactSkipped)), nil
}

// StartOne opens the conversation of one waiting NDR now, because a person
// asked for it. It jumps the background work (lane P1), does not wait for
// the start budget (but counts against it) and, unless o.IgnoreWindow,
// refuses outside the contact window. Asking again returns the same
// conversation. Errors: ErrNotWaiting, ErrOutsideWindow, *SkipError,
// ErrTMSUnavailable, ErrNoStarter.
func (i *Ingestor) StartOne(ctx context.Context, ndrEventID string, o StartOptions) (Started, error) {
	if i.cfg.Start == nil {
		return Started{}, ErrNoStarter
	}
	ten, _, err := i.resolve(ctx)
	if err != nil {
		return Started{}, err
	}
	c, waiting, err := i.waitingNDR(ctx, ten.ID, ndrEventID)
	if err != nil {
		return Started{}, err
	}
	existing := func() (Started, error) {
		id, err := store.LatestConversationID(ctx, i.st.Pool, c.ID)
		return Started{NDREventID: c.ID, AWB: c.AWB, ConversationID: id, Priority: c.Priority}, err
	}
	if has, err := store.HasConversation(ctx, i.st.Pool, c.ID); err != nil {
		return Started{}, err
	} else if has {
		return existing()
	}
	if !waiting {
		return Started{}, ErrNotWaiting
	}
	if !o.IgnoreWindow && !i.cfg.Window.Contains(i.clock.Now().In(clock.IST)) {
		return Started{}, ErrOutsideWindow
	}
	st, err := i.startOne(ctx, ten, c, tms.P1, false)
	if errors.Is(err, errAlreadyStarted) {
		return existing()
	}
	if err == nil && !o.IgnoreBudget {
		i.budget.Take() // automatic starts make room for this one
	}
	var skip *SkipError
	if errors.As(err, &skip) {
		i.publish(QueueEvent{Stopped: []StartStop{{NDREventID: c.ID, Reason: skip.Reason, Removed: removed(skip.Reason)}}})
	}
	return st, err
}

// requests is the in-memory list of starts asked for but not done yet. It is
// deliberately not persisted: after a restart the NDRs are simply waiting
// again, and nobody is contacted by a request a person may have forgotten.
type requests struct {
	mu      sync.Mutex
	pending []request
	running bool
	wg      sync.WaitGroup
	ctx     context.Context
	cancel  context.CancelFunc
}

type request struct {
	id    string
	opts  StartOptions
	tries int
}

func (r *requests) init() { r.ctx, r.cancel = context.WithCancel(context.Background()) }

// StartRequest is what RequestStarts accepted.
type StartRequest struct {
	Accepted     []string `json:"accepted"` // NDR event ids, in the order they will start
	StartsPerMin int      `json:"starts_per_min"`
}

// RequestStarts queues starts for the given NDRs and returns at once; they
// run in the background in that order, as fast as the start budget allows.
// Ids that are not waiting (or already requested) are left out of Accepted.
// Progress is published: conversation.updated per started conversation,
// EventQueueUpdated for the rest.
func (i *Ingestor) RequestStarts(ctx context.Context, ids []string, o StartOptions) (StartRequest, error) {
	out := StartRequest{Accepted: []string{}, StartsPerMin: i.budget.PerMinute()}
	if i.cfg.Start == nil {
		return out, ErrNoStarter
	}
	if !o.IgnoreWindow && !i.cfg.Window.Contains(i.clock.Now().In(clock.IST)) {
		return out, ErrOutsideWindow
	}
	ten, _, err := i.resolve(ctx)
	if err != nil {
		return out, err
	}
	scope, err := i.Scope(ctx)
	if err != nil {
		return out, err
	}
	rows, err := store.ListWaitingByID(ctx, i.st.Pool, scope, ids)
	if err != nil {
		return out, err
	}
	waiting := map[string]bool{}
	for _, r := range rows {
		waiting[r.ID] = r.TenantID == ten.ID
	}
	i.req.mu.Lock()
	for _, id := range ids {
		if waiting[id] && !slices.ContainsFunc(i.req.pending, func(r request) bool { return r.id == id }) {
			i.req.pending = append(i.req.pending, request{id: id, opts: o})
			out.Accepted = append(out.Accepted, id)
		}
	}
	if len(i.req.pending) > 0 && !i.req.running && i.req.ctx.Err() == nil {
		i.req.running = true
		i.req.wg.Add(1)
		go i.runRequests(ten)
	}
	i.req.mu.Unlock()
	i.publish(QueueEvent{Starting: out.Accepted})
	return out, nil
}

// TopWaiting returns the ids of the n highest-priority NDRs that may be
// started (with o.IgnoreWindow also the ones held for the next window).
func (i *Ingestor) TopWaiting(ctx context.Context, n int, o StartOptions) ([]string, error) {
	ten, _, err := i.resolve(ctx)
	if err != nil {
		return nil, err
	}
	cands, err := i.startable(ctx, ten.ID, i.clock.Now(), o, n)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(cands))
	for _, c := range cands {
		ids = append(ids, c.ID)
	}
	return ids, nil
}

// Starting lists the NDRs whose requested start is still pending.
func (i *Ingestor) Starting() []string {
	i.req.mu.Lock()
	defer i.req.mu.Unlock()
	out := make([]string, 0, len(i.req.pending))
	for _, r := range i.req.pending {
		out = append(out, r.id)
	}
	return out
}

// Close stops requested starts: the one in progress finishes, the rest are
// dropped (their NDRs stay in the queue).
func (i *Ingestor) Close() {
	i.req.cancel()
	i.req.wg.Wait()
}

const (
	requestMaxTries  = 3
	requestRetryWait = 5 * time.Second
	budgetPollEvery  = 200 * time.Millisecond
)

func (i *Ingestor) runRequests(ten tenants.Tenant) {
	defer i.req.wg.Done()
	for {
		i.req.mu.Lock()
		if len(i.req.pending) == 0 || i.req.ctx.Err() != nil {
			i.req.pending, i.req.running = nil, false
			i.req.mu.Unlock()
			return
		}
		r := i.req.pending[0]
		i.req.mu.Unlock()

		for i.budget.Available() == 0 {
			if sleepCtx(i.req.ctx, budgetPollEvery) != nil {
				break
			}
		}
		if i.req.ctx.Err() != nil {
			continue
		}
		stop := i.runRequest(ten, r)
		if stop == DeferBudget { // an automatic start took the token: wait for the next
			continue
		}
		if stop == DeferTMS && r.tries+1 < requestMaxTries {
			i.req.mu.Lock()
			i.req.pending[0].tries++
			i.req.mu.Unlock()
			_ = sleepCtx(i.req.ctx, requestRetryWait)
			continue
		}
		i.req.mu.Lock()
		i.req.pending = i.req.pending[1:]
		i.req.mu.Unlock()
		if stop != "" {
			i.publish(QueueEvent{Stopped: []StartStop{{NDREventID: r.id, Reason: stop,
				Removed: slices.Contains([]string{store.SkipClosedInTMS, store.SkipOptedOut, store.SkipNotFound, StopNotWaiting}, stop)}}})
		}
	}
}

// runRequest performs one requested start; it returns why it did not lead
// to a conversation ("" = it did, or one was already open).
func (i *Ingestor) runRequest(ten tenants.Tenant, r request) string {
	if !r.opts.IgnoreWindow && !i.cfg.Window.Contains(i.clock.Now().In(clock.IST)) {
		return DeferQuietHours // the window closed while the request waited
	}
	// The start in progress is finished even when Close is called.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(i.req.ctx), 90*time.Second)
	defer cancel()
	c, waiting, err := i.waitingNDR(ctx, ten.ID, r.id)
	if err == nil && !waiting {
		err = ErrNotWaiting
	}
	if err == nil {
		_, err = i.startOne(ctx, ten, c, tms.P1, true)
	}
	var skip *SkipError
	switch {
	case err == nil, errors.Is(err, errAlreadyStarted):
		return ""
	case errors.As(err, &skip):
		return skip.Reason
	case errors.Is(err, ErrNotWaiting):
		return StopNotWaiting
	case errors.Is(err, errBudget):
		return DeferBudget
	case errors.Is(err, ErrTMSUnavailable):
		return DeferTMS
	}
	i.log.Warn("requested start failed", "ndr_event_id", r.id, "err", safety.LogMasker()(err.Error()))
	return store.SkipStartFailed
}
