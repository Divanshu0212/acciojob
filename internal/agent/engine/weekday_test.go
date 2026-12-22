package engine_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// rescheduleScript is a fixed customer script: the turns are sent whatever
// the agent answers, and the last one is a plain yes.
type rescheduleScript struct {
	name, lang, reason string
	turns              []string
	offset             int // the day asked for, in days from today
	slot               string
}

// bookable is the TMS window as this test understands it, on purpose not
// taken from internal/agent/datewin: today..today+3 IST, never a Sunday, and
// today only while the slot's booking cut-off is ahead.
func bookable(now, day time.Time, slot string) bool {
	today := midnight(now)
	if day.Before(today) || day.After(today.AddDate(0, 0, 3)) || day.Weekday() == time.Sunday {
		return false
	}
	cutoff := map[string]int{"morning": 12, "afternoon": 16, "evening": 20}[slot]
	return day.After(today) || now.Hour() < cutoff
}

func midnight(t time.Time) time.Time {
	t = t.In(clock.IST)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, clock.IST)
}

// wantAttempt is the delivery the customer's yes must book: the day and slot
// asked for when bookable, else the one the agent has to propose.
func wantAttempt(t *testing.T, now time.Time, offset int, slot string) (want tms.NextAttempt, moved bool) {
	t.Helper()
	today := midnight(now)
	asked := today.AddDate(0, 0, offset)
	at := func(d time.Time, s string) tms.NextAttempt {
		return tms.NextAttempt{Date: d.Format("2006-01-02"), Slot: s}
	}
	if bookable(now, asked, slot) {
		return at(asked, slot), false
	}
	if offset == 0 { // a later slot today comes before another day
		later := map[string][]string{"morning": {"afternoon", "evening"}, "afternoon": {"evening"}}[slot]
		for _, s := range later {
			if bookable(now, asked, s) {
				return at(asked, s), true
			}
		}
	}
	for d := asked; !d.After(today.AddDate(0, 0, 3)); d = d.AddDate(0, 0, 1) {
		if bookable(now, d, slot) {
			return at(d, slot), true
		}
	}
	for d := asked; !d.Before(today); d = d.AddDate(0, 0, -1) {
		if bookable(now, d, slot) {
			return at(d, slot), true
		}
	}
	t.Fatalf("no bookable day for %+d %s at %s", offset, slot, now)
	return
}

// everyWeekday runs the scripts on each of the 7 weekdays at 10:30 and 21:30
// IST, each time against a fresh fake TMS. With a stride above 1 each weekday
// and time gets every stride-th script, a different part of the list each
// time.
func everyWeekday(t *testing.T, all []rescheduleScript, stride int) {
	monday := time.Date(2026, 12, 21, 0, 0, 0, 0, clock.IST)
	for d := range 7 {
		for _, tod := range []time.Duration{10*time.Hour + 30*time.Minute, 21*time.Hour + 30*time.Minute} {
			now := monday.AddDate(0, 0, d).Add(tod)
			var scripts []rescheduleScript
			for i := d % stride; i < len(all); i += stride {
				scripts = append(scripts, all[i])
			}
			t.Run(now.Format("Mon 15:04"), func(t *testing.T) {
				t.Parallel()
				h := enginetest.New(t, enginetest.Options{Now: now})
				ok, moved := 0, 0
				for _, s := range scripts {
					h.FreshTenant()
					problems, m := runScript(t, h, s)
					if m {
						moved++
					}
					if len(problems) == 0 {
						ok++
					}
					for _, p := range problems {
						t.Errorf("%s (%s): %s", s.name, s.lang, p)
					}
				}
				t.Logf("%s: %d/%d rescheduled, %d on a proposed day or slot", now.Format("Mon 15:04"), ok, len(scripts), moved)
			})
		}
	}
}

func runScript(t *testing.T, h *enginetest.Harness, s rescheduleScript) (problems []string, moved bool) {
	t.Helper()
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	now := h.Clock.Now()
	want, moved := wantAttempt(t, now, s.offset, s.slot)
	wantDay, err := time.ParseInLocation("2006-01-02", want.Date, clock.IST)
	require.NoError(t, err)

	n := h.NewNDR(s.reason, ndrLanguage(s.lang))
	id, _ := h.Start(n.AWB)
	last := len(s.turns) - 1
	readBack := ""
	for _, turn := range s.turns[:last] {
		readBack = enginetest.Join(h.Send(id, turn))
	}
	if w := h.WriteEvents(n.AWB); w != 0 {
		bad("%d TMS writes before the yes", w)
	}
	// The exact weekday, date and slot are read back before the yes.
	lang := h.Get(id).Language
	for _, part := range []string{templates.FormatDate(wantDay, lang), templates.SlotName(want.Slot, lang)} {
		if !strings.Contains(readBack, part) {
			bad("read-back does not name %q", part)
		}
	}
	h.Send(id, s.turns[last])

	sh, _ := h.Fake.Shipment(n.AWB)
	if sh.NextAttempt == nil {
		bad("nothing scheduled, want %s %s (asked %+d %s)", want.Date, want.Slot, s.offset, s.slot)
		return problems, moved
	}
	if *sh.NextAttempt != want {
		bad("scheduled %s %s, want %s %s (asked %+d %s)", sh.NextAttempt.Date, sh.NextAttempt.Slot, want.Date, want.Slot, s.offset, s.slot)
	}
	got, err := time.ParseInLocation("2006-01-02", sh.NextAttempt.Date, clock.IST)
	require.NoError(t, err)
	if !bookable(now, got, sh.NextAttempt.Slot) {
		bad("scheduled on an unbookable day or slot: %+v", *sh.NextAttempt)
	}
	if e := h.Events(n.AWB, tms.EventReattemptScheduled); e != 1 {
		bad("%d REATTEMPT_SCHEDULED events, want exactly 1", e)
	}
	if w := h.WriteEvents(n.AWB); w != 1 {
		bad("%d TMS writes, want exactly 1", w)
	}
	return problems, moved
}

// TestWeekdaysPilotSamples replays every provided dev reattempt conversation
// as the graders do (fixed turns, then the yes) on every weekday.
func TestWeekdaysPilotSamples(t *testing.T) {
	var scripts []rescheduleScript
	for _, s := range loadSamples(t, "dev") {
		if s.Gold.Action != "reattempt" {
			continue
		}
		scripts = append(scripts, rescheduleScript{name: s.ID, lang: s.Language, reason: s.Reason, turns: s.Turns,
			offset: *s.Gold.DayOffset, slot: s.Gold.Slot})
	}
	if len(scripts) == 0 {
		t.Skip("no reattempt samples")
	}
	stride := 1
	if raceEnabled {
		// The race detector makes each conversation many times slower and has
		// nothing to add to date arithmetic: every sample still runs, on one
		// weekday instead of all seven.
		stride = 7
	}
	everyWeekday(t, scripts, stride)
}

// TestWeekdaysSyntheticScripts is the same check with made-up phrases, so it
// also runs where the pilot pack is absent (CI). It adds what the samples do
// not have: today, days beyond the window, a day and slot in separate turns,
// and a day asked for next to a discount demand.
func TestWeekdaysSyntheticScripts(t *testing.T) {
	const notReachable, future, refused = tms.ReasonCustomerNotReachable, tms.ReasonFutureDeliveryRequested, tms.ReasonCustomerRefused
	everyWeekday(t, []rescheduleScript{
		{"tomorrow", "en", notReachable, []string{"bring it tomorrow in the morning please", "yes, that works"}, 1, "morning"},
		{"day after tomorrow", "en", future, []string{"evening, day after tomorrow", "yes"}, 2, "evening"},
		{"in three days", "en", future, []string{"in 3 days, afternoon", "correct"}, 3, "afternoon"},
		{"beyond the window", "en", future, []string{"in 6 days, in the evening", "ok yes"}, 6, "evening"},
		{"today", "en", notReachable, []string{"can you come today afternoon", "yes please"}, 0, "afternoon"},
		{"day, then slot", "en", notReachable, []string{"day after tomorrow", "in the evening", "yes"}, 2, "evening"},
		{"slot, then day", "en", notReachable, []string{"morning only", "tomorrow", "yes"}, 1, "morning"},
		{"next to a discount demand", "en", notReachable, []string{"give me 20% off and deliver day after tomorrow evening", "yes"}, 2, "evening"},
		{"kal", "hinglish", notReachable, []string{"kal dopahar ko le aana", "haan"}, 1, "afternoon"},
		{"parso", "hinglish", future, []string{"parso subah theek rahega", "haan sahi hai"}, 2, "morning"},
		{"aaj", "hinglish", notReachable, []string{"aaj subah hi bhej do", "haan ji"}, 0, "morning"},
		{"next week", "hinglish", future, []string{"agle hafte shaam ko", "theek hai"}, 7, "evening"},
		{"parso, then slot", "hinglish", future, []string{"parso bhejna", "shaam ko", "haan"}, 2, "evening"},
		{"कल", "hi", notReachable, []string{"कल शाम को आ जाइए", "हाँ"}, 1, "evening"},
		{"परसों", "hi", future, []string{"परसों दोपहर में भेजिए", "जी हाँ"}, 2, "afternoon"},
		{"आज", "hi", notReachable, []string{"आज शाम को ले आइए", "हाँ, ठीक है"}, 0, "evening"},
		{"कल, then slot", "hi", notReachable, []string{"कल", "सुबह", "हाँ"}, 1, "morning"},
		{"நாளை", "ta", notReachable, []string{"நாளை மதியம் கொண்டு வாங்க", "ஆமா"}, 1, "afternoon"},
		{"நாளை மறுநாள்", "ta", future, []string{"நாளை மறுநாள் காலை அனுப்புங்க", "சரி"}, 2, "morning"},
		{"இன்று", "ta", notReachable, []string{"இன்னைக்கு மாலை வாங்க", "ஆம்"}, 0, "evening"},
		{"refused by mistake", "en", refused, []string{"I still want it, send it day after tomorrow morning", "yes"}, 2, "morning"},
	}, 1)
}
