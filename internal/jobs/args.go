// Package jobs runs the background work on River (Postgres-backed queue):
// conversation timers (reminder → handoff), the reconcile pass of the write
// ledger, the DueSweep safety net, and NDR ingestion (poll, dispatch,
// webhook registration). docs/PLANNING.md §5.1–§5.3, §7.5.
//
// The conversation row stays the source of truth for timers (reminder_at /
// handoff_at): River only makes them fire on time, and every worker goes
// back through the engine, which re-checks the conversation's state under
// its lock. DueSweep (every 60s) catches anything a job missed.
package jobs

import (
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// Queues.
const (
	QueueDefault   = river.QueueDefault
	QueueReminders = "reminders"
	QueueReconcile = "reconcile"
	QueueIngest    = "ingest"
)

// Job kinds.
const (
	KindReminder        = "reminder"
	KindHandoff         = "handoff"
	KindDueSweep        = "due_sweep"
	KindReconcile       = "reconcile"
	KindIngestPoll      = "ingest_poll"
	KindIngestDispatch  = "ingest_dispatch"
	KindRegisterWebhook = "ingest_register_webhook"
	KindDeliveryCheck   = "delivery_check"
)

// timerStates are the states in which a reminder/handoff job counts as
// "the" job of its conversation: at most one such job per (conversation,
// kind). Completed/cancelled/discarded ones do not block a new timer.
var timerStates = []rivertype.JobState{
	rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
	rivertype.JobStateScheduled, rivertype.JobStateRetryable,
}

// timerUnique: one live job per (kind, conversation_id).
var timerUnique = river.UniqueOpts{ByArgs: true, ByState: timerStates}

// singletonUnique: one live job per kind (periodic jobs never pile up
// behind a slow run).
var singletonUnique = river.UniqueOpts{ByState: timerStates}

// ReminderArgs fires the one no-reply reminder of a conversation.
type ReminderArgs struct {
	ConversationID string `json:"conversation_id" river:"unique"`
}

// Kind implements river.JobArgs.
func (ReminderArgs) Kind() string { return KindReminder }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ReminderArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueReminders, MaxAttempts: 5, UniqueOpts: timerUnique}
}

// HandoffArgs hands a still-silent conversation to ops.
type HandoffArgs struct {
	ConversationID string `json:"conversation_id" river:"unique"`
}

// Kind implements river.JobArgs.
func (HandoffArgs) Kind() string { return KindHandoff }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (HandoffArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueReminders, MaxAttempts: 5, UniqueOpts: timerUnique}
}

// DueSweepArgs runs engine.DueSweep (safety net, periodic).
type DueSweepArgs struct{}

// Kind implements river.JobArgs.
func (DueSweepArgs) Kind() string { return KindDueSweep }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (DueSweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueDefault, MaxAttempts: 1, UniqueOpts: singletonUnique}
}

// ReconcileArgs runs Ledger.ReconcilePending → engine.HandleReconciled (periodic).
type ReconcileArgs struct{}

// Kind implements river.JobArgs.
func (ReconcileArgs) Kind() string { return KindReconcile }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ReconcileArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueReconcile, MaxAttempts: 1, UniqueOpts: singletonUnique}
}

// DeliveryCheckArgs looks up what became of booked re-attempts (periodic).
type DeliveryCheckArgs struct{}

// Kind implements river.JobArgs.
func (DeliveryCheckArgs) Kind() string { return KindDeliveryCheck }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (DeliveryCheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueDefault, MaxAttempts: 1, UniqueOpts: singletonUnique}
}

// IngestPollArgs runs one bounded poll of the NDR feed (periodic, lane P2).
type IngestPollArgs struct{}

// Kind implements river.JobArgs.
func (IngestPollArgs) Kind() string { return KindIngestPoll }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (IngestPollArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueIngest, MaxAttempts: 1, UniqueOpts: singletonUnique}
}

// IngestDispatchArgs runs one automatic start round (periodic).
type IngestDispatchArgs struct{}

// Kind implements river.JobArgs.
func (IngestDispatchArgs) Kind() string { return KindIngestDispatch }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (IngestDispatchArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueIngest, MaxAttempts: 1, UniqueOpts: singletonUnique}
}

// RegisterWebhookArgs registers the ndr.created webhook. URLHash (not the
// URL, which may carry the shared secret) makes it once per URL: completed
// jobs count for uniqueness until River's cleaner removes them.
type RegisterWebhookArgs struct {
	URLHash string `json:"url_hash" river:"unique"`
}

// Kind implements river.JobArgs.
func (RegisterWebhookArgs) Kind() string { return KindRegisterWebhook }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RegisterWebhookArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueIngest, MaxAttempts: 10, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}
