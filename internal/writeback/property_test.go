package writeback_test

import (
	"context"
	"flag"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// limitRapidChecks lowers rapid's default 100 iterations (each one does real
// HTTP + Postgres work) unless -rapid.checks was given explicitly.
func limitRapidChecks(t *testing.T, n int) {
	t.Helper()
	set := false
	flag.Visit(func(f *flag.Flag) { set = set || f.Name == "rapid.checks" })
	if set {
		return
	}
	f := flag.Lookup("rapid.checks")
	if f == nil {
		return
	}
	old := f.Value.String()
	require.NoError(t, f.Value.Set(fmt.Sprint(n)))
	t.Cleanup(func() { _ = f.Value.Set(old) })
}

// TestExactlyOnceUnderChaos: random fault schedules (500s, lost responses,
// 429s, latency), random deadlines, random repeated and concurrent
// Execute / ReconcilePending calls. Invariants:
//   - at every point, each AWB has ≤ 1 REATTEMPT_SCHEDULED (none other than ours);
//   - an unconfirmed intent never reaches the TMS;
//   - after faults clear and reconciliation runs, each confirmed intent has
//     exactly 1 tagged REATTEMPT_SCHEDULED and a SUCCEEDED* row, and the
//     event carries the courier note stored with the write.
//
// It runs twice: against a TMS that honours Idempotency-Key (the sandbox)
// and one that ignores it (a lossy grader TMS), where only read-back-before-
// resend keeps the write exactly-once.
func TestExactlyOnceUnderChaos(t *testing.T) {
	if testing.Short() {
		t.Skip("property test")
	}
	for _, ignore := range []bool{false, true} {
		t.Run(fmt.Sprintf("ignoreIdempotency=%v", ignore), func(t *testing.T) {
			exactlyOnceUnderChaos(t, ignore)
		})
	}
}

func exactlyOnceUnderChaos(t *testing.T, ignoreIdempotency bool) {
	limitRapidChecks(t, 25)
	w := newWorld(t)
	w.fake.SetIgnoreIdempotency(ignoreIdempotency)
	ctx := context.Background()
	slots := []string{"morning", "afternoon", "evening"}

	rapid.Check(t, func(rt *rapid.T) {
		e := w.newTenant(t, envOpt{
			maxAttempts: rapid.IntRange(1, 3).Draw(rt, "clientAttempts"),
			breaker:     tms.BreakerSettings{ConsecutiveFailures: 3, OpenFor: 5 * time.Millisecond},
		})
		n := rapid.IntRange(1, 3).Draw(rt, "intents")
		intents := make([]writeback.Intent, n)
		for i := range intents {
			intents[i] = e.intent(t, i, reattempt(goodDate, rapid.SampledFrom(slots).Draw(rt, "slot")))
		}
		unconfirmed := e.intent(t, n, reattempt(goodDate, "morning"))

		check := func(stage string) {
			for _, in := range intents {
				if c := w.fake.CountEvents(in.AWB, tms.EventReattemptScheduled); c > 1 {
					rt.Fatalf("%s: AWB %s has %d REATTEMPT_SCHEDULED events", stage, in.AWB, c)
				}
			}
			if c := len(w.fake.Timeline(unconfirmed.AWB)); c != 1 {
				rt.Fatalf("%s: unconfirmed AWB timeline changed (%d entries)", stage, c)
			}
		}
		// Every call brings a different courier note (facts change between a
		// send and its retry); the first one recorded must be the one sent.
		calls := 0
		exec := func(in writeback.Intent, d time.Duration) {
			calls++
			in.CourierNote = fmt.Sprintf("Instruction %d.", calls)
			_, err := e.ledger.Execute(ctx, in, confirmed(in, d))
			if err != nil {
				rt.Fatalf("Execute: %v", err)
			}
		}

		ops := rapid.IntRange(1, 7).Draw(rt, "ops")
		for op := 0; op < ops; op++ {
			w.fake.Chaos().Set(tmsfake.Faults{
				P500:          rapid.Float64Range(0, 0.5).Draw(rt, "p500"),
				PLostResponse: rapid.Float64Range(0, 0.5).Draw(rt, "pLost"),
				P429:          rapid.Float64Range(0, 0.3).Draw(rt, "p429"),
				Latency:       time.Duration(rapid.IntRange(0, 3).Draw(rt, "latencyMs")) * time.Millisecond,
				RetryAfter:    time.Millisecond,
				WritesOnly:    rapid.Bool().Draw(rt, "writesOnly"),
				LostMode:      tmsfake.LostMode(rapid.IntRange(0, 1).Draw(rt, "lostMode")),
				Seed:          rapid.Uint64Range(1, 1<<40).Draw(rt, "seed"),
			})
			deadline := time.Duration(rapid.IntRange(20, 400).Draw(rt, "deadlineMs")) * time.Millisecond
			switch rapid.IntRange(0, 3).Draw(rt, "kind") {
			case 0, 1:
				exec(intents[rapid.IntRange(0, n-1).Draw(rt, "which")], deadline)
			case 2: // two callers with the same intent at once
				in := intents[rapid.IntRange(0, n-1).Draw(rt, "which")]
				calls++
				in.CourierNote = fmt.Sprintf("Instruction %d.", calls)
				var wg sync.WaitGroup
				for range 2 {
					wg.Go(func() { _, _ = e.ledger.Execute(ctx, in, confirmed(in, deadline)) })
				}
				wg.Wait()
			case 3:
				if _, err := e.ledger.ReconcilePending(ctx, 20); err != nil {
					rt.Fatalf("ReconcilePending: %v", err)
				}
			}
			if rapid.Bool().Draw(rt, "tryUnconfirmed") {
				_, err := e.ledger.Execute(ctx, unconfirmed, writeback.ExecOpts{Lane: tms.P0, Deadline: time.Now().Add(deadline),
					ConfirmedHash: writeback.ConfirmHash(reattempt(goodDate, "evening"))})
				if err == nil {
					rt.Fatalf("unconfirmed intent was accepted")
				}
			}
			check(fmt.Sprintf("op %d", op))
		}

		// Faults clear: every confirmed intent must end exactly once.
		w.fake.Chaos().Set(tmsfake.Faults{})
		w.fake.Chaos().ClearScript()
		time.Sleep(10 * time.Millisecond) // let the breaker half-open
		for _, in := range intents {
			exec(in, 5*time.Second)
		}
		for range 3 {
			if _, err := e.ledger.ReconcilePending(ctx, 50); err != nil {
				rt.Fatalf("final ReconcilePending: %v", err)
			}
		}
		check("final")
		for _, in := range intents {
			if c := w.taggedReattempts(in.AWB, in.NoteTag()); c != 1 {
				rt.Fatalf("AWB %s: %d tagged reattempts after reconcile, want 1", in.AWB, c)
			}
			row, err := store.GetWriteByKey(ctx, w.pool, in.Key())
			if err != nil {
				rt.Fatalf("row: %v", err)
			}
			if row.Status != store.WriteStatusSucceeded && row.Status != store.WriteStatusSucceededReconciled {
				rt.Fatalf("AWB %s: final status %s (%s)", in.AWB, row.Status, row.LastError)
			}
			if c := w.taggedReattempts(in.AWB, in.NoteTag()+" | "+row.CourierNote); row.CourierNote == "" || c != 1 {
				rt.Fatalf("AWB %s: %d events with the stored note %q, want 1", in.AWB, c, row.CourierNote)
			}
		}
	})
}
