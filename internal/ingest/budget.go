package ingest

import (
	"sync"
	"time"

	"github.com/Divanshu0212/acciojob/internal/clock"
)

// Budget is a sliding one-minute window of automatic conversation starts
// (INGEST_STARTS_PER_MIN). Each start costs ~2 P0 TMS calls in the engine
// plus one P2 status check here, so with the default 6/min starts use at
// most ~18 of the 24 req/min and live turns always keep headroom (P0 also
// jumps the queue in the client's limiter).
type Budget struct {
	mu     sync.Mutex
	perMin int
	clock  clock.Clock
	starts []time.Time
}

// NewBudget returns a budget of perMin starts per rolling minute.
func NewBudget(perMin int, clk clock.Clock) *Budget {
	if perMin <= 0 {
		perMin = 6
	}
	if clk == nil {
		clk = clock.Real{}
	}
	return &Budget{perMin: perMin, clock: clk}
}

func (b *Budget) pruneLocked(now time.Time) {
	i := 0
	for i < len(b.starts) && !b.starts[i].After(now.Add(-time.Minute)) {
		i++
	}
	b.starts = b.starts[i:]
}

// Available is how many starts the budget allows right now.
func (b *Budget) Available() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(b.clock.Now())
	return max(0, b.perMin-len(b.starts))
}

// Take consumes one start if available.
func (b *Budget) Take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock.Now()
	b.pruneLocked(now)
	if len(b.starts) >= b.perMin {
		return false
	}
	b.starts = append(b.starts, now)
	return true
}

// PerMinute is the configured rate.
func (b *Budget) PerMinute() int { return b.perMin }
