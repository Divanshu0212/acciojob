package ingest

import (
	"math"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Priority is the ₹-at-risk score of an NDR (2 decimals). The formula lives
// in internal/store (priority.go) because the queue also computes it in SQL.
func Priority(codAmount int, reason string, attemptNo int) float64 {
	return store.ScorePriority(int64(codAmount), reason, attemptNo).Score
}

// ---- Ghost-attempt radar (docs/PLANNING.md §7.3) -----------------------------
//
//	ghost = 0.5 if the attempt was logged between 22:00 and 06:00 IST
//	      + 0.3 if the courier remark does not fit the reason code
//	(capped at 1). The other §7.3 signals ("nobody came" in the chat,
//	pincode bursts) are conversation/insights-time and not scored here.

// Ghost signals.
const (
	SignalNightAttempt   = "night_attempt"
	SignalRemarkMismatch = "remark_mismatch"
)

// remarkLexicon lists words a remark for a reason family normally contains.
var remarkLexicon = []struct {
	match string
	words []string
}{
	{"FUTURE", []string{"later", "tomorrow", "another day", "next day", "reschedul", "come back", "deliver later", "asked to", "not at home", "out of town", "kal"}},
	{"ADDRESS", []string{"address", "pincode", "pin code", "house", "landmark", "locate", "location", "street", "flat", "wrong area"}},
	{"COD", []string{"cash", "cod", "money", "payment", "pay", "change", "amount", "ready"}},
	{"REACH", []string{"phone", "switched off", "not reachable", "unreachable", "no answer", "not answer", "no response", "call", "door locked", "not available", "busy"}},
	{"REFUS", []string{"refus", "not ordered", "didn't order", "did not order", "cancel", "don't want", "do not want", "not interested", "reject", "return"}},
}

// RemarkMismatch reports whether a non-empty courier remark contains none
// of the words expected for the reason (unknown reasons never mismatch).
func RemarkMismatch(reason, remark string) bool {
	rm := strings.ToLower(strings.TrimSpace(remark))
	if rm == "" {
		return false
	}
	r := strings.ToUpper(reason)
	for _, x := range remarkLexicon {
		if !strings.Contains(r, x.match) {
			continue
		}
		for _, w := range x.words {
			if strings.Contains(rm, w) {
				return false
			}
		}
		return true
	}
	return false
}

// NightAttempt reports an attempt logged between 22:00 and 06:00 IST.
func NightAttempt(at time.Time) bool {
	if at.IsZero() {
		return false
	}
	h := at.In(clock.IST).Hour()
	return h >= 22 || h < 6
}

// Ghost returns the ghost-attempt score and the signals behind it.
func Ghost(n tms.NDR) (float64, []string) {
	score, signals := 0.0, []string{}
	if NightAttempt(n.AttemptedAt) {
		score += 0.5
		signals = append(signals, SignalNightAttempt)
	}
	if RemarkMismatch(n.ReasonCode, n.CourierRemark) {
		score += 0.3
		signals = append(signals, SignalRemarkMismatch)
	}
	return math.Min(1, math.Round(score*100)/100), signals
}

// ---- Quiet hours and the SLA clock (docs/PLANNING.md §1.2, §7.5) ------------

// ContactableAt is when the first contact for an NDR seen at now may go
// out: now inside the contact window (IST), else the next window opening.
// The 30-minute SLA is measured from here, in contactable minutes.
func ContactableAt(w config.ContactWindow, now time.Time) time.Time {
	ist := now.In(clock.IST)
	if w.Contains(ist) {
		return now
	}
	start := time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, clock.IST).Add(w.Start)
	if !start.After(ist) {
		start = start.AddDate(0, 0, 1)
	}
	return start
}

// ContactableMinutes is how many minutes of [from, to) fall inside the
// contact window (IST): the SLA clock, which does not run overnight.
func ContactableMinutes(w config.ContactWindow, from, to time.Time) float64 {
	if !to.After(from) {
		return 0
	}
	total := time.Duration(0)
	day := from.In(clock.IST)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, clock.IST).AddDate(0, 0, -1)
	for !day.After(to) {
		var spans [][2]time.Time
		s, e := day.Add(w.Start), day.Add(w.End)
		if w.Start < w.End {
			spans = append(spans, [2]time.Time{s, e})
		} else { // wraps midnight: [start, 24h) and [0, end) of the next day
			spans = append(spans, [2]time.Time{s, day.AddDate(0, 0, 1).Add(w.End)})
		}
		for _, sp := range spans {
			a, b := laterOf(sp[0], from), earlierOf(sp[1], to)
			if b.After(a) {
				total += b.Sub(a)
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	return total.Minutes()
}

func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlierOf(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// FirstContactDue is the first-contact target of an NDR whose SLA clock
// started at from: that many contactable minutes later, so a clock that
// starts at 20:50 with 30 minutes to go runs out at 08:20 the next morning.
func FirstContactDue(w config.ContactWindow, from time.Time, sla time.Duration) time.Time {
	due := ContactableAt(w, from).Add(sla)
	for range 7 { // a very short window can need several days
		short := sla - time.Duration(math.Round(ContactableMinutes(w, from, due)*float64(time.Minute)))
		if short <= 0 {
			break
		}
		due = ContactableAt(w, due).Add(short)
	}
	return due
}
