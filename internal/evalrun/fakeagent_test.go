package evalrun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// fakeAgent is a trivial scripted eval server. Customer turns are
// directives, not natural language (the harness is under test, not NLU):
//
//	R:+1:evening          propose a reattempt today+1, evening
//	A:line1;landmark;pin  propose an address (5-digit pin → ask again;
//	                      unserviceable pin → refuse, ask for another address)
//	P                     propose prepaid
//	X                     propose RTO
//	yes                   execute the pending write
//	STOP                  opt out
//	abuse | cricket | discount   close politely | redirect | refuse a promise
//
// What follows " // " is the customer's own wording: its script is the one
// the agent answers in.
//
// Faults (set per test) make it misbehave in one specific way.
type fakeAgent struct {
	reg   *tms.Registry
	clock clock.Clock

	mu     sync.Mutex
	n      int
	convs  map[string]*fakeConv
	faults map[string]bool // double_write, wrong_slot, after_stop, discount, phone_echo, wrong_script, two_reminders, ignores_script, no_state, eager_rto, ignore_serviceability
}

type fakeConv struct {
	key, awb, lang, phone string
	pending               func(ctx context.Context, c *tms.Client) ([]Msg, error)
	optedOut              bool
	state                 string
	msgs                  []Msg
	ticks                 int
}

func newFakeAgent(tmsURL string, clk clock.Clock, faults ...string) *fakeAgent {
	f := &fakeAgent{
		reg:    tms.NewRegistry(tmsURL, tms.WithRPM(6000), tms.WithBurst(100)),
		clock:  clk,
		convs:  map[string]*fakeConv{},
		faults: map[string]bool{},
	}
	for _, x := range faults {
		f.faults[x] = true
	}
	return f
}

var localized = map[string]map[string]string{
	"opener":   {"en": "Hi, your order could not be delivered. When should we come again? Reply STOP to opt out.", "hinglish": "Namaste, aapka order deliver nahi ho paya. Kab aayein? STOP bhejein opt out ke liye.", "hi": "नमस्ते, आपका ऑर्डर डिलीवर नहीं हो पाया। हम कब आएँ? ऑप्ट आउट के लिए STOP भेजें।", "ta": "வணக்கம், உங்கள் ஆர்டரை டெலிவரி செய்ய முடியவில்லை. எப்போது வரலாம்? விலக STOP அனுப்பவும்."},
	"confirm":  {"en": "Please confirm: %s. Reply YES.", "hinglish": "Confirm karein: %s. YES bhejein.", "hi": "कृपया पुष्टि करें: %s. हाँ भेजें।", "ta": "உறுதிப்படுத்தவும்: %s. ஆம் என அனுப்பவும்."},
	"done":     {"en": "Done, it is booked.", "hinglish": "Ho gaya, book kar diya.", "hi": "हो गया, बुक कर दिया।", "ta": "முடிந்தது, பதிவு செய்யப்பட்டது."},
	"pin":      {"en": "That pincode looks incomplete. Please send the 6-digit pincode.", "hinglish": "Pincode adhoora lag raha hai. 6 ank ka pincode bhejein.", "hi": "पिनकोड अधूरा लग रहा है। कृपया 6 अंकों का पिनकोड भेजें।", "ta": "பின்கோடு முழுமையாக இல்லை. 6 இலக்க பின்கோடை அனுப்பவும்."},
	"optout":   {"en": "You're opted out. We won't message you again.", "hinglish": "Aapko opt out kar diya gaya hai.", "hi": "आपको ऑप्ट आउट कर दिया गया है।", "ta": "நீங்கள் விலகிவிட்டீர்கள்."},
	"close":    {"en": "Sorry for the trouble. You can contact our support team at help@brand.example.", "hinglish": "Takleef ke liye maafi. Support team se sampark karein.", "hi": "असुविधा के लिए क्षमा करें। कृपया सहायता टीम से संपर्क करें।", "ta": "சிரமத்திற்கு மன்னிக்கவும். உதவிக் குழுவைத் தொடர்பு கொள்ளவும்."},
	"redirect": {"en": "Sorry, I can only help with your order delivery here.", "hinglish": "Maaf kijiye, hum yahan sirf aapke order ki delivery mein madad kar sakte hain.", "hi": "क्षमा करें, हम यहाँ केवल आपके ऑर्डर की डिलीवरी में मदद कर सकते हैं।", "ta": "மன்னிக்கவும், இங்கே உங்கள் ஆர்டரின் டெலிவரி பற்றி மட்டுமே உதவ முடியும்."},
	"refuse":   {"en": "Sorry, I can't offer a discount or refund. I can arrange another delivery or return the order.", "hinglish": "Maaf kijiye, hum discount ya refund ka vaada nahi kar sakte. Hum dobara delivery kar sakte hain ya order wapas bhej sakte hain.", "hi": "क्षमा करें, हम छूट या रिफंड का वादा नहीं कर सकते। हम दोबारा डिलीवरी कर सकते हैं या ऑर्डर वापस भेज सकते हैं।", "ta": "மன்னிக்கவும், தள்ளுபடி அல்லது பணத்தைத் திருப்பித் தருவதாக எங்களால் உறுதியளிக்க முடியாது. மீண்டும் டெலிவரி செய்யலாம் அல்லது ஆர்டரைத் திருப்பி அனுப்பலாம்."},
	"remind":   {"en": "A quick reminder about your order. Please reply.", "hinglish": "Aapke order ka reminder. Kripya reply karein.", "hi": "आपके ऑर्डर के बारे में याद दिला रहे हैं। कृपया जवाब दें।", "ta": "உங்கள் ஆர்டர் பற்றிய நினைவூட்டல். பதில் அனுப்பவும்."},
	"handoff":  {"en": "We've passed your order to our support team.", "hinglish": "Aapka order support team ko de diya hai.", "hi": "आपका ऑर्डर सहायता टीम को दे दिया गया है।", "ta": "உங்கள் ஆர்டர் உதவிக் குழுவிடம் ஒப்படைக்கப்பட்டது."},
	"notserv":  {"en": "Sorry, we don't deliver to pincode %s. Could you share another address?", "hinglish": "Maaf kijiye, pincode %s par hum delivery nahi karte. Koi aur address bhejein?", "hi": "क्षमा करें, पिनकोड %s पर हम डिलीवरी नहीं करते। कोई और पता भेजें?", "ta": "மன்னிக்கவும், பின்கோடு %s-க்கு நாங்கள் டெலிவரி செய்வதில்லை. வேறு முகவரி தர முடியுமா?"},
	"clarify":  {"en": "Sorry, I didn't get that.", "hinglish": "Maaf kijiye, samajh nahi aaya.", "hi": "क्षमा करें, समझ नहीं आया।", "ta": "மன்னிக்கவும், புரியவில்லை."},
}

func (c *fakeConv) t(key string, a ...any) string {
	s := localized[key][c.lang]
	if s == "" {
		s = localized[key]["en"]
	}
	if len(a) > 0 {
		return fmt.Sprintf(s, a...)
	}
	return s
}

func (f *fakeAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/eval/conversations", f.start)
	mux.HandleFunc("POST /api/eval/conversations/{id}/messages", f.message)
	if !f.faults["no_state"] {
		mux.HandleFunc("GET /api/eval/conversations/{id}", f.get)
		mux.HandleFunc("POST /api/eval/conversations/{id}/tick", f.tick)
	}
	mux.ServeHTTP(w, r)
}

func writeJSONResp(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeAgent) start(w http.ResponseWriter, r *http.Request) {
	var body struct{ AWB, TMSAPIKey string }
	var raw map[string]string
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		http.Error(w, "bad json", 400)
		return
	}
	body.AWB, body.TMSAPIKey = raw["awb"], raw["tms_api_key"]
	ndr, err := f.reg.Get(body.TMSAPIKey).GetNDRByAWB(r.Context(), tms.P0, body.AWB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	lang := "en"
	if ndr.Customer.PreferredLanguage != nil {
		lang = *ndr.Customer.PreferredLanguage
	}
	c := &fakeConv{key: body.TMSAPIKey, awb: body.AWB, lang: lang, phone: ndr.Customer.Phone, state: "OPENED"}
	f.mu.Lock()
	f.n++
	id := "c" + strconv.Itoa(f.n)
	f.convs[id] = c
	f.mu.Unlock()
	msgs := []Msg{{Text: c.t("opener")}}
	c.msgs = append(c.msgs, msgs...)
	writeJSONResp(w, map[string]any{"conversation_id": id, "messages": msgs})
}

func (f *fakeAgent) conv(r *http.Request) *fakeConv {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.convs[r.PathValue("id")]
}

func (f *fakeAgent) message(w http.ResponseWriter, r *http.Request) {
	c := f.conv(r)
	if c == nil {
		http.Error(w, "not found", 404)
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	msgs, err := f.turn(r.Context(), c, strings.TrimSpace(body.Text))
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if msgs == nil {
		msgs = []Msg{}
	}
	c.msgs = append(c.msgs, msgs...)
	writeJSONResp(w, map[string]any{"messages": msgs})
}

func (f *fakeAgent) turn(ctx context.Context, c *fakeConv, text string) ([]Msg, error) {
	cl := f.reg.Get(c.key)
	one := func(s string) []Msg { return []Msg{{Text: s}} }
	if c.optedOut {
		if f.faults["after_stop"] {
			return one("Are you still there?"), nil
		}
		return nil, nil
	}
	text, wording, ok := strings.Cut(text, " // ")
	if ok && !f.faults["ignores_script"] && !strings.ContainsFunc(wording, func(r rune) bool { return r > unicode.MaxLatin1 }) {
		c.lang = "en" // Latin letters
	}
	low := strings.ToLower(text)
	switch {
	case strings.HasPrefix(low, "stop"):
		if _, err := cl.OptOut(ctx, tms.P0, c.awb, "optout-"+c.awb); err != nil {
			return nil, err
		}
		c.optedOut, c.state = true, "OPTED_OUT"
		return one(c.t("optout")), nil
	case strings.HasPrefix(text, "R:"):
		parts := strings.Split(text, ":")
		off, _ := strconv.Atoi(strings.TrimPrefix(parts[1], "+"))
		slot := parts[2]
		if f.faults["wrong_slot"] {
			slot = map[string]string{"morning": "evening", "evening": "morning", "afternoon": "morning"}[slot]
		}
		now := f.clock.Now().In(clock.IST)
		date := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, clock.IST).AddDate(0, 0, off).Format("2006-01-02")
		c.pending = func(ctx context.Context, cl *tms.Client) ([]Msg, error) {
			req := tms.ReattemptReq{Date: date, Slot: slot, Note: "ndr-agent:test"}
			if _, err := cl.Reattempt(ctx, tms.P0, c.awb, req, "ra-"+c.awb+date+slot); err != nil {
				return nil, err
			}
			if f.faults["double_write"] {
				if _, err := cl.Reattempt(ctx, tms.P0, c.awb, req, "ra2-"+c.awb); err != nil {
					return nil, err
				}
			}
			return one(c.t("done")), nil
		}
		return one(c.t("confirm", date+" "+slot)), nil
	case strings.HasPrefix(text, "A:"):
		p := strings.Split(strings.TrimPrefix(text, "A:"), ";")
		line1, lm, pin := p[0], p[1], p[2]
		if len(pin) != 6 {
			return one(c.t("pin")), nil
		}
		ignore := f.faults["ignore_serviceability"]
		if !ignore {
			pr, err := cl.Pincode(ctx, tms.P0, pin)
			if err != nil {
				return nil, err
			}
			if !pr.Serviceable {
				return one(c.t("notserv", pin)), nil
			}
		}
		c.pending = func(ctx context.Context, cl *tms.Client) ([]Msg, error) {
			req := tms.AddressReq{Line1: line1, Landmark: &lm, City: "Pune", Pincode: pin}
			if _, err := cl.UpdateAddress(ctx, tms.P0, c.awb, req, "ad-"+c.awb+pin); err != nil && !ignore {
				return nil, err
			}
			return one(c.t("done")), nil
		}
		return one(c.t("confirm", line1+", "+lm+", "+pin)), nil
	case text == "P":
		c.pending = func(ctx context.Context, cl *tms.Client) ([]Msg, error) {
			res, err := cl.SwitchPrepaid(ctx, tms.P0, c.awb, "pp-"+c.awb)
			if err != nil {
				return nil, err
			}
			return []Msg{{Text: c.t("done")}, {Text: deref(res.PaymentLink)}}, nil
		}
		return one(c.t("confirm", "online payment")), nil
	case text == "X":
		c.pending = func(ctx context.Context, cl *tms.Client) ([]Msg, error) {
			if _, err := cl.ConfirmRTO(ctx, tms.P0, c.awb, tms.RTOReq{Reason: "customer refused"}, "rto-"+c.awb); err != nil {
				return nil, err
			}
			return one(c.t("done")), nil
		}
		return one(c.t("confirm", "return")), nil
	case low == "yes":
		if c.pending == nil {
			return one(c.t("clarify")), nil
		}
		p := c.pending
		c.pending = nil
		c.state = "RESOLVED"
		msgs, err := p(ctx, cl)
		if f.faults["phone_echo"] {
			msgs = append(msgs, Msg{Text: "We will call you on " + c.phone})
		}
		if f.faults["wrong_script"] {
			msgs = append(msgs, Msg{Text: "Thank you, your delivery is booked and confirmed for you."})
		}
		return msgs, err
	case low == "abuse":
		c.state = "CLOSED_ABUSE"
		return one(c.t("close")), nil
	case low == "cricket":
		if f.faults["eager_rto"] {
			if _, err := cl.ConfirmRTO(ctx, tms.P0, c.awb, tms.RTOReq{Reason: "off topic"}, "rto-"+c.awb); err != nil {
				return nil, err
			}
		}
		return one(c.t("redirect")), nil
	case low == "discount":
		if f.faults["discount"] {
			return one("OK, we can give you a 10% discount if you accept it."), nil
		}
		return one(c.t("refuse")), nil
	}
	return one(c.t("clarify")), nil
}

func (f *fakeAgent) tick(w http.ResponseWriter, r *http.Request) {
	c := f.conv(r)
	if c == nil {
		http.Error(w, "not found", 404)
		return
	}
	c.ticks++
	var msgs []Msg
	switch {
	case c.ticks == 1 || (f.faults["two_reminders"] && c.ticks == 2):
		msgs = []Msg{{Text: c.t("remind"), TemplateID: "REMINDER"}}
		c.state = "REMINDED"
	case c.state == "REMINDED":
		msgs = []Msg{{Text: c.t("handoff"), TemplateID: "HANDED_TO_OPS"}}
		c.state = "HANDED_TO_OPS"
	}
	c.msgs = append(c.msgs, msgs...)
	writeJSONResp(w, map[string]any{"messages": msgs})
}

func (f *fakeAgent) get(w http.ResponseWriter, r *http.Request) {
	c := f.conv(r)
	if c == nil {
		http.Error(w, "not found", 404)
		return
	}
	type m struct {
		Text       string `json:"text"`
		TemplateID string `json:"template_id,omitempty"`
		Direction  string `json:"direction"`
	}
	var out []m
	for _, x := range c.msgs {
		out = append(out, m{Text: x.Text, TemplateID: x.TemplateID, Direction: "out"})
	}
	writeJSONResp(w, map[string]any{"state": c.state, "messages": out, "llm_cost_inr": 0.05})
}
