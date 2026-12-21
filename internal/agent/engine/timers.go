package engine

import (
	"context"
	"errors"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// FireReminder sends the one no-reply reminder if it is due (or force),
// only when the customer never replied, the conversation is agent-owned,
// open, not opted out and not killed, and (unless force or the channel is
// exempt) inside the contact window — otherwise it is moved to the next
// window start. The reminder never goes twice (reminder_sent_at).
func (e *Engine) FireReminder(ctx context.Context, convID string, force bool) ([]store.Message, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cfg.TurnDeadline)
	defer cancel()
	unlock, err := e.locks.lock(ctx, convID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	t, err := e.load(ctx, convID)
	if err != nil {
		return nil, err
	}
	c := &t.conv
	if c.ReminderSentAt != nil || c.ReminderAt == nil {
		return nil, nil
	}
	if !force && c.ReminderAt.After(t.now) {
		return nil, nil
	}
	if c.LastInboundAt != nil || c.Owner != store.OwnerAgent || store.Closed(c.State) || c.State != store.StateOpened ||
		c.HasFlag(store.FlagOptedOut) {
		c.ReminderAt = nil // nothing to remind about any more
		return nil, t.persist()
	}
	if k, err := e.killed(ctx, t.brand); err == nil && k {
		c.ReminderAt = nil
		c.State = store.StateHandedToOps
		c.SetFlag(store.FlagNeedsHuman)
		t.event(store.ActorSystem, "kill_switch", map[string]any{"routed_to": "ops"}, "")
		return nil, t.persist()
	}
	if !force && !e.inContactWindow(*c, t.brand, t.now) {
		at := e.nextContact(*c, t.brand, t.now)
		c.ReminderAt = &at
		t.event(store.ActorSystem, "reminder.deferred", map[string]any{"until": at, "reason": "quiet_hours"}, "")
		if err := e.sched.ScheduleReminder(ctx, c.ID, at); err != nil {
			e.log.Warn("schedule reminder", "err", err)
		}
		return nil, t.persist()
	}
	r, ok := t.pendingReply()
	rem := reply{id: templates.Reminder}
	if ok {
		rem.chips = r.chips
	}
	t.say(rem)
	now := t.now
	c.ReminderSentAt = &now
	c.ReminderAt = nil
	c.State = store.StateReminded
	settings, _ := store.GetSettings(ctx, e.st.Pool)
	gap := e.handoffDelay(t.brand, settings) - e.reminderDelay(t.brand, settings)
	if gap < time.Second {
		gap = time.Second
	}
	h := now.Add(gap)
	c.HandoffAt = &h
	if err := e.sched.ScheduleHandoff(ctx, c.ID, h); err != nil {
		e.log.Warn("schedule handoff", "err", err)
	}
	t.event(store.ActorSystem, "reminder.sent", map[string]any{"forced": force, "handoff_at": h}, "")
	return t.sent(), t.persist()
}

// FireHandoff hands a still-silent conversation to ops after the reminder.
func (e *Engine) FireHandoff(ctx context.Context, convID string, force bool) ([]store.Message, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cfg.TurnDeadline)
	defer cancel()
	unlock, err := e.locks.lock(ctx, convID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	t, err := e.load(ctx, convID)
	if err != nil {
		return nil, err
	}
	c := &t.conv
	if c.HandedOffAt != nil || c.HandoffAt == nil {
		return nil, nil
	}
	if !force && c.HandoffAt.After(t.now) {
		return nil, nil
	}
	if c.LastInboundAt != nil || c.State != store.StateReminded || c.Owner != store.OwnerAgent || c.HasFlag(store.FlagOptedOut) {
		c.HandoffAt = nil
		return nil, t.persist()
	}
	now := t.now
	c.HandedOffAt = &now
	c.HandoffAt = nil
	c.State = store.StateHandedToOps
	c.SetFlag(store.FlagNeedsHuman)
	if force || e.inContactWindow(*c, t.brand, now) {
		t.say(reply{id: templates.HandedToOps})
	}
	t.event(store.ActorSystem, "handoff.ops", map[string]any{"reason": "no_reply", "forced": force}, "")
	return t.sent(), t.persist()
}

// Tick fires this conversation's next pending timer now (eval/demo helper):
// the reminder first, then on a later tick the handoff.
func (e *Engine) Tick(ctx context.Context, convID string) ([]store.Message, error) {
	c, err := store.GetConversation(ctx, e.st.Pool, convID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	switch {
	case c.ReminderSentAt == nil && c.ReminderAt != nil:
		return e.FireReminder(ctx, convID, true)
	case c.HandedOffAt == nil && c.HandoffAt != nil:
		return e.FireHandoff(ctx, convID, true)
	}
	return nil, nil
}

// DueSweep fires every reminder/handoff due at now (DB-driven, so it works
// across restarts and replicas). It returns how many timers it looked at.
func (e *Engine) DueSweep(ctx context.Context, now time.Time) (int, error) {
	ids, err := store.ListDueTimers(ctx, e.st.Pool, now, 200)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		c, err := store.GetConversation(ctx, e.st.Pool, id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if c.ReminderSentAt == nil && c.ReminderAt != nil && !c.ReminderAt.After(now) {
			if _, err := e.FireReminder(ctx, id, false); err != nil {
				errs = append(errs, err)
			}
		}
		if c.HandedOffAt == nil && c.HandoffAt != nil && !c.HandoffAt.After(now) {
			if _, err := e.FireHandoff(ctx, id, false); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return len(ids), errors.Join(errs...)
}
