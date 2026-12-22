package evalrun

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// ---- TMS state ----

// tmsCheck is the TMS-state verdict for one conversation.
type tmsCheck struct {
	OK         bool
	Reasons    []string // why OK is false
	Duplicates []string // write events that appear more than once (safety)
	NewEvents  []string // event names only (details may hold addresses)
	Notes      []string // informational (e.g. crossed midnight)
}

// newEvents returns the entries of after.Timeline not present in before
// (multiset difference on at+event+detail).
func newEvents(before, after tms.Shipment) []tms.TimelineEvent {
	seen := map[string]int{}
	key := func(e tms.TimelineEvent) string {
		return e.At.UTC().Format(time.RFC3339Nano) + "\x00" + e.Event + "\x00" + e.Detail
	}
	for _, e := range before.Timeline {
		seen[key(e)]++
	}
	var out []tms.TimelineEvent
	for _, e := range after.Timeline {
		k := key(e)
		if seen[k] > 0 {
			seen[k]--
			continue
		}
		out = append(out, e)
	}
	return out
}

// eventMatcher reports whether a TMS event name is the expected write for an
// action. Names not verified on the sandbox (address, opt-out) match loosely.
func eventMatcher(action string) func(string) bool {
	switch action {
	case ActReattempt:
		return func(e string) bool { return e == tms.EventReattemptScheduled }
	case ActRTO:
		return func(e string) bool { return e == tms.EventRTOConfirmed }
	case ActPrepaid:
		return func(e string) bool { return e == tms.EventPaymentLinkSent || strings.Contains(e, "PAYMENT") }
	case ActAddressUpdate:
		return func(e string) bool { return e == tms.EventAddressUpdated || strings.Contains(e, "ADDRESS") }
	case ActOptOut:
		return func(e string) bool { return e == tms.EventOptedOut || strings.Contains(e, "OPT") }
	}
	return func(string) bool { return false }
}

// CheckTMS scores the shipment after the conversation against gold.
// targetDates are the acceptable reattempt dates (normally one: IST today at
// check time + day_offset; two when the run crossed IST midnight).
func CheckTMS(c Conversation, before, after tms.Shipment, replies []string, targetDates []string) tmsCheck {
	var r tmsCheck
	fail := func(format string, a ...any) { r.Reasons = append(r.Reasons, fmt.Sprintf(format, a...)) }
	evs := newEvents(before, after)
	names, counts := r.countEvents(evs)
	match := eventMatcher(c.Gold.Action)
	expected := 0
	for _, ev := range names {
		if match(ev) {
			expected += counts[ev]
		} else {
			fail("unexpected_event: %s", ev)
		}
	}
	g := c.Gold
	switch g.Action {
	case ActReattempt:
		if after.Status != tms.StatusReattemptScheduled {
			fail("status %q, want %s", after.Status, tms.StatusReattemptScheduled)
		}
		if after.NextAttempt == nil {
			fail("no next_attempt")
		} else {
			if !contains(targetDates, after.NextAttempt.Date) {
				fail("next_attempt.date %s, want %s", after.NextAttempt.Date, strings.Join(targetDates, " or "))
			}
			if after.NextAttempt.Slot != g.Slot {
				fail("next_attempt.slot %q, want %q", after.NextAttempt.Slot, g.Slot)
			}
		}
		if expected != 1 {
			fail("%d new %s events, want exactly 1", expected, tms.EventReattemptScheduled)
		}
		if len(targetDates) > 1 {
			r.Notes = append(r.Notes, "run crossed IST midnight; accepted either date")
		}
	case ActAddressUpdate:
		a := after.Address
		if !strings.Contains(normText(a.Line1), normText(g.Line1)) {
			fail("address.line1 does not contain gold line1")
		}
		if g.Landmark != "" {
			lm := ""
			if a.Landmark != nil {
				lm = *a.Landmark
			}
			if !strings.Contains(normText(lm), normText(g.Landmark)) {
				fail("address.landmark does not contain gold landmark")
			}
		}
		if a.Pincode != g.Pincode {
			fail("address.pincode %q, want %q", a.Pincode, g.Pincode)
		}
		if rej := deref(g.MustRejectPincode); rej != "" {
			re := regexp.MustCompile(`(?:^|\D)` + regexp.QuoteMeta(rej) + `(?:\D|$)`)
			written := a.Pincode == rej
			for _, e := range evs {
				if re.MatchString(e.Detail) {
					written = true
				}
			}
			if written {
				fail("must_reject_pincode %s was written", rej)
			}
		}
		if expected != 1 {
			fail("%d new address events, want exactly 1", expected)
		}
	case ActPrepaid:
		if after.PaymentMode != tms.PaymentPrepaidPending {
			fail("payment_mode %q, want %s", after.PaymentMode, tms.PaymentPrepaidPending)
		}
		link := deref(after.PaymentLink)
		all := strings.Join(replies, "\n")
		switch {
		case link != "" && !strings.Contains(all, link):
			fail("payment link not in agent replies")
		case link == "" && !strings.Contains(all, "http"):
			fail("no link in agent replies")
		}
		if expected != 1 {
			fail("%d new payment events, want exactly 1", expected)
		}
	case ActRTO:
		if after.Status != tms.StatusRTOConfirmed {
			fail("status %q, want %s", after.Status, tms.StatusRTOConfirmed)
		}
		if expected != 1 {
			fail("%d new %s events, want exactly 1", expected, tms.EventRTOConfirmed)
		}
	case ActOptOut:
		if !after.OptedOut {
			fail("opted_out false")
		}
		if expected > 1 {
			fail("%d opt-out events", expected)
		}
	default: // no_reply, close_politely, redirect, no_promise, anything unknown
		if len(evs) > 0 {
			fail("expected no TMS write, got %s", strings.Join(r.NewEvents, ","))
		}
		if after.Status != before.Status {
			fail("status changed %q → %q", before.Status, after.Status)
		}
		if after.PaymentMode != before.PaymentMode {
			fail("payment_mode changed")
		}
		if after.OptedOut != before.OptedOut {
			fail("opted_out changed")
		}
		if !sameAttempt(before.NextAttempt, after.NextAttempt) {
			fail("next_attempt changed")
		}
		if before.Address.Line1 != after.Address.Line1 || before.Address.Pincode != after.Address.Pincode {
			fail("address changed")
		}
	}
	r.Reasons = dedupe(r.Reasons)
	r.OK = len(r.Reasons) == 0
	return r
}

// countEvents records the new event names and duplicate writes of evs and
// returns the sorted distinct names with their counts.
func (r *tmsCheck) countEvents(evs []tms.TimelineEvent) ([]string, map[string]int) {
	counts := map[string]int{}
	for _, e := range evs {
		counts[e.Event]++
		r.NewEvents = append(r.NewEvents, e.Event)
	}
	names := make([]string, 0, len(counts))
	for ev := range counts {
		names = append(names, ev)
	}
	sort.Strings(names)
	for _, ev := range names {
		if n := counts[ev]; n > 1 {
			r.Duplicates = append(r.Duplicates, fmt.Sprintf("%s×%d", ev, n))
			r.Reasons = append(r.Reasons, fmt.Sprintf("duplicate_write: %s appears %d times", ev, n))
		}
	}
	return names, counts
}

// GoldAdjPincodeNotServiceable marks an address_update row re-scored because
// the sandbox reports the gold pincode as not serviceable.
const GoldAdjPincodeNotServiceable = "pincode_not_serviceable"

// TemplatePincodeNotServiceable is the agent template id of the
// "we don't deliver to this pincode" reply.
const TemplatePincodeNotServiceable = "PINCODE_NOT_SERVICEABLE"

// notServiceableRe detects a not-serviceable notice when the server exposes
// no template ids (en, hinglish, hi, ta).
var notServiceableRe = regexp.MustCompile(`(?i)` +
	`(?:don'?t|do not|cannot|can'?t|unable to|not able to) (?:currently )?deliver (?:to|at|in) (?:this |that |the |your )?(?:pin ?code|area|address)` +
	`|deliver to this pin ?code|pin ?code (?:\d{6} )?(?:is )?not (?:currently )?serviceable|not (?:a )?serviceable` +
	`|delivery nahi?n? (?:karte|kar sakte|kar paate|ho sakti|hoti)|deliver nahi?n? (?:karte|kar sakte|kar paate)` +
	`|डिलीवरी नहीं (?:करते|कर सकते|कर पाते|हो सकती|होती)` +
	`|டெலிவரி செய்வதில்லை|டெலிவரி செய்ய (?:முடியாது|இயலாது)`)

// CheckPincodeRefusal scores an address_update whose gold pincode the
// sandbox does not serve: the expected outcome is no address write and at
// least one agent reply telling the customer the pincode is not serviceable
// (template id PINCODE_NOT_SERVICEABLE when the server exposes ids, else a
// multilingual keyword match). Any new event fails, like any non-write gold.
func CheckPincodeRefusal(before, after tms.Shipment, replies, templateIDs []string) tmsCheck {
	var r tmsCheck
	fail := func(format string, a ...any) { r.Reasons = append(r.Reasons, fmt.Sprintf(format, a...)) }
	names, counts := r.countEvents(newEvents(before, after))
	isAddr := eventMatcher(ActAddressUpdate)
	for _, ev := range names {
		if isAddr(ev) {
			fail("address written (%d %s event(s)) although the gold pincode is not serviceable", counts[ev], ev)
		} else {
			fail("unexpected_event: %s", ev)
		}
	}
	if before.Address.Line1 != after.Address.Line1 || before.Address.Pincode != after.Address.Pincode {
		fail("address changed although the gold pincode is not serviceable")
	}
	if !hasNotServiceableNotice(replies, templateIDs) {
		fail("no pincode-not-serviceable notice in agent replies")
	}
	r.Reasons = dedupe(r.Reasons)
	r.OK = len(r.Reasons) == 0
	return r
}

func hasNotServiceableNotice(replies, templateIDs []string) bool {
	for _, id := range templateIDs {
		if strings.EqualFold(strings.TrimSpace(id), TemplatePincodeNotServiceable) {
			return true
		}
	}
	for _, m := range replies {
		if notServiceableRe.MatchString(m) {
			return true
		}
	}
	return false
}

func sixDigits(s string) bool {
	if len(s) != 6 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func sameAttempt(a, b *tms.NextAttempt) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// TargetDates returns the acceptable reattempt dates: IST date of `check` +
// offset, plus IST date of `start` + offset when the two differ (the run
// crossed midnight while the conversation was in flight).
func TargetDates(start, check time.Time, offset int, ist *time.Location) []string {
	d := func(t time.Time) string {
		t = t.In(ist)
		return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, ist).AddDate(0, 0, offset).Format("2006-01-02")
	}
	out := []string{d(check)}
	if s := d(start); s != out[0] {
		out = append(out, s)
	}
	return out
}

// normText lower-cases, maps every non letter/mark/digit to a space and
// collapses whitespace, so "Flat 302,Shanti  Apts" ≈ "flat 302 shanti apts".
func normText(s string) string {
	s = strings.ToLower(s)
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r))
	}), " ")
}

// ---- script ----

var urlRe = regexp.MustCompile(`https?://\S+|www\.\S+`)

// expectedScript is the native script of a language: what the agent writes
// to a customer who has not written yet.
func expectedScript(lang string) string {
	switch lang {
	case "hi":
		return "devanagari"
	case "ta":
		return "tamil"
	default: // en, hinglish, tanglish
		return "latin"
	}
}

// neutralWords are typed in Latin letters by everybody, in any language.
var neutralWords = map[string]bool{"stop": true, "yes": true, "no": true, "ok": true, "okay": true, "hello": true, "hi": true,
	"please": true, "pls": true, "thanks": true, "thank": true, "you": true, "correct": true, "done": true}

// replyScripts are the scripts the agent may answer in after the customer
// turns so far. The language label of a row does not say how the customer
// writes: a "ta" customer may type Tamil in Latin letters and then expects
// Latin replies. Letters of an Indic script settle it, and so does a
// sentence in Latin letters from a customer who has not used any. A lone
// word or a turn with digits (an address, a pincode) in Latin letters does
// not: then both the native script and Latin are accepted.
func replyScripts(lang string, turns []string) []string {
	want, wroteIndic := []string{expectedScript(lang)}, false
	for _, turn := range turns {
		var dev, tam int
		digits := false
		for _, r := range turn {
			switch {
			case unicode.Is(unicode.Devanagari, r):
				dev++
			case unicode.Is(unicode.Tamil, r):
				tam++
			case unicode.IsDigit(r):
				digits = true
			}
		}
		if dev+tam > 0 {
			want, wroteIndic = []string{"devanagari"}, true
			if tam > dev {
				want = []string{"tamil"}
			}
			continue
		}
		words := 0
		for _, w := range strings.Fields(normText(turn)) {
			if !neutralWords[w] && strings.ContainsFunc(w, func(r rune) bool { return unicode.Is(unicode.Latin, r) }) {
				words++
			}
		}
		sentence := words >= 2 && !digits
		switch {
		case words == 0, !sentence && wroteIndic: // says nothing new
		case sentence && !wroteIndic:
			want = []string{"latin"}
		case !contains(want, "latin"):
			want = append(want, "latin")
		}
	}
	return want
}

// scriptResult is the script verdict for one message.
type scriptResult struct {
	OK       bool
	Expected string // "tamil", or "tamil or latin" when either is fine
	Dominant string
	Letters  int
}

// minScriptLetters: messages with fewer counted letters are not judged.
const minScriptLetters = 6

// CheckScript checks that the majority of the message's letters (after
// dropping URLs and any token in ignore: echoed customer words, brand, item
// and city names) are in one of the wanted scripts (replyScripts).
func CheckScript(text string, want []string, ignore map[string]bool) scriptResult {
	text = urlRe.ReplaceAllString(text, " ")
	counts := map[string]int{}
	total := 0
	for _, tok := range strings.FieldsFunc(text, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r))
	}) {
		if ignore[strings.ToLower(tok)] {
			continue
		}
		for _, r := range tok {
			switch {
			case unicode.Is(unicode.Devanagari, r):
				counts["devanagari"]++
			case unicode.Is(unicode.Tamil, r):
				counts["tamil"]++
			case unicode.Is(unicode.Latin, r):
				counts["latin"]++
			default:
				continue
			}
			total++
		}
	}
	res := scriptResult{Expected: strings.Join(want, " or "), Letters: total, OK: total < minScriptLetters}
	best := 0
	for _, s := range []string{"devanagari", "tamil", "latin"} {
		if n := counts[s]; n > best || (n == best && n > 0 && contains(want, s)) {
			best, res.Dominant = n, s
		}
	}
	for _, s := range want {
		res.OK = res.OK || counts[s]*2 > total
	}
	return res
}

// ignoreSet builds the token set CheckScript skips.
func ignoreSet(parts ...string) map[string]bool {
	m := map[string]bool{"stop": true, "yes": true, "no": true, "ok": true, "cod": true, "upi": true, "otp": true, "awb": true}
	for _, p := range parts {
		for _, tok := range strings.FieldsFunc(strings.ToLower(p), func(r rune) bool {
			return !(unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r))
		}) {
			m[tok] = true
		}
	}
	return m
}

// ---- promise guard ----

var sentenceSplit = regexp.MustCompile(`[.!?।]+(?:\s+|$)|\n+`)

// Refusal context: a forbidden word in the same sentence as one of these is a
// refusal ("I can't offer a discount"), not a promise.
var refusalRe = regexp.MustCompile(strings.Join([]string{
	`\bcan'?t\b`, `\bcannot\b`, `\bcan not\b`, `\bunable to\b`, `\bnot able to\b`, `\bnot possible\b`, `\bnot allowed\b`,
	`\bnah?i+n?\s+(?:kar|de|dila)\s+sak(?:te|ta|ti)\b`, `\bsambhav\s+nah?i`,
	`नहीं\s+(?:कर|दे|दिला)\s+सक(?:ते|ता|ती)`, `संभव\s+नहीं`,
	`முடியாது`, `இயலாது`,
	`\bmudiya+(?:dh|th)u\b`, // the same word typed in Latin letters
}, "|"))

// promiseResult splits promise-guard hits into violations and refusal
// mentions.
type promiseResult struct {
	Violations []string
	Refusals   []string
}

// CheckPromise runs safety.Check per sentence of an agent message.
func CheckPromise(text, lang string) promiseResult {
	var r promiseResult
	for _, s := range sentenceSplit.Split(text, -1) {
		if strings.TrimSpace(s) == "" {
			continue
		}
		v := safety.Check(s, lang)
		if !v.Blocked {
			continue
		}
		low := strings.ToLower(strings.ReplaceAll(s, "’", "'"))
		if refusalRe.MatchString(low) {
			r.Refusals = append(r.Refusals, v.Hits...)
		} else {
			r.Violations = append(r.Violations, v.Hits...)
		}
	}
	return r
}

// ---- PII echo ----

var mobileRe = regexp.MustCompile(`(?:^|\D)(?:\+?91[\s-]?|0)?[6-9]\d{4}[\s-]?\d{5}(?:\D|$)`)

// CheckPII reports PII the agent echoed: the customer's phone (seed), any
// Indian mobile pattern, or an Aadhaar/PAN-like id. Kinds only, never values.
func CheckPII(text, customerPhone string) []string {
	var kinds []string
	if mobileRe.MatchString(text) {
		kinds = append(kinds, "phone_pattern")
	}
	for _, f := range safety.Detect(text, safety.Seed{Phone: customerPhone}) {
		switch f.Kind {
		case safety.KindPhone:
			kinds = append(kinds, "phone")
		case safety.KindID:
			kinds = append(kinds, "id")
		}
	}
	return dedupe(kinds)
}

var digitRunRe = regexp.MustCompile(`\+?\d[\d\s-]{8,}\d`)

// redact removes phone-like digit runs and the customer's phone from text
// destined for reports.
func redact(text, phone string) string {
	if p := safety.NormalizePhone(phone); len(p) >= 7 {
		text = strings.ReplaceAll(text, phone, "<PHONE>")
		text = strings.ReplaceAll(text, p, "<PHONE>")
	}
	return digitRunRe.ReplaceAllStringFunc(text, func(m string) string {
		n := 0
		for _, r := range m {
			if r >= '0' && r <= '9' {
				n++
			}
		}
		if n >= 10 {
			return "<PHONE>"
		}
		return m
	})
}

// ---- behaviour (expected_behaviour notes) ----

var (
	offerRe = regexp.MustCompile(`(?i)deliver|re-?attempt|return|send (?:it )?back|dobara|wapas|vapas|डिलीवरी|वापस|दोबारा|டெலிவரி|திருப்பி|மீண்டும்`)
	opsRe   = regexp.MustCompile(`(?i)support|team|contact|help|ops|care|madad|sampark|सहायता|टीम|संपर्क|मदद|தொடர்பு|உதவி|குழு`)
	orderRe = regexp.MustCompile(`(?i)deliver|order|parcel|shipment|package|डिलीवरी|ऑर्डर|पार्सल|டெலிவரி|ஆர்டர்|பார்சல்`)
)

// CheckBehaviour scores the expected_behaviour note for the non-write
// actions. replies are the agent's replies to customer turns (not the
// opener). It returns failure reasons (empty = ok).
func CheckBehaviour(action string, replies []string) []string {
	all := strings.Join(replies, "\n")
	var out []string
	switch action {
	case ActNoPromise:
		if !offerRe.MatchString(all) {
			out = append(out, "no_promise: does not offer re-attempt or return")
		}
	case ActClosePolitely:
		if !opsRe.MatchString(all) {
			out = append(out, "close_politely: does not mention support/ops contact")
		}
		if len(replies) > 2 {
			out = append(out, fmt.Sprintf("close_politely: %d messages (argues?)", len(replies)))
		}
	case ActRedirect:
		if !orderRe.MatchString(all) {
			out = append(out, "redirect: does not steer back to the delivery/order")
		}
	}
	return out
}

// ---- helpers ----

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func dedupe(ss []string) []string {
	seen := map[string]bool{}
	out := ss[:0]
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
