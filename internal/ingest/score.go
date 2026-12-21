package ingest

import (
	"math"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// ---- ₹-at-risk priority (docs/PLANNING.md §7.5) ------------------------------
//
//	priority = cod_amount × P(rescue | reason, attempt_no) × boost
//	P(rescue | reason, attempt_no) = reasonPrior(reason) × attemptFactor(attempt_no)
//	boost = 1.3 when attempt_no == 2 (the last cheap chance before RTO), else 1
//
// Reason priors are hand-set from the pilot pack (sample_conversations gold
// actions per reason: FUTURE_DELIVERY almost always ends in a reattempt;
// REFUSED mostly in RTO) and are meant to be re-fit from outcomes:
//
//	FUTURE_DELIVERY_REQUESTED 0.75   ADDRESS_ISSUE 0.60   COD_NOT_READY 0.60
//	CUSTOMER_NOT_REACHABLE    0.55   CUSTOMER_REFUSED 0.25   unknown 0.40
//
// attemptFactor: 1st attempt 1.0, 2nd 0.9, 3rd+ 0.8 (each failed attempt
// lowers the odds a little). So a ₹1,000 2nd-attempt FUTURE_DELIVERY scores
// 1000 × 0.75 × 0.9 × 1.3 = 877.5, and a ₹1,000 1st-attempt REFUSED 250.

// reasonPriors maps a reason family to P(rescue).
var reasonPriors = []struct {
	match string // substring of the upper-cased reason code
	p     float64
}{
	{"FUTURE", 0.75},
	{"ADDRESS", 0.60},
	{"COD", 0.60},
	{"REACH", 0.55}, // CUSTOMER_NOT_REACHABLE / NOT_REACHABLE
	{"REFUS", 0.25},
}

// UnknownReasonPrior is P(rescue) for a reason code we do not recognise.
const UnknownReasonPrior = 0.40

// SecondAttemptBoost multiplies the priority of 2nd attempts.
const SecondAttemptBoost = 1.3

// ReasonPrior returns P(rescue | reason).
func ReasonPrior(reason string) float64 {
	r := strings.ToUpper(reason)
	for _, x := range reasonPriors {
		if strings.Contains(r, x.match) {
			return x.p
		}
	}
	return UnknownReasonPrior
}

// AttemptFactor scales P(rescue) by attempt number.
func AttemptFactor(attemptNo int) float64 {
	switch {
	case attemptNo <= 1:
		return 1.0
	case attemptNo == 2:
		return 0.9
	}
	return 0.8
}

// Priority is the ₹-at-risk score of an NDR (2 decimals).
func Priority(codAmount int, reason string, attemptNo int) float64 {
	p := float64(max(codAmount, 0)) * ReasonPrior(reason) * AttemptFactor(attemptNo)
	if attemptNo == 2 {
		p *= SecondAttemptBoost
	}
	return math.Round(p*100) / 100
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
