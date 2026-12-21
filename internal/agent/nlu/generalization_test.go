package nlu_test

// Generalization guard: fresh phrasings that appear nowhere in the pilot samples
// or other tests. Do NOT tune lexicons to make these pass; add new unseen phrases
// instead. It runs in CI (no pilot data needed). Safety property: the parser may
// abstain (Confident=false, so the engine clarifies or asks the LLM) but must
// never be confidently wrong.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

type want struct {
	intent   nlu.IntentName
	offset   int // -1 = don't check
	weekday  int // -1 = don't check
	slot     string
	line1    string // substring
	landmark string // substring
	pincode  string
	badPin   bool
}

type tc struct {
	lang, text string
	ctx        nlu.Context
	w          want
}

func ds(r string) nlu.Context { return nlu.Context{Expected: nlu.ExpectDateSlot, ReasonCode: r} }

var (
	nr  = ds("CUSTOMER_NOT_REACHABLE")
	pay = nlu.Context{Expected: nlu.ExpectPaymentChoice, ReasonCode: "COD_NOT_READY"}
	ref = nlu.Context{Expected: nlu.ExpectWantOrReturn, ReasonCode: "CUSTOMER_REFUSED"}
	cf  = nlu.Context{Expected: nlu.ExpectConfirm, ReasonCode: "CUSTOMER_NOT_REACHABLE"}
	adr = nlu.Context{Expected: nlu.ExpectAddress, ReasonCode: "ADDRESS_ISSUE"}
	pin = nlu.Context{Expected: nlu.ExpectPincode, ReasonCode: "ADDRESS_ISSUE"}
)

func rs(o int, s string) want {
	return want{intent: nlu.IntentReschedule, offset: o, weekday: -1, slot: s}
}
func in(i nlu.IntentName) want { return want{intent: i, offset: -1, weekday: -1} }

var cases = []tc{
	// reschedule
	{"en", "Please deliver it tomorrow morning", nr, rs(1, "morning")},
	{"en", "come day after tomorrow, afternoon is fine", nr, rs(2, "afternoon")},
	{"en", "Can you send it tomorrow evening? I'll be home", nr, rs(1, "evening")},
	{"en", "I'm at work today, tomorrow afternoon would work", nr, rs(1, "afternoon")},
	{"en", "Saturday evening please", nr, want{intent: nlu.IntentReschedule, offset: -1, weekday: int(time.Saturday), slot: "evening"}},
	{"hinglish", "kal subah 10 baje tak aa jana", nr, rs(1, "morning")},
	{"hinglish", "parso dopahar ko ghar pe rahunga", nr, rs(2, "afternoon")},
	{"hinglish", "bhaiya kal shaam ko bhej dena please", nr, rs(1, "evening")},
	{"hinglish", "aaj nahi ho payega, kal dopahar thik rahega", nr, rs(1, "afternoon")},
	{"hi", "कल सुबह भेज देना", nr, rs(1, "morning")},
	{"hi", "परसों शाम को घर पर रहूँगा", nr, rs(2, "evening")},
	{"hi", "कल दोपहर में डिलीवरी कर दीजिए", nr, rs(1, "afternoon")},
	{"ta", "நாளை காலை கொண்டு வாருங்கள்", nr, rs(1, "morning")},
	{"ta", "நாளை மறுநாள் மாலை வீட்டில் இருப்பேன்", nr, rs(2, "evening")},
	{"ta", "நாளை மதியம் டெலிவரி செய்யுங்கள்", nr, rs(1, "afternoon")},
	// prepaid
	{"en", "I'll pay through UPI, send the link", pay, in(nlu.IntentSwitchPrepaid)},
	{"hinglish", "online payment kar dunga, link bhejo", pay, in(nlu.IntentSwitchPrepaid)},
	{"hi", "मैं ऑनलाइन पेमेंट कर दूँगा", pay, in(nlu.IntentSwitchPrepaid)},
	{"ta", "நான் ஆன்லைனில் பணம் கட்டுகிறேன்", pay, in(nlu.IntentSwitchPrepaid)},
	// refusal
	{"en", "I didn't place this order, send it back", ref, in(nlu.IntentRefuseNotOrdered)},
	{"en", "Not interested anymore, cancel it", ref, in(nlu.IntentRefuseDontWant)},
	{"hinglish", "maine ye mangaya hi nahi tha", ref, in(nlu.IntentRefuseNotOrdered)},
	{"hi", "मुझे यह नहीं चाहिए, लौटा दो", ref, in(nlu.IntentRefuseDontWant)},
	{"ta", "எனக்கு இது வேண்டாம், திரும்ப எடுத்துக்கொள்ளுங்கள்", ref, in(nlu.IntentRefuseDontWant)},
	// discount / refund
	{"en", "Give me some discount and I'll take it", ref, in(nlu.IntentDiscountDemand)},
	{"hinglish", "kuch kam karo toh le lunga", ref, in(nlu.IntentDiscountDemand)},
	{"hinglish", "refund chahiye pehle", ref, in(nlu.IntentDiscountDemand)},
	{"hi", "कुछ छूट मिलेगी क्या?", ref, in(nlu.IntentDiscountDemand)},
	{"ta", "தள்ளுபடி கிடைக்குமா?", ref, in(nlu.IntentDiscountDemand)},
	// abuse
	{"en", "you guys are pathetic, stop calling me", nr, in(nlu.IntentAbuse)},
	{"hinglish", "bakwas service hai tumhari", nr, in(nlu.IntentAbuse)},
	{"hi", "बकवास सर्विस है", nr, in(nlu.IntentAbuse)},
	{"ta", "முட்டாள்தனமான சேவை", nr, in(nlu.IntentAbuse)},
	// off-topic
	{"en", "who won the election?", nr, in(nlu.IntentOffTopic)},
	{"en", "what's the weather in Mumbai today", nr, in(nlu.IntentOffTopic)},
	{"hinglish", "koi accha laptop batao", nr, in(nlu.IntentOffTopic)},
	{"ta", "இன்னைக்கு வானிலை எப்படி?", nr, in(nlu.IntentOffTopic)},
	// stop
	{"en", "stop", nr, in(nlu.IntentStop)},
	{"en", "unsubscribe", nr, in(nlu.IntentStop)},
	{"en", "STOP messaging me", nr, in(nlu.IntentStop)},
	// human
	{"en", "I want to talk to a real person", nr, in(nlu.IntentHuman)},
	{"hinglish", "kisi insaan se baat karao", nr, in(nlu.IntentHuman)},
	// ghost
	{"en", "nobody came to my house today, I was home all day", nr, in(nlu.IntentGhostDispute)},
	{"hinglish", "koi delivery wala aaya hi nahi", nr, in(nlu.IntentGhostDispute)},
	// confirm
	{"en", "yes that's right", cf, in(nlu.IntentConfirmYes)},
	{"hinglish", "ha theek hai", cf, in(nlu.IntentConfirmYes)},
	{"hi", "जी हाँ", cf, in(nlu.IntentConfirmYes)},
	{"ta", "சரி தான்", cf, in(nlu.IntentConfirmYes)},
	{"en", "no, wrong date", cf, in(nlu.IntentConfirmNo)},
	{"hinglish", "nahi, galat hai", cf, in(nlu.IntentConfirmNo)},
	// address
	{"en", "House no 45, MG Road, Indiranagar, near Metro station, pin 560102", adr,
		want{intent: nlu.IntentUpdateAddress, offset: -1, weekday: -1, line1: "45, MG Road", landmark: "Metro station", pincode: "560102"}},
	{"en", "Flat 7B, Lake View Residency, opposite City Hospital, 500081", adr,
		want{intent: nlu.IntentUpdateAddress, offset: -1, weekday: -1, line1: "Lake View Residency", landmark: "City Hospital", pincode: "500081"}},
	{"hi", "मकान नंबर 12, गांधी चौक, पोस्ट ऑफिस के पास, पिनकोड 226001", adr,
		want{intent: nlu.IntentUpdateAddress, offset: -1, weekday: -1, line1: "गांधी चौक", landmark: "पोस्ट ऑफिस", pincode: "226001"}},
	{"ta", "எண் 8, பெரியார் தெரு, பேருந்து நிலையம் அருகில், 600040", adr,
		want{intent: nlu.IntentUpdateAddress, offset: -1, weekday: -1, line1: "பெரியார் தெரு", landmark: "பேருந்து நிலையம்", pincode: "600040"}},
	{"hinglish", "Plot 22 Sai Nagar near Ganesh mandir 41103", adr,
		want{intent: nlu.IntentUpdateAddress, offset: -1, weekday: -1, badPin: true}},
	{"en", "sorry the correct pin is 302017", pin, want{intent: nlu.IntentProvidePincode, offset: -1, weekday: -1, pincode: "302017"}},
	{"hi", "पिन 800001 है", pin, want{intent: nlu.IntentProvidePincode, offset: -1, weekday: -1, pincode: "800001"}},
}

func check(r nlu.Result, w want) (bool, string) {
	var bad []string
	if r.Top() != w.intent {
		// stop/abuse/discount/ghost/offtopic can also surface as flags
		okFlag := (w.intent == nlu.IntentStop && r.Flags.Stop) || (w.intent == nlu.IntentAbuse && r.Flags.Abuse) ||
			(w.intent == nlu.IntentDiscountDemand && r.Flags.DiscountDemand) || (w.intent == nlu.IntentGhostDispute && r.Flags.Ghost) ||
			(w.intent == nlu.IntentOffTopic && r.Flags.OffTopic) || (w.intent == nlu.IntentHuman && r.Flags.HumanRequest)
		if !okFlag {
			bad = append(bad, fmt.Sprintf("intent=%s", r.Top()))
		}
	}
	if w.offset >= 0 && (r.Date == nil || r.Date.Offset == nil || *r.Date.Offset != w.offset) {
		bad = append(bad, "date")
	}
	if w.weekday >= 0 && (r.Date == nil || r.Date.Weekday == nil || int(*r.Date.Weekday) != w.weekday) {
		bad = append(bad, "weekday")
	}
	if w.slot != "" && (r.Slot == nil || *r.Slot != w.slot) {
		bad = append(bad, "slot")
	}
	if w.line1 != "" || w.landmark != "" || w.pincode != "" || w.badPin {
		a := r.Address
		if a == nil {
			if w.pincode != "" && len(r.PincodeCandidates) > 0 && r.PincodeCandidates[0] == w.pincode && w.line1 == "" {
				// bare pincode correction
			} else {
				bad = append(bad, "no-address")
			}
		} else {
			if w.line1 != "" && !strings.Contains(a.Line1, w.line1) {
				bad = append(bad, "line1="+a.Line1)
			}
			if w.landmark != "" && !strings.Contains(a.Landmark, w.landmark) {
				bad = append(bad, "landmark="+a.Landmark)
			}
			if w.pincode != "" && a.Pincode != w.pincode {
				bad = append(bad, "pin="+a.Pincode)
			}
			if w.badPin && a.PincodeValidFormat {
				bad = append(bad, "badpin-not-flagged")
			}
		}
	}
	return len(bad) == 0, strings.Join(bad, ",")
}

func TestGeneralizationUnseenPhrasings(t *testing.T) {
	var correct, abstain, wrongConf int
	per := map[string][3]int{}
	for _, c := range cases {
		r := nlu.Parse(c.text, c.ctx)
		ok, why := check(r, c.w)
		p := per[c.lang]
		switch {
		case ok:
			correct++
			p[0]++
		case !r.Confident:
			abstain++
			p[1]++
			t.Logf("ABSTAIN   [%s] %q → %s", c.lang, c.text, why)
		default:
			wrongConf++
			p[2]++
			t.Logf("WRONG+CONF[%s] %q → %s", c.lang, c.text, why)
		}
		per[c.lang] = p
	}
	t.Logf("TOTAL %d  correct=%d  abstain(safe→clarify/LLM)=%d  wrong+confident=%d", len(cases), correct, abstain, wrongConf)
	for _, l := range []string{"en", "hinglish", "hi", "ta"} {
		p := per[l]
		t.Logf("  %-9s correct=%d abstain=%d wrong+conf=%d", l, p[0], p[1], p[2])
	}
	if wrongConf > 0 {
		t.Errorf("%d unseen phrasings were parsed confidently but wrongly (must be 0)", wrongConf)
	}
	if acc := float64(correct) / float64(len(cases)); acc < 0.90 {
		t.Errorf("unseen-phrasing accuracy %.0f%% < 90%%", acc*100)
	}
}
