package tms

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Lane is a request priority. One token bucket per API key is shared by all
// lanes; when tokens are scarce P0 is always served before P1 before P2.
type Lane int

const (
	// P0: a live customer turn (chat, eval hooks). Deadline-bound.
	P0 Lane = iota
	// P1: write-back and reconciliation.
	P1
	// P2: background polling and backfill.
	P2
	numLanes
)

func (l Lane) String() string {
	switch l {
	case P0:
		return "P0"
	case P1:
		return "P1"
	case P2:
		return "P2"
	}
	return fmt.Sprintf("Lane(%d)", int(l))
}

func (l Lane) valid() bool { return l >= P0 && l < numLanes }

// LaneStats is a snapshot of the dispatcher for the Resilience page.
type LaneStats struct {
	RPM             int
	Burst           int
	TokensAvailable float64   // approximate
	Waiting         [3]int    // by lane
	Granted         [3]uint64 // tokens handed out, by lane
	PausedUntil     time.Time // zero if not paused (429 Retry-After)
}

type ticket struct {
	lane    Lane
	ready   chan struct{}
	granted bool // guarded by dispatcher.mu
}

// dispatcher owns the limiter for one key. Callers enqueue a ticket and wait;
// a single goroutine hands out tokens highest-priority-first.
type dispatcher struct {
	lim   *rate.Limiter
	rpm   int
	burst int

	mu          sync.Mutex
	queues      [numLanes][]*ticket
	pausedUntil time.Time
	granted     [numLanes]uint64

	wake chan struct{}
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

func newDispatcher(rpm, burst int) *dispatcher {
	if rpm <= 0 {
		rpm = DefaultRPM
	}
	if burst <= 0 {
		burst = DefaultBurst
	}
	d := &dispatcher{
		lim:   rate.NewLimiter(rate.Limit(float64(rpm)/60.0), burst),
		rpm:   rpm,
		burst: burst,
		wake:  make(chan struct{}, 1),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	go d.run()
	return d
}

func (d *dispatcher) poke() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// acquire blocks until the caller holds one token for lane, ctx ends, or
// the dispatcher stops. A cancelled caller is removed from the queue.
func (d *dispatcher) acquire(ctx context.Context, lane Lane) error {
	if !lane.valid() {
		lane = P2
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Fail fast if a 429 pause outlasts the caller's deadline.
	d.mu.Lock()
	paused := d.pausedUntil
	d.mu.Unlock()
	if dl, ok := ctx.Deadline(); ok && paused.After(dl) {
		return &RateLimitedError{RetryAfter: time.Until(paused)}
	}

	t := &ticket{lane: lane, ready: make(chan struct{})}
	d.mu.Lock()
	d.queues[lane] = append(d.queues[lane], t)
	d.mu.Unlock()
	d.poke()

	select {
	case <-t.ready:
		return nil
	case <-ctx.Done():
		d.mu.Lock()
		granted := t.granted
		if !granted {
			d.removeLocked(t)
		}
		d.mu.Unlock()
		return ctx.Err() // a token granted at the same instant is wasted
	case <-d.stop:
		return ErrClosed
	}
}

func (d *dispatcher) removeLocked(t *ticket) {
	q := d.queues[t.lane]
	for i, x := range q {
		if x == t {
			d.queues[t.lane] = append(q[:i:i], q[i+1:]...)
			return
		}
	}
}

// pause stops all lanes until t (429 Retry-After). Extends, never shortens.
func (d *dispatcher) pause(until time.Time) {
	d.mu.Lock()
	if until.After(d.pausedUntil) {
		d.pausedUntil = until
	}
	d.mu.Unlock()
	d.poke()
}

func (d *dispatcher) hasWaitersLocked() bool {
	for _, q := range d.queues {
		if len(q) > 0 {
			return true
		}
	}
	return false
}

func (d *dispatcher) popLocked() *ticket {
	for l := range d.queues {
		if q := d.queues[l]; len(q) > 0 {
			t := q[0]
			d.queues[l] = q[1:]
			return t
		}
	}
	return nil
}

func (d *dispatcher) run() {
	defer close(d.done)
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	for {
		d.mu.Lock()
		now := time.Now()
		var wait time.Duration
		switch {
		case !d.hasWaitersLocked():
			wait = -1 // sleep until woken
		case d.pausedUntil.After(now):
			wait = d.pausedUntil.Sub(now)
		default:
			if tokens := d.lim.TokensAt(now); tokens >= 1 {
				if d.lim.AllowN(now, 1) {
					t := d.popLocked()
					t.granted = true
					d.granted[t.lane]++
					close(t.ready)
					d.mu.Unlock()
					continue
				}
				wait = time.Millisecond
			} else {
				wait = time.Duration((1 - tokens) / float64(d.lim.Limit()) * float64(time.Second))
				if wait < time.Millisecond {
					wait = time.Millisecond
				}
			}
		}
		d.mu.Unlock()

		if wait < 0 {
			select {
			case <-d.wake:
			case <-d.stop:
				return
			}
			continue
		}
		timer.Reset(wait)
		select {
		case <-timer.C:
		case <-d.wake: // new waiter or pause change: re-evaluate
			timer.Stop() // Go 1.23+ timers: no stale tick after Stop
		case <-d.stop:
			timer.Stop()
			return
		}
	}
}

func (d *dispatcher) close() {
	d.once.Do(func() { close(d.stop) })
	<-d.done
}

func (d *dispatcher) stats() LaneStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	s := LaneStats{RPM: d.rpm, Burst: d.burst, TokensAvailable: d.lim.TokensAt(now)}
	for l := range d.queues {
		s.Waiting[l] = len(d.queues[l])
		s.Granted[l] = d.granted[l]
	}
	if d.pausedUntil.After(now) {
		s.PausedUntil = d.pausedUntil
	}
	return s
}
