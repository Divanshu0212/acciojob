package engine

import (
	"context"
	"sync"
	"time"
)

// Scheduler is told about conversation timers. The source of truth is the
// conversation row (reminder_at / handoff_at) that DueSweep reads; a
// Scheduler (River later) only makes them fire on time.
type Scheduler interface {
	ScheduleReminder(ctx context.Context, convID string, at time.Time) error
	ScheduleHandoff(ctx context.Context, convID string, at time.Time) error
	Cancel(ctx context.Context, convID string) error
}

// NoopScheduler relies on DueSweep alone.
type NoopScheduler struct{}

// ScheduleReminder implements Scheduler.
func (NoopScheduler) ScheduleReminder(context.Context, string, time.Time) error { return nil }

// ScheduleHandoff implements Scheduler.
func (NoopScheduler) ScheduleHandoff(context.Context, string, time.Time) error { return nil }

// Cancel implements Scheduler.
func (NoopScheduler) Cancel(context.Context, string) error { return nil }

// Timer is one scheduled timer in MemoryScheduler.
type Timer struct {
	Kind string // "reminder" | "handoff"
	At   time.Time
}

// MemoryScheduler records timers in memory (tests, demos).
type MemoryScheduler struct {
	mu     sync.Mutex
	timers map[string][]Timer
	cancel map[string]int
}

// NewMemoryScheduler returns an empty scheduler.
func NewMemoryScheduler() *MemoryScheduler {
	return &MemoryScheduler{timers: map[string][]Timer{}, cancel: map[string]int{}}
}

// ScheduleReminder implements Scheduler.
func (m *MemoryScheduler) ScheduleReminder(_ context.Context, id string, at time.Time) error {
	m.add(id, Timer{Kind: "reminder", At: at})
	return nil
}

// ScheduleHandoff implements Scheduler.
func (m *MemoryScheduler) ScheduleHandoff(_ context.Context, id string, at time.Time) error {
	m.add(id, Timer{Kind: "handoff", At: at})
	return nil
}

// Cancel implements Scheduler.
func (m *MemoryScheduler) Cancel(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.timers, id)
	m.cancel[id]++
	return nil
}

func (m *MemoryScheduler) add(id string, t Timer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.timers[id] = append(m.timers[id], t)
}

// Timers returns the live timers of a conversation.
func (m *MemoryScheduler) Timers(id string) []Timer {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Timer(nil), m.timers[id]...)
}

// Cancels is how often Cancel was called for a conversation.
func (m *MemoryScheduler) Cancels(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cancel[id]
}
