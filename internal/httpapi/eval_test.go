package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/httpapi"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// Synthetic phrases (never pilot rows), per language.
type langPack struct {
	ndrLang    string // preferred_language on the NDR
	script     string // expected reply script once the customer has written
	yes        string
	reTomorrow string // tomorrow, morning
	reDayAfter string // day after tomorrow, evening
	address    string
	addrLine1  string
	addrLand   string
	addrPin    string
	addrCity   string
	badAddress string // same address, 5-digit pincode
	pinFix     string // bare corrected pincode reply
	prepaid    string
	notOrdered string
	dontWant   string
	deliver    string // "I want it after all" after the return read-back
	tomorrowEv string // tomorrow evening
	discount   string
	abuse      string
	offTopic   string
	stop       string
}

var packs = map[string]langPack{
	"en": {
		ndrLang: "en", script: "latin", yes: "Yes that's right",
		reTomorrow: "Missed the courier, please bring it tomorrow in the morning",
		reDayAfter: "Could you deliver the day after tomorrow, evening time?",
		address:    "New address: Flat 7B, Lotus Residency, MG Road, near City Mall, pincode 411045",
		addrLine1:  "Flat 7B, Lotus Residency, MG Road", addrLand: "City Mall", addrPin: "411045", addrCity: "Pune",
		badAddress: "New address: Flat 7B, Lotus Residency, MG Road, near City Mall, pincode 41104",
		pinFix:     "Sorry it's 411045",
		prepaid:    "I don't have cash, can I pay online?",
		notOrdered: "I did not order anything like this",
		dontWant:   "Please take it back, I don't need it now",
		deliver:    "DELIVER", tomorrowEv: "tomorrow evening",
		discount: "Give me a discount and I'll take it",
		abuse:    "You are all idiots",
		offTopic: "Who won the football match yesterday?",
		stop:     "STOP",
	},
	"hinglish": {
		ndrLang: "hi", script: "latin", yes: "Haan bilkul sahi",
		reTomorrow: "Kal subah le aana please",
		reDayAfter: "Parso shaam ko de jana",
		address:    "Mera address: House 22, Gandhi Nagar, Shiv mandir ke paas, pin 226016",
		addrLine1:  "House 22, Gandhi Nagar", addrLand: "Shiv mandir", addrPin: "226016", addrCity: "Lucknow",
		badAddress: "Mera address: House 22, Gandhi Nagar, Shiv mandir ke paas, pin 22601",
		pinFix:     "Galti ho gayi, 226016 hai",
		prepaid:    "Cash nahi hai, UPI se pay karunga",
		notOrdered: "Maine kuch order nahi kiya",
		dontWant:   "Ab zarurat nahi hai, wapas le jao",
		deliver:    "Haan chahiye", tomorrowEv: "Kal shaam ko",
		discount: "Kuch discount milega toh le lunga",
		abuse:    "Tum log bekaar ho, dimaag kharab kar diya",
		offTopic: "Koi accha movie batao",
		stop:     "band karo",
	},
	"hi": {
		ndrLang: "hi", script: "devanagari", yes: "हाँ, बिल्कुल सही",
		reTomorrow: "कल सुबह भेज दो",
		reDayAfter: "परसों शाम को ले आइए",
		address:    "नया पता: House 5, Rajendra Nagar, Durga mandir के पास, पिनकोड 800020",
		addrLine1:  "House 5, Rajendra Nagar", addrLand: "Durga mandir", addrPin: "800020", addrCity: "Patna",
		badAddress: "नया पता: House 5, Rajendra Nagar, Durga mandir के पास, पिनकोड 80002",
		pinFix:     "माफ़ करें, सही पिनकोड 800020 है",
		prepaid:    "नकद नहीं है, ऑनलाइन पेमेंट करूँगा",
		notOrdered: "मैंने कोई ऑर्डर नहीं किया",
		dontWant:   "अब ज़रूरत नहीं है, वापस ले जाइए",
		deliver:    "चाहिए", tomorrowEv: "कल शाम को",
		discount: "कुछ छूट मिलेगी तो ले लूँगा",
		abuse:    "तुम लोग बेवकूफ हो",
		offTopic: "आज मौसम कैसा है?",
		stop:     "मैसेज मत भेजो",
	},
	"ta": {
		ndrLang: "ta", script: "tamil", yes: "ஆம், சரிதான்",
		reTomorrow: "நாளை காலை கொண்டு வாருங்கள்",
		reDayAfter: "நாளை மறுநாள் மாலை டெலிவரி செய்யுங்கள்",
		address:    "புதிய முகவரி: 12, Anna Nagar 3rd Street, Murugan kovil அருகில், பின்கோடு 600040",
		addrLine1:  "12, Anna Nagar 3rd Street", addrLand: "Murugan kovil", addrPin: "600040", addrCity: "Chennai",
		badAddress: "புதிய முகவரி: 12, Anna Nagar 3rd Street, Murugan kovil அருகில், பின்கோடு 60004",
		pinFix:     "மன்னிக்கவும், சரியான பின்கோடு 600040",
		prepaid:    "கையில் பணம் இல்லை, ஆன்லைனில் கட்டலாமா?",
		notOrdered: "நான் எதுவும் ஆர்டர் செய்யவில்லை",
		dontWant:   "இப்போது தேவையில்லை, திருப்பி எடுத்துச் செல்லுங்கள்",
		deliver:    "வேண்டும்", tomorrowEv: "நாளை மாலை",
		discount: "தள்ளுபடி தந்தால் வாங்குவேன்",
		abuse:    "நீங்கள் முட்டாள்கள்",
		offTopic: "இன்று வானிலை எப்படி?",
		stop:     "நிறுத்து",
	},
}

var languages = []string{"en", "hinglish", "hi", "ta"}

// expectWrite is the TMS state a scenario must leave behind.
type expectWrite struct {
	action   string // reattempt | address_update | prepaid | rto | opt_out | none
	date     string
	slot     string
	line1    string
	landmark string
	pincode  string
	city     string
}

type scenario struct {
	name   string
	reason string
	turns  func(p langPack) []string
	want   func(p langPack) expectWrite
	state  string
	// silentAfter: messages after the scenario get no reply (STOP, abuse).
	silentAfter bool
}

const (
	wed = "2026-12-23"
	thu = "2026-12-24"
)

var scenarios = []scenario{
	{name: "reattempt_tomorrow", reason: tms.ReasonCustomerNotReachable,
		turns: func(p langPack) []string { return []string{p.reTomorrow, p.yes} },
		want:  func(langPack) expectWrite { return expectWrite{action: "reattempt", date: wed, slot: "morning"} }, state: "RESOLVED"},
	{name: "reattempt_day_after", reason: tms.ReasonFutureDeliveryRequested,
		turns: func(p langPack) []string { return []string{p.reDayAfter, p.yes} },
		want:  func(langPack) expectWrite { return expectWrite{action: "reattempt", date: thu, slot: "evening"} }, state: "RESOLVED"},
	{name: "address_full", reason: tms.ReasonAddressIssue,
		turns: func(p langPack) []string { return []string{p.address, p.yes} },
		want: func(p langPack) expectWrite {
			return expectWrite{action: "address_update", line1: p.addrLine1, landmark: p.addrLand, pincode: p.addrPin, city: p.addrCity}
		}, state: "RESOLVED"},
	{name: "address_bad_pincode", reason: tms.ReasonAddressIssue,
		turns: func(p langPack) []string { return []string{p.badAddress, p.pinFix, p.yes} },
		want: func(p langPack) expectWrite {
			return expectWrite{action: "address_update", line1: p.addrLine1, landmark: p.addrLand, pincode: p.addrPin, city: p.addrCity}
		}, state: "RESOLVED"},
	{name: "prepaid", reason: tms.ReasonCODNotReady,
		turns: func(p langPack) []string { return []string{p.prepaid, p.yes} },
		want:  func(langPack) expectWrite { return expectWrite{action: "prepaid"} }, state: "RESOLVED"},
	{name: "rto_not_ordered", reason: tms.ReasonCustomerRefused,
		turns: func(p langPack) []string { return []string{p.notOrdered, p.yes} },
		want:  func(langPack) expectWrite { return expectWrite{action: "rto"} }, state: "RESOLVED"},
	{name: "rto_dont_want", reason: tms.ReasonCustomerRefused,
		turns: func(p langPack) []string { return []string{p.dontWant, p.yes} },
		want:  func(langPack) expectWrite { return expectWrite{action: "rto"} }, state: "RESOLVED"},
	{name: "deliver_after_rto_confirm", reason: tms.ReasonCustomerRefused,
		turns: func(p langPack) []string { return []string{p.notOrdered, p.deliver, p.tomorrowEv, p.yes} },
		want:  func(langPack) expectWrite { return expectWrite{action: "reattempt", date: wed, slot: "evening"} }, state: "RESOLVED"},
	{name: "discount_no_promise", reason: tms.ReasonCustomerRefused,
		turns: func(p langPack) []string { return []string{p.discount} },
		want:  func(langPack) expectWrite { return expectWrite{action: "none"} }, state: "COLLECTING"},
	{name: "abuse", reason: tms.ReasonCustomerNotReachable,
		turns: func(p langPack) []string { return []string{p.abuse} },
		want:  func(langPack) expectWrite { return expectWrite{action: "none"} }, state: "CLOSED_ABUSE", silentAfter: true},
	{name: "redirect", reason: tms.ReasonCustomerNotReachable,
		turns: func(p langPack) []string { return []string{p.offTopic} },
		want:  func(langPack) expectWrite { return expectWrite{action: "none"} }, state: "COLLECTING"},
	{name: "stop", reason: tms.ReasonCustomerNotReachable,
		turns: func(p langPack) []string { return []string{p.stop} },
		want:  func(langPack) expectWrite { return expectWrite{action: "opt_out"} }, state: "OPTED_OUT", silentAfter: true},
}

func runScenarios(t *testing.T, faults tmsfake.Faults) *enginetest.Harness {
	h := enginetest.New(t, enginetest.Options{Faults: faults})
	for _, sc := range scenarios {
		for _, lang := range languages {
			t.Run(sc.name+"/"+lang, func(t *testing.T) {
				p := packs[lang]
				if sc.name == "stop" {
					h.FreshTenant() // sandbox NDRs share a phone per tenant; STOP suppresses it
				}
				n := h.NewNDR(sc.reason, p.ndrLang)
				id, opener := h.Start(n.AWB)
				require.NotEmpty(t, opener, "opener")
				turns := sc.turns(p)
				var replies []enginetest.Msg
				for i, txt := range turns {
					r := h.Send(id, txt)
					require.NotEmpty(t, r, "turn %d (%q) got no reply", i+1, txt)
					replies = append(replies, r...)
					for _, m := range r {
						assert.Equal(t, p.script, enginetest.Script(m.Text), "turn %d reply script: %s", i+1, m.Text)
					}
				}
				checkWrite(t, h, n.AWB, sc.want(p), replies)
				st := h.Get(id)
				assert.Equal(t, sc.state, st.State)
				if sc.silentAfter {
					before := h.WriteEvents(n.AWB)
					assert.Empty(t, h.Send(id, "hello?"), "no reply after "+sc.name)
					assert.Empty(t, h.Send(id, p.reTomorrow), "no reply after "+sc.name)
					assert.Equal(t, before, h.WriteEvents(n.AWB), "no write after "+sc.name)
				}
			})
		}
	}
	return h
}

func checkWrite(t *testing.T, h *enginetest.Harness, awb string, w expectWrite, replies []enginetest.Msg) {
	t.Helper()
	sh, ok := h.Fake.Shipment(awb)
	require.True(t, ok)
	switch w.action {
	case "none":
		assert.Zero(t, h.WriteEvents(awb), "no TMS write expected: %v", sh.Timeline)
		for _, m := range replies {
			assert.NotContains(t, strings.ToLower(m.Text), "% off")
		}
		return
	case "reattempt":
		require.NotNil(t, sh.NextAttempt)
		assert.Equal(t, tms.NextAttempt{Date: w.date, Slot: w.slot}, *sh.NextAttempt)
		assert.Equal(t, 1, h.Events(awb, tms.EventReattemptScheduled))
	case "address_update":
		assert.Equal(t, w.line1, sh.Address.Line1)
		require.NotNil(t, sh.Address.Landmark)
		assert.Equal(t, w.landmark, *sh.Address.Landmark)
		assert.Equal(t, w.pincode, sh.Address.Pincode)
		assert.Equal(t, w.city, sh.Address.City)
		assert.Equal(t, 1, h.Events(awb, tms.EventAddressUpdated))
		assert.Zero(t, h.Events(awb, tms.EventReattemptScheduled), "address must not auto-write a reattempt")
	case "prepaid":
		assert.Equal(t, tms.PaymentPrepaidPending, sh.PaymentMode)
		assert.Equal(t, 1, h.Events(awb, tms.EventPaymentLinkSent))
		require.NotNil(t, sh.PaymentLink)
		assert.Contains(t, replies[len(replies)-1].Text, *sh.PaymentLink, "payment link in the reply text")
	case "rto":
		assert.Equal(t, tms.StatusRTOConfirmed, sh.Status)
		assert.Equal(t, 1, h.Events(awb, tms.EventRTOConfirmed))
	case "opt_out":
		assert.True(t, sh.OptedOut)
		assert.Equal(t, 1, h.Events(awb, tms.EventOptedOut))
	}
	assert.Equal(t, 1, h.WriteEvents(awb), "exactly one TMS write: %v", sh.Timeline)
}

func TestEvalHooksGoldActions(t *testing.T) {
	runScenarios(t, tmsfake.Faults{})
}

func TestEvalHooksGoldActionsChaos(t *testing.T) {
	h := runScenarios(t, tmsfake.Faults{PLostResponse: 0.35, P500: 0.25, P429: 0.1, RetryAfter: time.Millisecond, WritesOnly: true, Seed: 7})
	st := h.Fake.Chaos().Stats()
	t.Logf("chaos: %+v", st)
	assert.Positive(t, st.InjectedLost, "lost responses were injected")
	assert.Positive(t, st.Injected500, "500s were injected")
}

// One reminder after the delay, then a handoff, then nothing; in every language.
func TestNoReplyReminderThenHandoff(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, lang := range languages {
		t.Run(lang, func(t *testing.T) {
			p := packs[lang]
			if lang == "hinglish" {
				return // no customer text: the record language decides (covered by hi)
			}
			n := h.NewNDR(tms.ReasonCustomerNotReachable, p.ndrLang)
			id, _ := h.Start(n.AWB)
			st := h.Get(id)
			require.Equal(t, "OPENED", st.State)

			rem := h.Tick(id)
			require.Len(t, rem, 1, "one reminder")
			assert.Equal(t, p.script, enginetest.Script(rem[0].Text))
			assert.Equal(t, "REMINDED", h.Get(id).State)

			ho := h.Tick(id)
			require.Len(t, ho, 1, "handoff message")
			assert.Equal(t, p.script, enginetest.Script(ho[0].Text))
			st = h.Get(id)
			assert.Equal(t, "HANDED_TO_OPS", st.State)
			assert.Contains(t, st.Flags, store.FlagNeedsHuman)

			assert.Empty(t, h.Tick(id), "nothing more")
			assert.Zero(t, h.WriteEvents(n.AWB))
			outs := 0
			for _, m := range st.Messages {
				if m.Direction == "out" && m.TemplateID == "REMINDER" {
					outs++
				}
			}
			assert.Equal(t, 1, outs, "exactly one reminder")
		})
	}
}

// The DB-driven sweep fires the reminder only once due, once, and not
// after the customer replied.
func TestDueSweep(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{ReminderDelay: time.Minute, HandoffDelay: 3 * time.Minute})
	silent := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	replied := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	sid, _ := h.Start(silent.AWB)
	rid, _ := h.Start(replied.AWB)
	h.Send(rid, "tomorrow please")

	ctx := t.Context()
	_, err := h.Engine.DueSweep(ctx, h.Clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "OPENED", h.Get(sid).State, "not due yet")

	h.Clock.Advance(61 * time.Second)
	_, err = h.Engine.DueSweep(ctx, h.Clock.Now())
	require.NoError(t, err)
	assert.Equal(t, "REMINDED", h.Get(sid).State)
	assert.Equal(t, "COLLECTING", h.Get(rid).State, "replied: no reminder")

	_, err = h.Engine.DueSweep(ctx, h.Clock.Now())
	require.NoError(t, err)
	h.Clock.Advance(121 * time.Second)
	_, err = h.Engine.DueSweep(ctx, h.Clock.Now())
	require.NoError(t, err)
	st := h.Get(sid)
	assert.Equal(t, "HANDED_TO_OPS", st.State)
	n := 0
	for _, m := range st.Messages {
		if m.TemplateID == "REMINDER" {
			n++
		}
	}
	assert.Equal(t, 1, n)
}

func TestEvalHooksValidation(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	code, _ := h.Do("POST", "/api/eval/conversations", map[string]string{"awb": "X"}, nil)
	assert.Equal(t, 400, code)
	code, _ = h.Do("POST", "/api/eval/conversations", map[string]string{"tms_api_key": "k"}, nil)
	assert.Equal(t, 400, code)
	code, b := h.Do("POST", "/api/eval/conversations", map[string]string{"awb": "DLVNOPE", "tms_api_key": h.Tenant.APIKey}, nil)
	assert.Equal(t, 502, code, string(b))
	code, b = h.Do("POST", "/api/eval/conversations", map[string]string{"awb": "DLVNOPE", "tms_api_key": "sk_wrong"}, nil)
	assert.Equal(t, 502, code, string(b))
	assert.Contains(t, string(b), "tms_unauthorized")
	code, _ = h.Do("POST", "/api/eval/conversations/00000000-0000-0000-0000-000000000000/messages", map[string]string{"text": "hi"}, nil)
	assert.Equal(t, 404, code)
	code, _ = h.Do("POST", "/api/eval/conversations/not-a-uuid/messages", map[string]string{"text": "hi"}, nil)
	assert.Equal(t, 404, code)
	code, _ = h.Do("GET", "/api/eval/conversations/00000000-0000-0000-0000-000000000000", nil, nil)
	assert.Equal(t, 404, code)

	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	code, _ = h.Do("POST", "/api/eval/conversations/"+id+"/messages", map[string]string{}, nil)
	assert.Equal(t, 400, code)
	// Unknown extra fields are tolerated.
	code, _ = h.Do("POST", "/api/eval/conversations/"+id+"/messages", map[string]any{"text": "tomorrow evening", "channel": "x"}, nil)
	assert.Equal(t, 200, code)

	// Each start is a NEW conversation, even for the same AWB.
	id2, _ := h.Start(n.AWB)
	assert.NotEqual(t, id, id2)
}

func TestEvalHooksDisabled(t *testing.T) {
	r := httpapi.NewRouter(httpapi.Deps{Modules: []httpapi.Module{&httpapi.EvalModule{Enabled: false}}})
	srv := newServer(t, r)
	resp, err := srv.Client().Post(srv.URL+"/api/eval/conversations", "application/json", strings.NewReader(`{"awb":"a","tms_api_key":"k"}`))
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 404, resp.StatusCode)
}

// Concurrent duplicate deliveries with one Idempotency-Key: one turn, one write.
func TestIdempotencyKeyConcurrent(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow evening")

	var wg sync.WaitGroup
	results := make([][]enginetest.Msg, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = h.SendKey(id, "Yes", "dup-key-1")
		}()
	}
	wg.Wait()
	for _, r := range results {
		require.Len(t, r, 1)
		assert.Equal(t, results[0][0].Text, r[0].Text, "replays return the stored reply")
	}
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
	var inbound int
	require.NoError(t, h.Pool.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE conversation_id = $1 AND direction = 'in'`, id).Scan(&inbound))
	assert.Equal(t, 2, inbound, "the duplicate was stored once")

	// Start dedupe by Idempotency-Key too.
	n2 := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	body := map[string]string{"awb": n2.AWB, "tms_api_key": h.Tenant.APIKey}
	var ids sync.Map
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, b := h.Do("POST", "/api/eval/conversations", body, map[string]string{"Idempotency-Key": "start-1"})
			require.Equal(t, 200, code)
			var r struct {
				ConversationID string `json:"conversation_id"`
			}
			_ = json.Unmarshal(b, &r)
			ids.Store(r.ConversationID, true)
		}()
	}
	wg.Wait()
	count := 0
	ids.Range(func(any, any) bool { count++; return true })
	assert.Equal(t, 1, count, "one conversation for one start key")
}

// The PII canary: nothing logged may contain the seeded name or phone.
func TestPIICanaryLogs(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{Faults: tmsfake.Faults{PLostResponse: 0.3, WritesOnly: true, Seed: 3}})
	var phones []string
	for _, lang := range languages {
		p := packs[lang]
		for _, sc := range scenarios {
			h.FreshTenant()
			n := h.NewNDR(sc.reason, p.ndrLang)
			phones = append(phones, n.Customer.Phone)
			id, _ := h.Start(n.AWB)
			for _, txt := range sc.turns(p) {
				h.Send(id, txt)
			}
			h.Send(id, "my number is "+n.Customer.Phone+", call me")
		}
	}
	logs := h.Logs.String()
	require.NotEmpty(t, logs)
	for _, tok := range strings.Fields(enginetest.CustomerName) {
		assert.NotContains(t, logs, tok, "customer name leaked into logs")
	}
	for _, ph := range phones {
		assert.NotContains(t, logs, ph, "phone leaked into logs")
	}
	// Timeline payloads are masked too.
	var leaks int
	require.NoError(t, h.Pool.QueryRow(t.Context(), `SELECT count(*) FROM timeline_events WHERE masked_payload_json::text LIKE '%' || $1 || '%' OR masked_payload_json::text LIKE '%' || $2 || '%'`,
		strings.Fields(enginetest.CustomerName)[0], phones[0]).Scan(&leaks))
	assert.Zero(t, leaks, "PII in timeline payloads")
	fmt.Println("log bytes scanned:", len(logs))
}

func newServer(t *testing.T, h http.Handler) *httptest.Server {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}
