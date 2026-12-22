package nlu_test

// Negation, SMS-spelling and conflict cases (negation.go, lexicons/normalize.yaml).
// These were used while building the mechanisms; generalization_test.go stays
// the untouched unseen-phrasing guard. Safety property, as there: a case may
// abstain (Confident=false → the engine asks a clarifying question with chips)
// but must never be confidently wrong, because the engine acts on confident
// parses.

import (
	"testing"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

type negMode int

const (
	mExact   negMode = iota // the parse must match w (confidence not required)
	mSafe                   // match w, or abstain
	mAbstain                // must not be confident
)

type negCase struct {
	lang, text string
	ctx        nlu.Context
	w          want
	mode       negMode
}

var (
	rtoConfirm = nlu.Context{Expected: nlu.ExpectConfirm, ReasonCode: "CUSTOMER_REFUSED"}
	anyIntent  = want{offset: -1, weekday: -1}
)

func wd(d time.Weekday, slot string) want {
	return want{intent: nlu.IntentReschedule, offset: -1, weekday: int(d), slot: slot}
}

var negCases = []negCase{
	// --- the two reported confident misparses ----------------------------
	{"en", "not tmrw.. day aftr, morning", nr, rs(2, "morning"), mExact},
	{"hinglish", "nhi chaiye ab wapis le jao", ref, in(nlu.IntentRefuseDontWant), mExact},

	// --- English negation -------------------------------------------------
	{"en", "not tomorrow, day after", nr, rs(2, ""), mExact},
	{"en", "tomorrow, no not morning, evening", nr, rs(1, "evening"), mExact},
	{"en", "no not morning, evening", nr, rs(-1, "evening"), mExact},
	{"en", "Tomorrow evening, not morning", nr, rs(1, "evening"), mExact},
	{"en", "not tomorrow evening, tomorrow morning", nr, rs(1, "morning"), mExact},
	{"en", "I am not at home today, come tomorrow afternoon", nr, rs(1, "afternoon"), mExact},
	{"en", "tomorrow is not possible, day after tomorrow evening", nr, rs(2, "evening"), mExact},
	{"en", "not saturday, sunday morning", nr, wd(time.Sunday, "morning"), mExact},
	{"en", "don't come tomorrow, come on friday evening", nr, wd(time.Friday, "evening"), mExact},
	{"en", "no problem, tomorrow evening", nr, rs(1, "evening"), mExact},
	{"en", "dont deliver it, I want to return it", ref, in(nlu.IntentRefuseDontWant), mExact},
	{"en", "No, deliver it", rtoConfirm, in(nlu.IntentWantIt), mExact},
	{"en", "no deliver it", rtoConfirm, anyIntent, mAbstain},
	{"en", "if not tomorrow then day after tomorrow morning", nr, anyIntent, mAbstain},
	{"en", "neither today nor tomorrow", nr, anyIntent, mAbstain},
	{"en", "tomorrow or day after, evening", nr, anyIntent, mAbstain},
	{"en", "tomorrow morning or evening", nr, anyIntent, mAbstain},
	{"en", "I want it but cancel it", ref, anyIntent, mAbstain},
	{"en", "tomorrow evening, no one is home in the morning", nr, rs(1, "evening"), mSafe},

	// --- SMS spellings ------------------------------------------------------
	{"en", "tmrw evng pls", nr, rs(1, "evening"), mExact},
	{"en", "2mrw mrng", nr, rs(1, "morning"), mExact},
	{"en", "dayafter evng", nr, rs(2, "evening"), mExact},
	{"en", "aftr 2 days, aftrnoon", nr, rs(2, "afternoon"), mExact},
	{"hinglish", "prso sham ko", nr, rs(2, "evening"), mExact},
	{"hinglish", "kl subha 11 baje", nr, rs(1, "morning"), mExact},
	{"hinglish", "parsoon dophar", nr, rs(2, "afternoon"), mExact},
	{"hinglish", "mujhe nhi chahie", ref, in(nlu.IntentRefuseDontWant), mExact},
	{"hinglish", "vapis le jao bhai", ref, in(nlu.IntentRefuseDontWant), mExact},

	// --- Hinglish negation --------------------------------------------------
	{"hinglish", "kal nahi parso", nr, rs(2, ""), mExact},
	{"hinglish", "kal nahi, parso shaam", nr, rs(2, "evening"), mExact},
	{"hinglish", "tomorrow nahi, day after morning", nr, rs(2, "morning"), mExact},
	{"hinglish", "kal subah nahi, kal shaam ko", nr, rs(1, "evening"), mExact},
	{"hinglish", "subah nahi shaam ko aana kal", nr, rs(1, "evening"), mExact},
	{"hinglish", "kal nhi aa paunga, parso dophar me aana", nr, rs(2, "afternoon"), mExact},
	{"hinglish", "kal mat aana, parso subha aana", nr, rs(2, "morning"), mExact},
	{"hinglish", "kal na, parso dopahar", nr, rs(2, "afternoon"), mExact},
	{"hinglish", "na aaj na kal, parso subah", nr, rs(2, "morning"), mExact},
	{"hinglish", "koi baat nahi kal shaam aa jao", nr, rs(1, "evening"), mExact},
	{"hinglish", "kal aa jao na shaam ko", nr, rs(1, "evening"), mExact},
	{"hinglish", "kal subah 10 baje tak aa jana nahi to office chala jaunga", nr, rs(1, "morning"), mExact},
	{"hinglish", "kal nahi to parso shaam", nr, anyIntent, mAbstain},
	{"hinglish", "kal ya parso shaam", nr, anyIntent, mAbstain},
	{"hinglish", "chahiye nahi, wapas le jao", ref, in(nlu.IntentRefuseDontWant), mExact},
	{"hinglish", "chahiye hi nahi", ref, in(nlu.IntentRefuseDontWant), mExact},
	{"hinglish", "deliver mat karo, return kar do", ref, in(nlu.IntentRefuseDontWant), mExact},
	{"hinglish", "cancel mat karo, bhej do", ref, anyIntent, mAbstain},
	{"hinglish", "chahiye bhi aur wapas bhi le jao", ref, anyIntent, mAbstain},
	{"hinglish", "online nahi, cash dunga", pay, in(nlu.IntentCashLater), mExact},
	{"hinglish", "upi nahi hai, cash de dunga", pay, in(nlu.IntentCashLater), mExact},

	// --- Hindi (Devanagari) -------------------------------------------------
	{"hi", "कल नहीं परसों", nr, rs(2, ""), mExact},
	{"hi", "कल नहीं, परसों शाम को", nr, rs(2, "evening"), mExact},
	{"hi", "कल सुबह नहीं, कल शाम", nr, rs(1, "evening"), mExact},
	{"hi", "कल मत आना, परसों दोपहर आना", nr, rs(2, "afternoon"), mExact},
	{"hi", "सुबह नहीं, शाम को आइए कल", nr, rs(1, "evening"), mExact},
	{"hi", "मुझे चाहिए नहीं, वापस ले जाओ", ref, in(nlu.IntentRefuseDontWant), mExact},
	{"hi", "कल नहीं तो परसों सुबह", nr, anyIntent, mAbstain},
	{"hi", "कल या परसों, शाम को", nr, anyIntent, mAbstain},

	// --- Tamil --------------------------------------------------------------
	{"ta", "நாளை இல்லை, நாளை மறுநாள் மாலை", nr, rs(2, "evening"), mExact},
	{"ta", "நாளை வேண்டாம், நாளை மறுநாள் காலை", nr, rs(2, "morning"), mExact},
	{"ta", "காலை இல்லை, மாலை நாளை வாருங்கள்", nr, rs(1, "evening"), mExact},
	{"ta", "இன்று இல்லை நாளை மதியம்", nr, rs(1, "afternoon"), mExact},
	{"ta", "நாளை அல்லது நாளை மறுநாள் மாலை", nr, anyIntent, mAbstain},
	{"tanglish", "naalai illa, naalanniki maalai", nr, rs(2, "evening"), mExact},
}

func TestNegationTypoConflict(t *testing.T) {
	var correct, abstain, wrongConf int
	for _, c := range negCases {
		r := nlu.Parse(c.text, c.ctx)
		var ok bool
		why := ""
		if c.mode != mAbstain {
			ok, why = check(r, c.w)
		}
		switch {
		case c.mode == mAbstain && !r.Confident:
			abstain++
		case c.mode == mAbstain:
			wrongConf++
			t.Errorf("[%s] %q: must not be confident, got %s %v", c.lang, c.text, r.Top(), r.Reasons)
		case ok:
			correct++
		case !r.Confident && c.mode == mSafe:
			abstain++
		case !r.Confident:
			abstain++
			t.Errorf("[%s] %q: abstained, want a correct parse (%s) %v", c.lang, c.text, why, r.Reasons)
		default:
			wrongConf++
			t.Errorf("[%s] %q: CONFIDENTLY WRONG (%s) %v", c.lang, c.text, why, r.Reasons)
		}
	}
	t.Logf("TOTAL %d  correct=%d  abstain=%d  wrong+confident=%d", len(negCases), correct, abstain, wrongConf)
	if wrongConf > 0 {
		t.Errorf("%d negation/typo/conflict cases were parsed confidently but wrongly (must be 0)", wrongConf)
	}
}

// The reported strings must also be either right or non-confident in every
// context the engine may parse them in.
func TestReportedMisparsesAnyContext(t *testing.T) {
	ctxs := []nlu.Context{nr, ref, cf, pay, rtoConfirm, {}}
	for _, ctx := range ctxs {
		r := nlu.Parse("not tmrw.. day aftr, morning", ctx)
		if r.Confident && (r.Date == nil || r.Date.Offset == nil || *r.Date.Offset != 2) {
			t.Errorf("ctx %v: confident with date %+v: %v", ctx, r.Date, r.Reasons)
		}
		r = nlu.Parse("nhi chaiye ab wapis le jao", ctx)
		if r.Confident && r.Top() != nlu.IntentRefuseDontWant {
			t.Errorf("ctx %v: confident %s: %v", ctx, r.Top(), r.Reasons)
		}
		if r.Has(nlu.IntentWantIt) && r.Top() == nlu.IntentWantIt {
			t.Errorf("ctx %v: want_it on a refusal: %v", ctx, r.Reasons)
		}
	}
}
