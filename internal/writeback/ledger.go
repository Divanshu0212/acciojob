package writeback

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

const codeOptedOut = tms.CodeOptedOut

// Status is the outcome of Execute / ReconcilePending for one write.
type Status string

// Result statuses. What to tell the customer:
//   - SUCCEEDED, SUCCEEDED_RECONCILED: done; confirm the outcome.
//   - PENDING_RECONCILE: "I'm confirming this with the courier system,
//     I'll message you shortly". ReconcilePending finishes it later and
//     returns the final Result so a job can send the confirmation.
//   - REJECTED: the TMS refused the payload (ValidationError holds BAD_DATE,
//     BAD_SLOT, BAD_PINCODE, NOT_SERVICEABLE, OPTED_OUT…). Conversation input:
//     re-offer dates / ask for another pincode / stop messaging on OPTED_OUT.
//   - FAILED: not written and will not be retried (auth, unknown AWB,
//     shipment went RTO on the TMS, reconcile expired). Hand to ops.
const (
	StatusSucceeded           Status = store.WriteStatusSucceeded
	StatusSucceededReconciled Status = store.WriteStatusSucceededReconciled
	StatusPendingReconcile    Status = store.WriteStatusPendingReconcile
	StatusRejected            Status = store.WriteStatusRejected
	StatusFailed              Status = store.WriteStatusFailed
)

// Final reports whether no further TMS call will be made for the write.
func (s Status) Final() bool { return s != StatusPendingReconcile }

// Succeeded reports SUCCEEDED or SUCCEEDED_RECONCILED.
func (s Status) Succeeded() bool { return s == StatusSucceeded || s == StatusSucceededReconciled }

// Result is what Execute returns.
type Result struct {
	Status         Status
	WriteID        string // tms_writes.id
	IdempotencyKey string
	NoteTag        string
	CourierNote    string // the instruction sent with the write ("" = tag only)
	ConversationID string
	AWB            string
	Action         Action
	// WriteResult is the TMS response (or, when settled by read-back, the
	// shipment state). nil unless the write succeeded.
	WriteResult *tms.WriteResult
	// ValidationError is the TMS code when Status is REJECTED.
	ValidationError   string
	ValidationMessage string
	// Replayed: this call made no TMS request and returned the stored
	// outcome (or reported a write another caller is still sending).
	Replayed  bool
	Attempts  int    // sends recorded for this write so far
	LastError string // sanitised; never contains PII
}

// TMSClient is the subset of *tms.Client the ledger uses.
type TMSClient interface {
	GetShipment(ctx context.Context, lane tms.Lane, awb string) (tms.Shipment, error)
	Reattempt(ctx context.Context, lane tms.Lane, awb string, req tms.ReattemptReq, idemKey string) (tms.WriteResult, error)
	UpdateAddress(ctx context.Context, lane tms.Lane, awb string, req tms.AddressReq, idemKey string) (tms.WriteResult, error)
	SwitchPrepaid(ctx context.Context, lane tms.Lane, awb string, idemKey string) (tms.WriteResult, error)
	ConfirmRTO(ctx context.Context, lane tms.Lane, awb string, req tms.RTOReq, idemKey string) (tms.WriteResult, error)
	OptOut(ctx context.Context, lane tms.Lane, awb string, idemKey string) (tms.WriteResult, error)
}

var _ TMSClient = (*tms.Client)(nil)

// ClientFunc returns the TMS client for an API key.
type ClientFunc func(apiKey string) TMSClient

// RegistryClients adapts a tms.Registry.
func RegistryClients(r *tms.Registry) ClientFunc {
	return func(apiKey string) TMSClient { return r.Get(apiKey) }
}

// KeyResolver returns a tenant's plaintext TMS API key (decrypting
// tenants.key_enc is the caller's job). Used by ReconcilePending.
type KeyResolver func(ctx context.Context, tenantID string) (apiKey string, err error)

// Config tunes the ledger. Zero fields take defaults.
type Config struct {
	Clock  clock.Clock
	Logger *slog.Logger
	// DefaultDeadline applies when ExecOpts.Deadline is zero (20s).
	DefaultDeadline time.Duration
	// LeaseMargin is added to the deadline for the send lease (10s).
	LeaseMargin time.Duration
	// PollInterval: how often a caller waiting on another sender polls (50ms).
	PollInterval time.Duration
	// RetryPause between ledger rounds (read-back / resend) (200ms).
	RetryPause time.Duration
	// MinSendBudget: never start a send with less time left (300ms).
	MinSendBudget time.Duration
	// MaxSendsPerRun bounds sends per Execute / reconcile pass (4).
	MaxSendsPerRun int
	// MaxKeyGenerations bounds key rotations after poisoned-key answers (2).
	MaxKeyGenerations int
	// ReconcileMinAge: rows untouched for this long are picked up (30s).
	// Negative means 0 (tests).
	ReconcileMinAge time.Duration
	// ReconcileBudget per row (20s).
	ReconcileBudget time.Duration
	// ReconcileMaxAge: older open rows get a last read-back and then FAILED
	// instead of another send (24h).
	ReconcileMaxAge time.Duration
	// KeyResolver is required by ReconcilePending.
	KeyResolver KeyResolver
}

func (c Config) withDefaults() Config {
	if c.Clock == nil {
		c.Clock = clock.Real{}
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&c.DefaultDeadline, 20*time.Second)
	def(&c.LeaseMargin, 10*time.Second)
	def(&c.PollInterval, 50*time.Millisecond)
	def(&c.RetryPause, 200*time.Millisecond)
	def(&c.MinSendBudget, 300*time.Millisecond)
	def(&c.ReconcileMinAge, 30*time.Second)
	def(&c.ReconcileBudget, 20*time.Second)
	def(&c.ReconcileMaxAge, 24*time.Hour)
	if c.ReconcileMinAge < 0 {
		c.ReconcileMinAge = 0
	}
	if c.MaxSendsPerRun <= 0 {
		c.MaxSendsPerRun = 4
	}
	if c.MaxKeyGenerations <= 0 {
		c.MaxKeyGenerations = 2
	}
	return c
}

// Ledger is the exactly-once write ledger. Safe for concurrent use, also
// across processes sharing the database.
//
// Concurrency: every row has a send lease (claim_token, claimed_until)
// taken with a single conditional UPDATE. Only the lease holder talks to the
// TMS for that write; other callers with the same intent poll the row until
// it is final, the lease frees up, or their deadline passes. The lease is a
// column, not a lock, so no DB transaction or connection is held across an
// HTTP call, and a crashed holder's lease simply expires (deadline +
// LeaseMargin; the holder never sends past its deadline). Different intents
// on the same AWB are serialised at record time by a transaction-scoped
// advisory lock (store.LockShipment) around guard + insert.
type Ledger struct {
	st      *store.Store
	clients ClientFunc
	cfg     Config
	log     *slog.Logger
}

// New builds a ledger.
func New(st *store.Store, clients ClientFunc, cfg Config) *Ledger {
	cfg = cfg.withDefaults()
	return &Ledger{st: st, clients: clients, cfg: cfg, log: cfg.Logger.With("component", "writeback")}
}

// ExecOpts are per-call options.
type ExecOpts struct {
	Lane tms.Lane // P0 for a live turn, P1 for background
	// Deadline bounds all TMS work in this call (zero → DefaultDeadline).
	Deadline time.Time
	// ConfirmedHash is ConfirmHash(the conversation's confirmed payload).
	ConfirmedHash string
	Policy        Policy
	// Baseline: a shipment read taken BEFORE this intent was first sent,
	// if the caller has one (no read is spent for it). It is used twice:
	//   - Guard: if it shows RTO_CONFIRMED or opted_out (done OUTSIDE our
	//     system, e.g. by ops in the TMS console), a reattempt / address /
	//     prepaid write is refused with ErrTerminal before anything is
	//     recorded or sent (the TMS itself would accept a reattempt after RTO).
	//   - read-back fallback when the TMS drops the note tag.
	// The engine should pass the shipment it read at conversation start,
	// refreshed when that is cheap (e.g. already fetched this turn), so an
	// out-of-band RTO is caught. nil skips both.
	Baseline *tms.Shipment
	// Actor for timeline events (default "agent").
	Actor string
}

// Execute writes a confirmed intent to the TMS exactly once (§5.2).
// Guard failures return an error and record nothing. Every TMS outcome,
// including "still unknown", is a Result with a nil error; an error is
// returned only for guard refusals, bad input and database failures.
func (l *Ledger) Execute(ctx context.Context, in Intent, opts ExecOpts) (Result, error) {
	in = in.normalized()
	if err := in.validate(); err != nil {
		return Result{}, err
	}
	if err := checkConfirmed(in, opts.ConfirmedHash, opts.Policy); err != nil {
		return Result{}, err
	}
	deadline := opts.Deadline
	if deadline.IsZero() {
		deadline = time.Now().Add(l.cfg.DefaultDeadline)
	}
	actor := opts.Actor
	if actor == "" {
		actor = store.ActorAgent
	}

	row, created, err := l.record(ctx, in, opts)
	if err != nil {
		return Result{}, err
	}
	if created {
		l.event(ctx, row, actor, "tms.write.intent", map[string]any{
			"action": row.Action, "revision": row.Revision, "payload": maskedPayload(in.Payload), "note_tag": row.NoteTag,
		})
	} else if store.WriteStatusFinal(row.Status) {
		return resultFromRow(row, true), nil
	}
	return l.run(ctx, row, in, opts.Lane, deadline, actor, false)
}

// record runs guard + insert in one short transaction under the per-AWB
// advisory lock. An existing row for the key is returned (created=false)
// without re-running the history guard: that is a replay of the same intent.
func (l *Ledger) record(ctx context.Context, in Intent, opts ExecOpts) (row store.TMSWrite, created bool, err error) {
	key := in.Key()
	var baseline json.RawMessage
	if opts.Baseline != nil {
		baseline, _ = json.Marshal(BaselineOf(*opts.Baseline))
	}
	err = l.st.WithTx(ctx, func(tx pgx.Tx) error {
		if err := store.LockShipment(ctx, tx, in.TenantID+"|"+in.AWB); err != nil {
			return err
		}
		existing, err := store.GetWriteByKey(ctx, tx, key)
		if err == nil {
			row = existing
			return nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		rows, err := store.ListWritesByAWB(ctx, tx, in.TenantID, in.AWB)
		if err != nil {
			return err
		}
		prior := make([]PriorWrite, len(rows))
		for i, r := range rows {
			prior[i] = PriorFromRow(r)
		}
		phone := in.PhoneHash
		if opts.Policy.OptOutShipmentOnly {
			phone = ""
		}
		sup, err := isSuppressed(ctx, tx, in.TenantID, in.AWB, phone)
		if err != nil {
			return err
		}
		if err := Guard(ctx, GuardState{Intent: in, ConfirmedHash: opts.ConfirmedHash, Prior: prior, Suppressed: sup, Policy: opts.Policy, Baseline: opts.Baseline}); err != nil {
			return err
		}
		row, created, err = store.InsertWriteIfAbsent(ctx, tx, store.NewTMSWrite{
			ConversationID: in.ConversationID, TenantID: in.TenantID, TenantFP: in.TenantFP, AWB: in.AWB,
			NDRID: in.NDRID, IdempotencyKey: key, Action: string(in.Action), PayloadJSON: CanonicalPayload(in.Payload),
			NoteTag: NoteTag(key), Revision: in.Revision, CreatedBy: in.CreatedBy, BaselineJSON: baseline,
			CourierNote: in.CourierNote, Now: l.cfg.Clock.Now(),
		})
		return err
	})
	return row, created, err
}

// rtoOverridden: the shipment is RTO_CONFIRMED because of an RTO this
// ledger wrote, and in is a reattempt. The guard admits such a reattempt only
// as an explicit ops override (Policy.OverrideRTO), and refuses an rto while
// a reattempt is open, so the RTO state is not news to this write.
func (l *Ledger) rtoOverridden(ctx context.Context, in Intent) (bool, error) {
	if in.Action != ActionReattempt {
		return false, nil
	}
	rows, err := store.ListWritesByAWB(l.dbctx(ctx), l.st.Pool, in.TenantID, in.AWB)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if Action(r.Action) == ActionRTO && PriorFromRow(r).landed() {
			return true, nil
		}
	}
	return false, nil
}

// run takes the send lease (waiting while someone else holds it) and drives
// the write. noSend: read back only, then FAILED if not found (expired).
func (l *Ledger) run(ctx context.Context, row store.TMSWrite, in Intent, lane tms.Lane, deadline time.Time, actor string, noSend bool) (Result, error) {
	token := newToken()
	for {
		r, ok, err := store.ClaimWrite(l.dbctx(ctx), l.st.Pool, row.ID, token, l.leaseUntil(deadline), l.cfg.Clock.Now())
		if err != nil {
			return Result{}, err
		}
		row = r
		if ok {
			break
		}
		if store.WriteStatusFinal(row.Status) || !l.sleep(ctx, l.cfg.PollInterval, deadline) {
			return resultFromRow(row, true), nil
		}
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := store.ReleaseWrite(rctx, l.st.Pool, row.ID, token); err != nil {
			l.log.Warn("release lease", "key", row.IdempotencyKey, "err", err)
		}
	}()
	return l.drive(ctx, row, in, lane, deadline, actor, noSend)
}

// drive is the protocol loop for a claimed row.
func (l *Ledger) drive(ctx context.Context, row store.TMSWrite, in Intent, lane tms.Lane, deadline time.Time, actor string, noSend bool) (Result, error) {
	client := l.clients(in.APIKey)
	tag := row.NoteTag
	var base *Baseline
	if len(row.BaselineJSON) > 0 {
		var b Baseline
		if json.Unmarshal(row.BaselineJSON, &b) == nil {
			base = &b
		}
	}
	// Some earlier send may have landed: never send again before reading back.
	readBack := noSend || row.Attempts > 0 || row.Status != store.WriteStatusPending
	stale := false // the current wire key answered with a body that is not ours
	sends := 0
	lastErr := row.LastError

	for {
		if ctx.Err() != nil {
			return l.park(ctx, row, actor, lastErr)
		}
		if readBack {
			rctx, cancel := context.WithDeadline(ctx, deadline)
			sh, err := client.GetShipment(rctx, lane, in.AWB)
			cancel()
			if err != nil {
				lastErr = "read-back: " + err.Error()
				if errors.Is(err, tms.ErrNotFound) || errors.Is(err, tms.ErrUnauthorized) {
					return l.finishFailed(ctx, row, actor, lastErr)
				}
				if !l.sleep(ctx, l.cfg.RetryPause, deadline) {
					return l.park(ctx, row, actor, lastErr)
				}
				continue
			}
			if ev := foundIn(in, tag, sh, base); ev != EvidenceNone {
				return l.finishSucceeded(ctx, row, actor, shipmentResult(sh), StatusSucceededReconciled, ev)
			}
			if sh.OptedOut && in.Action != ActionOptOut {
				return l.finishRejected(ctx, row, in, actor, codeOptedOut, "shipment opted out on the TMS")
			}
			if sh.Status == tms.StatusRTOConfirmed && in.Action != ActionRTO && in.Action != ActionOptOut {
				overridden, err := l.rtoOverridden(ctx, in)
				if err != nil {
					return Result{}, err
				}
				if !overridden {
					return l.finishFailed(ctx, row, actor, "TERMINAL: shipment is RTO_CONFIRMED on the TMS")
				}
			}
			if noSend {
				return l.finishFailed(ctx, row, actor, "RECONCILE_EXPIRED: write not found on the TMS after max age")
			}
			if stale {
				gen := row.KeyGeneration + 1
				if gen > l.cfg.MaxKeyGenerations {
					return l.finishFailed(ctx, row, actor, "KEY_POISONED: TMS keeps answering with another write's cached response")
				}
				r, err := store.UpdateWrite(l.dbctx(ctx), l.st.Pool, row.ID, store.WriteUpdate{KeyGeneration: &gen, Now: l.cfg.Clock.Now()})
				if err != nil {
					return Result{}, err
				}
				row = r
				stale = false
				l.event(ctx, row, actor, "tms.write.ambiguous", map[string]any{"reason": "key_rotated", "key_generation": gen})
			}
			readBack = false // proven not landed: safe to send
		}

		if sends >= l.cfg.MaxSendsPerRun || time.Until(deadline) < l.cfg.MinSendBudget {
			return l.park(ctx, row, actor, lastErr)
		}
		st := store.WriteStatusSent
		r, err := store.UpdateWrite(l.dbctx(ctx), l.st.Pool, row.ID, store.WriteUpdate{Status: &st, AttemptsDelta: 1, Now: l.cfg.Clock.Now()})
		if err != nil {
			return Result{}, err
		}
		row = r
		l.event(ctx, row, actor, "tms.write.attempt", map[string]any{"attempt": row.Attempts, "lane": lane.String(), "key_generation": row.KeyGeneration})
		sends++

		sctx, cancel := context.WithDeadline(ctx, deadline)
		// No client-side same-key re-send after an outcome that may have
		// applied: the client returns ErrAmbiguous at once and the next
		// round reads back first (§5.2 step 5). A same-key re-send is only
		// safe if the TMS honours the key, which a lossy TMS may not.
		sctx = tms.WithAmbiguousWriteRetry(sctx, false)
		wr, err := send(sctx, client, lane, in, row, wireKey(row.IdempotencyKey, row.KeyGeneration))
		cancel()

		var ve *tms.ValidationError
		var ae *tms.APIError
		switch {
		case err == nil:
			if Matches(in, wr) {
				status := StatusSucceeded
				if row.AmbiguousSeen {
					status = StatusSucceededReconciled
				}
				return l.finishSucceeded(ctx, row, actor, wr, status, "response")
			}
			// A cached body for some other write (key reuse): not ours.
			stale, readBack = true, true
			lastErr = "RESPONSE_MISMATCH: TMS answered with a different write's response"
			if row, err = l.markAmbiguous(ctx, row, actor, "response_mismatch", lastErr, map[string]any{"awb_matches": wr.AWB == in.AWB}); err != nil {
				return Result{}, err
			}
		case errors.As(err, &ve):
			return l.finishRejected(ctx, row, in, actor, ve.Code, ve.Message)
		case errors.Is(err, tms.ErrOptedOut):
			if in.Action == ActionOptOut { // already opted out: the desired state holds
				return l.finishSucceeded(ctx, row, actor, tms.WriteResult{AWB: in.AWB, OptedOut: true}, StatusSucceededReconciled, EvidenceState)
			}
			return l.finishRejected(ctx, row, in, actor, codeOptedOut, "customer opted out")
		case errors.Is(err, tms.ErrAmbiguous):
			readBack = true
			lastErr = err.Error()
			if row, err = l.markAmbiguous(ctx, row, actor, "outcome_unknown", lastErr, nil); err != nil {
				return Result{}, err
			}
		case errors.Is(err, tms.ErrRateLimited), errors.Is(err, tms.ErrTransient), errors.Is(err, tms.ErrCircuitOpen),
			errors.Is(err, tms.ErrClosed), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			// Provably not applied by this send; earlier sends may still need read-back.
			lastErr = err.Error()
		case errors.As(err, &ae), errors.Is(err, tms.ErrMissingIdempotencyKey):
			return l.finishFailed(ctx, row, actor, err.Error())
		default: // unknown error class: assume it may have landed
			readBack = true
			lastErr = err.Error()
			if row, err = l.markAmbiguous(ctx, row, actor, "unknown_error", lastErr, nil); err != nil {
				return Result{}, err
			}
		}
		if !l.sleep(ctx, l.cfg.RetryPause, deadline) {
			return l.park(ctx, row, actor, lastErr)
		}
	}
}

// send makes one TMS write request. The note comes from the stored row, never
// from in, so every send of a write carries the same text.
func send(ctx context.Context, c TMSClient, lane tms.Lane, in Intent, row store.TMSWrite, key string) (tms.WriteResult, error) {
	switch p := in.Payload.(type) {
	case ReattemptPayload:
		return c.Reattempt(ctx, lane, in.AWB, tms.ReattemptReq{Date: p.Date, Slot: p.Slot, Note: wireNote(row.NoteTag, row.CourierNote)}, key)
	case AddressPayload:
		req := tms.AddressReq{Line1: p.Line1, City: p.City, Pincode: p.Pincode}
		if p.Landmark != "" {
			lm := p.Landmark
			req.Landmark = &lm
		}
		return c.UpdateAddress(ctx, lane, in.AWB, req, key)
	case PrepaidPayload:
		return c.SwitchPrepaid(ctx, lane, in.AWB, key)
	case RTOPayload:
		return c.ConfirmRTO(ctx, lane, in.AWB, tms.RTOReq{Reason: wireReason(row.NoteTag, row.CourierNote, p)}, key)
	case OptOutPayload:
		return c.OptOut(ctx, lane, in.AWB, key)
	}
	return tms.WriteResult{}, fmt.Errorf("%w: unsupported payload %T", ErrInvalidIntent, in.Payload)
}

// ---- state transitions (each its own short statement; no tx spans HTTP) ----

func (l *Ledger) markAmbiguous(ctx context.Context, row store.TMSWrite, actor, reason, lastErr string, extra map[string]any) (store.TMSWrite, error) {
	st, yes := store.WriteStatusAmbiguous, true
	r, err := store.UpdateWrite(l.dbctx(ctx), l.st.Pool, row.ID, store.WriteUpdate{Status: &st, AmbiguousSeen: &yes, LastError: &lastErr, Now: l.cfg.Clock.Now()})
	if err != nil {
		return row, err
	}
	p := map[string]any{"reason": reason, "error": lastErr}
	for k, v := range extra {
		p[k] = v
	}
	l.event(ctx, r, actor, "tms.write.ambiguous", p)
	return r, nil
}

func (l *Ledger) park(ctx context.Context, row store.TMSWrite, actor, lastErr string) (Result, error) {
	st, yes := store.WriteStatusPendingReconcile, true
	u := store.WriteUpdate{Status: &st, AmbiguousSeen: &yes, Now: l.cfg.Clock.Now()}
	if lastErr != "" {
		u.LastError = &lastErr
	}
	r, err := store.UpdateWrite(l.dbctx(ctx), l.st.Pool, row.ID, u)
	if err != nil {
		return Result{}, err
	}
	l.event(ctx, r, actor, "tms.write.ambiguous", map[string]any{"pending_reconcile": true, "error": lastErr, "attempts": r.Attempts})
	l.log.Info("tms write pending reconcile", "key", r.IdempotencyKey, "awb", r.AWB, "action", r.Action, "attempts", r.Attempts)
	return resultFromRow(r, false), nil
}

func (l *Ledger) finishSucceeded(ctx context.Context, row store.TMSWrite, actor string, wr tms.WriteResult, status Status, ev Evidence) (Result, error) {
	st, empty := string(status), ""
	resp, _ := json.Marshal(wr)
	r, err := store.UpdateWrite(l.dbctx(ctx), l.st.Pool, row.ID, store.WriteUpdate{Status: &st, LastError: &empty, Response: resp, Now: l.cfg.Clock.Now()})
	if err != nil {
		return Result{}, err
	}
	typ := "tms.write.succeeded"
	if status == StatusSucceededReconciled {
		typ = "tms.write.reconciled"
	}
	l.event(ctx, r, actor, typ, map[string]any{"status": st, "evidence": string(ev), "attempts": r.Attempts, "tms_status": wr.Status})
	if Action(r.Action) == ActionOptOut {
		l.suppress(ctx, r, "opt_out")
	}
	l.log.Info("tms write done", "key", r.IdempotencyKey, "awb", r.AWB, "action", r.Action, "status", st, "evidence", string(ev))
	return resultFromRow(r, false), nil
}

func (l *Ledger) finishRejected(ctx context.Context, row store.TMSWrite, in Intent, actor, code, msg string) (Result, error) {
	st, le := store.WriteStatusRejected, code+": "+msg
	r, err := store.UpdateWrite(l.dbctx(ctx), l.st.Pool, row.ID, store.WriteUpdate{Status: &st, LastError: &le, Now: l.cfg.Clock.Now()})
	if err != nil {
		return Result{}, err
	}
	l.event(ctx, r, actor, "tms.write.rejected", map[string]any{"code": code, "message": msg})
	if code == codeOptedOut {
		l.suppressPhone(ctx, r, in.PhoneHash, "tms_opted_out")
	}
	l.log.Info("tms write rejected", "key", r.IdempotencyKey, "awb", r.AWB, "action", r.Action, "code", code)
	return resultFromRow(r, false), nil
}

func (l *Ledger) finishFailed(ctx context.Context, row store.TMSWrite, actor, msg string) (Result, error) {
	st := store.WriteStatusFailed
	r, err := store.UpdateWrite(l.dbctx(ctx), l.st.Pool, row.ID, store.WriteUpdate{Status: &st, LastError: &msg, Now: l.cfg.Clock.Now()})
	if err != nil {
		return Result{}, err
	}
	l.event(ctx, r, actor, "tms.write.failed", map[string]any{"error": msg, "attempts": r.Attempts})
	l.log.Warn("tms write failed", "key", r.IdempotencyKey, "awb", r.AWB, "action", r.Action, "err", msg)
	return resultFromRow(r, false), nil
}

func (l *Ledger) suppress(ctx context.Context, row store.TMSWrite, reason string) {
	l.suppressPhone(ctx, row, "", reason)
}

func (l *Ledger) suppressPhone(ctx context.Context, row store.TMSWrite, phoneHash, reason string) {
	if err := suppressAWB(l.dbctx(ctx), l.st.Pool, row.TenantID, row.AWB, phoneHash, reason, l.cfg.Clock.Now()); err != nil {
		l.log.Warn("suppress after opt-out", "awb", row.AWB, "err", err)
	}
}

// event appends a timeline event; a failure is logged, never fatal (the
// tms_writes row is the source of truth).
func (l *Ledger) event(ctx context.Context, row store.TMSWrite, actor, typ string, payload map[string]any) {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["action"] = row.Action
	conv := row.ConversationID
	_, err := store.Append(l.dbctx(ctx), l.st.Pool, store.Event{
		ConversationID: &conv, AWB: row.AWB, At: l.cfg.Clock.Now(), Actor: actor, Type: typ,
		Payload: payload, CorrelationID: row.IdempotencyKey,
	})
	if err != nil {
		l.log.Warn("timeline append failed", "type", typ, "key", row.IdempotencyKey, "err", err)
	}
}

// dbctx detaches bookkeeping from the caller's cancellation: the outcome of
// a TMS call must be recorded even if the turn was abandoned.
func (l *Ledger) dbctx(ctx context.Context) context.Context {
	return context.WithoutCancel(ctx)
}

func (l *Ledger) leaseUntil(deadline time.Time) time.Time {
	left := time.Until(deadline)
	if left < 0 {
		left = 0
	}
	return l.cfg.Clock.Now().Add(left + l.cfg.LeaseMargin)
}

// sleep waits d unless ctx ends or the deadline would pass first.
func (l *Ledger) sleep(ctx context.Context, d time.Duration, deadline time.Time) bool {
	if time.Now().Add(d).After(deadline) {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func newToken() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func resultFromRow(w store.TMSWrite, replayed bool) Result {
	r := Result{
		WriteID: w.ID, IdempotencyKey: w.IdempotencyKey, NoteTag: w.NoteTag, CourierNote: w.CourierNote, ConversationID: w.ConversationID,
		AWB: w.AWB, Action: Action(w.Action), Replayed: replayed, Attempts: w.Attempts, LastError: w.LastError,
	}
	switch w.Status {
	case store.WriteStatusSucceeded, store.WriteStatusSucceededReconciled:
		r.Status = Status(w.Status)
		if len(w.ResponseJSON) > 0 {
			var wr tms.WriteResult
			if json.Unmarshal(w.ResponseJSON, &wr) == nil {
				r.WriteResult = &wr
			}
		}
	case store.WriteStatusRejected:
		r.Status = StatusRejected
		r.ValidationError = errorCode(w.LastError)
		if _, msg, ok := cutAfterColon(w.LastError); ok {
			r.ValidationMessage = msg
		}
	case store.WriteStatusFailed:
		r.Status = StatusFailed
	default:
		r.Status = StatusPendingReconcile
	}
	return r
}

func cutAfterColon(s string) (string, string, bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == ':' {
			j := i + 1
			if j < len(s) && s[j] == ' ' {
				j++
			}
			return s[:i], s[j:], true
		}
	}
	return s, "", false
}

// Get returns the stored outcome for an idempotency key (console, jobs).
func (l *Ledger) Get(ctx context.Context, key string) (Result, error) {
	w, err := store.GetWriteByKey(ctx, l.st.Pool, key)
	if err != nil {
		return Result{}, err
	}
	return resultFromRow(w, true), nil
}

var timeNow = time.Now
