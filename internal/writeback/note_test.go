package writeback_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// noteSpy records the note of every re-attempt request the ledger makes,
// including the ones the TMS never answers.
type noteSpy struct {
	writeback.TMSClient
	mu    sync.Mutex
	notes []string
}

func (s *noteSpy) Reattempt(ctx context.Context, lane tms.Lane, awb string, req tms.ReattemptReq, key string) (tms.WriteResult, error) {
	s.mu.Lock()
	s.notes = append(s.notes, req.Note)
	s.mu.Unlock()
	return s.TMSClient.Reattempt(ctx, lane, awb, req, key)
}

func spied(o envOpt) (envOpt, *noteSpy) {
	spy := &noteSpy{}
	o.wrap = func(c writeback.TMSClient) writeback.TMSClient { spy.TMSClient = c; return spy }
	return o, spy
}

func (w *world) details(awb, event string) []string {
	var out []string
	for _, e := range w.fake.Timeline(awb) {
		if e.Event == event {
			out = append(out, e.Detail)
		}
	}
	return out
}

const instruction = "Morning slot (subah). Customer says nobody came last time, please call on arrival."

func TestCourierNoteReachesTheTimeline(t *testing.T) {
	w := newWorld(t)
	e := w.newTenant(t, envOpt{})
	ctx := context.Background()

	run := func(i int, p writeback.Payload, note string) (writeback.Intent, writeback.Result) {
		in := e.intent(t, i, p)
		in.CourierNote = note
		res, err := e.ledger.Execute(ctx, in, confirmed(in, 5*time.Second))
		require.NoError(t, err)
		require.Equal(t, writeback.StatusSucceeded, res.Status)
		return in, res
	}
	t.Run("reattempt", func(t *testing.T) {
		in, res := run(0, reattempt(goodDate, "morning"), instruction)
		assert.Equal(t, []string{goodDate + " morning: " + in.NoteTag() + " | " + instruction}, w.details(in.AWB, tms.EventReattemptScheduled))
		assert.Equal(t, instruction, res.CourierNote)
	})
	t.Run("rto", func(t *testing.T) {
		in, _ := run(1, writeback.RTOPayload{Reason: "NOT_ORDERED"}, "Customer says not ordered.")
		assert.Equal(t, []string{in.NoteTag() + " | Customer says not ordered."}, w.details(in.AWB, tms.EventRTOConfirmed))
	})
	t.Run("without an instruction", func(t *testing.T) {
		in, _ := run(2, reattempt(goodDate, "morning"), "")
		assert.Equal(t, []string{goodDate + " morning: " + in.NoteTag()}, w.details(in.AWB, tms.EventReattemptScheduled))
		in, _ = run(3, writeback.RTOPayload{Reason: "NOT_ORDERED"}, "")
		assert.Equal(t, []string{in.NoteTag() + " NOT_ORDERED"}, w.details(in.AWB, tms.EventRTOConfirmed))
	})
	t.Run("too long", func(t *testing.T) {
		in, res := run(4, reattempt(goodDate, "morning"), strings.Repeat("instruction\n", 40))
		note := strings.TrimPrefix(w.details(in.AWB, tms.EventReattemptScheduled)[0], goodDate+" morning: ")
		assert.Equal(t, in.NoteTag()+" | "+res.CourierNote, note)
		assert.LessOrEqual(t, utf8.RuneCountInString(note), 200, "the sandbox cuts a note at 200 characters")
		assert.True(t, strings.HasSuffix(note, " instruction…"), note)
	})
	t.Run("other writes have no note", func(t *testing.T) {
		_, res := run(5, writeback.PrepaidPayload{}, instruction)
		assert.Empty(t, res.CourierNote)
	})
}

func TestCourierNoteIsNotPartOfTheIntent(t *testing.T) {
	a := writeback.Intent{TenantID: "t", TenantFP: "fp", ConversationID: "c", AWB: "A1", NDRID: "N1",
		Action: writeback.ActionReattempt, Payload: reattempt(goodDate, "morning")}
	b := a
	b.CourierNote = instruction
	assert.Equal(t, a.Key(), b.Key())
	assert.Equal(t, a.NoteTag(), b.NoteTag())
}

// The TMS applies the write and loses the response: the ledger finds it by
// its tag although the note now goes on after it. Holds with and without a
// TMS that honours the Idempotency-Key.
func TestLostResponseWithCourierNote(t *testing.T) {
	for _, ignoreKey := range []bool{false, true} {
		for _, mode := range []tmsfake.LostMode{tmsfake.LostHijack, tmsfake.Lost504} {
			t.Run(map[bool]string{false: "key honoured", true: "key ignored"}[ignoreKey]+"/"+
				map[tmsfake.LostMode]string{tmsfake.LostHijack: "hijack", tmsfake.Lost504: "504"}[mode], func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				w.fake.SetIgnoreIdempotency(ignoreKey)
				o, spy := spied(envOpt{maxAttempts: 3})
				e := w.newTenant(t, o)
				in := e.intent(t, 0, reattempt(goodDate, "morning"))
				in.CourierNote = instruction
				w.fake.Chaos().Set(tmsfake.Faults{LostMode: mode})
				w.fake.Chaos().Enqueue(tmsfake.FaultLost)

				res, err := e.ledger.Execute(context.Background(), in, confirmed(in, 5*time.Second))
				require.NoError(t, err)
				assert.Equal(t, writeback.StatusSucceededReconciled, res.Status)
				assert.Equal(t, []string{goodDate + " morning: " + in.NoteTag() + " | " + instruction}, w.details(in.AWB, tms.EventReattemptScheduled))
				assert.Len(t, spy.notes, 1, "found by read-back, not sent again")
			})
		}
	}
}

// The write fails until the deadline. Before the reconciler gets to it the
// facts change, so a replay brings another note. Every send, before and
// after, must still carry the note recorded first.
func TestRetryAndReconcileSendTheStoredNote(t *testing.T) {
	for _, ignoreKey := range []bool{false, true} {
		t.Run(map[bool]string{false: "key honoured", true: "key ignored"}[ignoreKey], func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.fake.SetIgnoreIdempotency(ignoreKey)
			o, spy := spied(envOpt{})
			e := w.newTenant(t, o)
			ctx := context.Background()
			in := e.intent(t, 0, reattempt(goodDate, "evening"))
			in.CourierNote = instruction
			w.fake.Chaos().Set(tmsfake.Faults{P500: 1, WritesOnly: true})
			res, err := e.ledger.Execute(ctx, in, confirmed(in, 200*time.Millisecond))
			require.NoError(t, err)
			require.Equal(t, writeback.StatusPendingReconcile, res.Status)

			later := in
			later.CourierNote = "Another instruction."
			res, err = e.ledger.Execute(ctx, later, confirmed(later, 100*time.Millisecond))
			require.NoError(t, err)
			require.Equal(t, writeback.StatusPendingReconcile, res.Status)
			assert.Equal(t, instruction, res.CourierNote)
			require.Empty(t, w.details(in.AWB, tms.EventReattemptScheduled))

			w.fake.Chaos().Set(tmsfake.Faults{})
			done, err := e.ledger.ReconcilePending(ctx, 10)
			require.NoError(t, err)
			require.Len(t, done, 1)
			assert.Equal(t, writeback.StatusSucceededReconciled, done[0].Status)
			want := in.NoteTag() + " | " + instruction
			assert.Equal(t, []string{goodDate + " evening: " + want}, w.details(in.AWB, tms.EventReattemptScheduled))
			assert.Greater(t, len(spy.notes), 1)
			for _, n := range spy.notes {
				assert.Equal(t, want, n)
			}
		})
	}
}
