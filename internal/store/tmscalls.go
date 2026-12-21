package store

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Divanshu0212/acciojob/internal/tms"
)

// CallRecorderConfig configures a CallRecorder. Zero fields take defaults.
type CallRecorderConfig struct {
	Buffer        int           // channel capacity (default 4096)
	BatchSize     int           // rows per INSERT (default 200)
	FlushInterval time.Duration // max delay before a partial batch is written (default 1s)
	Now           func() time.Time
	Logger        *slog.Logger
}

type callRow struct {
	rec      tms.CallRecord
	keyFP    string
	tenantID *string
	at       time.Time
}

// CallRecorder is a tms.Observer that writes every TMS attempt to
// tms_calls. OnCall never blocks: records go into a buffered channel that a
// background goroutine drains in batches; when the buffer is full the record
// is dropped and counted (Dropped). Close flushes what is buffered.
//
// tms.CallRecord carries no key fingerprint, so a recorder used directly
// as an Observer stamps DefaultKeyFP; use ForKey to get a per-key observer
// (sharing the same buffer and flusher) when clients are built per key.
type CallRecorder struct {
	db  DBTX
	cfg CallRecorderConfig
	ch  chan callRow

	defaultFP     string
	defaultTenant *string

	dropped, written, failed atomic.Uint64

	closeOnce sync.Once
	mu        sync.RWMutex // guards closed vs. sends on ch
	closed    bool
	done      chan struct{}
}

// NewCallRecorder starts the flusher. keyFP/tenantID are stamped on records
// that arrive through the recorder's own OnCall (tenantID may be "").
func NewCallRecorder(db DBTX, keyFP, tenantID string, cfg CallRecorderConfig) *CallRecorder {
	if cfg.Buffer <= 0 {
		cfg.Buffer = 4096
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 200
	}
	if cfg.BatchSize > 5000 { // 11 params per row; Postgres allows 65535
		cfg.BatchSize = 5000
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if keyFP == "" {
		keyFP = "unknown"
	}
	r := &CallRecorder{db: db, cfg: cfg, ch: make(chan callRow, cfg.Buffer), defaultFP: keyFP, done: make(chan struct{})}
	if tenantID != "" {
		r.defaultTenant = &tenantID
	}
	go r.loop()
	return r
}

// OnCall implements tms.Observer.
// OnCall prefers the key fingerprint and tenant stamped by the client, so a
// single Registry-wide observer attributes calls per key; it falls back to
// the recorder defaults when the client did not set them.
func (r *CallRecorder) OnCall(rec tms.CallRecord) {
	fp, tid := r.defaultFP, r.defaultTenant
	if rec.KeyFP != "" {
		fp = rec.KeyFP
	}
	if rec.TenantID != "" {
		t := rec.TenantID
		tid = &t
	}
	r.enqueue(rec, fp, tid)
}

// ForKey returns an observer that stamps keyFP and tenantID ("" = NULL).
func (r *CallRecorder) ForKey(keyFP, tenantID string) tms.Observer {
	var tid *string
	if tenantID != "" {
		tid = &tenantID
	}
	return tms.ObserverFunc(func(rec tms.CallRecord) { r.enqueue(rec, keyFP, tid) })
}

func (r *CallRecorder) enqueue(rec tms.CallRecord, fp string, tid *string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		r.dropped.Add(1)
		return
	}
	select {
	case r.ch <- callRow{rec: rec, keyFP: fp, tenantID: tid, at: r.cfg.Now()}:
	default:
		r.dropped.Add(1)
	}
}

// Dropped is how many records were discarded (buffer full or closed).
func (r *CallRecorder) Dropped() uint64 { return r.dropped.Load() }

// Written is how many rows were inserted.
func (r *CallRecorder) Written() uint64 { return r.written.Load() }

// Close stops accepting records, flushes the buffer and waits for the
// flusher to exit.
func (r *CallRecorder) Close() {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		close(r.ch)
		r.mu.Unlock()
		<-r.done
	})
}

func (r *CallRecorder) loop() {
	defer close(r.done)
	t := time.NewTicker(r.cfg.FlushInterval)
	defer t.Stop()
	batch := make([]callRow, 0, r.cfg.BatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := r.insert(ctx, batch); err != nil {
			r.failed.Add(uint64(len(batch)))
			r.cfg.Logger.Warn("tms_calls flush failed", "rows", len(batch), "err", err)
		} else {
			r.written.Add(uint64(len(batch)))
		}
		cancel()
		batch = batch[:0]
	}
	for {
		select {
		case row, ok := <-r.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, row)
			if len(batch) >= r.cfg.BatchSize {
				flush()
			}
		case <-t.C:
			flush()
		}
	}
}

func (r *CallRecorder) insert(ctx context.Context, rows []callRow) error {
	const cols = 10
	var sb strings.Builder
	sb.WriteString(`INSERT INTO tms_calls (tenant_id, key_fp, method, path, lane, status, error, latency_ms, attempt, idempotency_key, at) VALUES `)
	args := make([]any, 0, len(rows)*(cols+1))
	for i, row := range rows {
		if i > 0 {
			sb.WriteString(", ")
		}
		n := len(args)
		fmt.Fprintf(&sb, "($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)",
			n+1, n+2, n+3, n+4, n+5, n+6, n+7, n+8, n+9, n+10, n+11)
		rec := row.rec
		var status, errText, idem any
		if rec.Status != 0 {
			status = rec.Status
		}
		if rec.Err != "" {
			errText = truncate(rec.Err, 500)
		}
		if rec.IdempotencyKey != "" {
			idem = rec.IdempotencyKey
		}
		lane := rec.Lane.String()
		if lane != "P0" && lane != "P1" && lane != "P2" {
			lane = "P2"
		}
		attempt := rec.Attempt
		if attempt <= 0 {
			attempt = 1
		}
		args = append(args, row.tenantID, row.keyFP, rec.Method, truncate(rec.Path, 500), lane, status, errText,
			int(rec.Latency/time.Millisecond), attempt, idem, row.at)
	}
	_, err := r.db.Exec(ctx, sb.String(), args...)
	return err
}

var _ tms.Observer = (*CallRecorder)(nil)
