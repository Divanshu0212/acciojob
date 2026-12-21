package tms

import (
	"context"
	"sync"
)

// DefaultPerPage is the page size the sweep uses (2,000 rows = 40 pages).
const DefaultPerPage = 50

// Cursor persists sweep progress: the last page fully processed for a
// (key, status) pair. 0 means "start from page 1". The poller backs this
// with Postgres; MemoryCursor is for tests and one-shot sweeps.
type Cursor interface {
	Load(ctx context.Context, keyFP, status string) (lastCompleted int, err error)
	Save(ctx context.Context, keyFP, status string, lastCompleted int) error
}

// MemoryCursor is an in-memory Cursor.
type MemoryCursor struct {
	mu sync.Mutex
	m  map[string]int
}

// Load implements Cursor.
func (m *MemoryCursor) Load(_ context.Context, keyFP, status string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.m[keyFP+"|"+status], nil
}

// Save implements Cursor.
func (m *MemoryCursor) Save(_ context.Context, keyFP, status string, last int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]int{}
	}
	m.m[keyFP+"|"+status] = last
	return nil
}

// SweepOptions configure Client.Sweep.
type SweepOptions struct {
	Status  string // "open" (default) or "closed"
	PerPage int    // default 50
	Cursor  Cursor // nil: always start at page 1, nothing persisted
	// OnPage, if set, is called with each page's not-yet-seen NDRs before
	// the cursor advances past that page (upsert here). An error stops the
	// sweep without advancing the cursor.
	OnPage func(ctx context.Context, page int, ndrs []NDR) error
	// MaxPages bounds one call (0 = no bound), e.g. to spread a backfill.
	MaxPages int
}

// SweepResult is what a sweep collected. On error it holds everything
// gathered so far; resume by calling Sweep again with the same Cursor.
type SweepResult struct {
	NDRs     []NDR // deduped by ndr_id within this call
	Pages    int   // pages fetched successfully
	LastPage int   // last completed page (the cursor value)
	Total    int   // TMS-reported total on the last page fetched
	Done     bool  // reached next_page == null; cursor reset to 0
}

// Sweep walks the NDR feed on lane (normally P2) following next_page until null, starting after
// the cursor's last completed page. After each page it calls OnPage and
// saves the cursor. When it reaches the end it resets the cursor to 0 so
// the next sweep starts over. NDRs that moved pages (the open feed shrinks
// as NDRs close) are deduped by ndr_id within the call; the caller's upsert
// must be idempotent across calls anyway.
func (c *Client) Sweep(ctx context.Context, lane Lane, o SweepOptions) (SweepResult, error) {
	if o.Status == "" {
		o.Status = NDRStatusOpen
	}
	if o.PerPage <= 0 {
		o.PerPage = DefaultPerPage
	}
	var res SweepResult
	start := 0
	if o.Cursor != nil {
		last, err := o.Cursor.Load(ctx, c.fp, o.Status)
		if err != nil {
			return res, err
		}
		start = last
	}
	res.LastPage = start
	seen := map[string]bool{}
	page := start + 1
	for {
		if o.MaxPages > 0 && res.Pages >= o.MaxPages {
			return res, nil
		}
		p, err := c.ListNDR(ctx, lane, o.Status, page, o.PerPage)
		if err != nil {
			return res, err
		}
		res.Pages++
		res.Total = p.Total
		fresh := make([]NDR, 0, len(p.Data))
		for _, n := range p.Data {
			if seen[n.NDRID] {
				continue
			}
			seen[n.NDRID] = true
			fresh = append(fresh, n)
		}
		if o.OnPage != nil {
			if err := o.OnPage(ctx, page, fresh); err != nil {
				return res, err
			}
		}
		res.NDRs = append(res.NDRs, fresh...)

		next := 0
		if p.NextPage != nil && *p.NextPage > page {
			next = *p.NextPage
		}
		if next == 0 {
			res.LastPage = 0
			res.Done = true
			if o.Cursor != nil {
				if err := o.Cursor.Save(ctx, c.fp, o.Status, 0); err != nil {
					return res, err
				}
			}
			return res, nil
		}
		res.LastPage = page
		if o.Cursor != nil {
			// Resume at next_page; the TMS's next_page is always page+1.
			if err := o.Cursor.Save(ctx, c.fp, o.Status, next-1); err != nil {
				return res, err
			}
		}
		page = next
	}
}
