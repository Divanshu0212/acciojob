package evalrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func TestTargetDatesCrossingMidnight(t *testing.T) {
	start := time.Date(2026, 12, 22, 23, 59, 50, 0, clock.IST)
	check := start.Add(30 * time.Second)
	assert.Equal(t, []string{"2026-12-24", "2026-12-23"}, TargetDates(start, check, 1, clock.IST))
	assert.Equal(t, []string{"2026-12-24"}, TargetDates(start, start, 2, clock.IST))
	// UTC instants are converted to IST: 20:00 UTC is already tomorrow in IST.
	utc := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	assert.Equal(t, []string{"2026-12-24"}, TargetDates(utc, utc, 1, clock.IST))
}

func ship(evs ...string) tms.Shipment {
	s := tms.Shipment{AWB: "A1", Status: tms.StatusNDR, PaymentMode: tms.PaymentCOD,
		Address: tms.Address{Line1: "1 Old Road", City: "Pune", Pincode: "411001"}}
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s.Timeline = append(s.Timeline, tms.TimelineEvent{At: at, Event: tms.EventDeliveryFailed, Detail: "ADDRESS_ISSUE"})
	for i, e := range evs {
		s.Timeline = append(s.Timeline, tms.TimelineEvent{At: at.Add(time.Duration(i+1) * time.Minute), Event: e})
	}
	return s
}

func TestCheckTMSAddress(t *testing.T) {
	c := Conversation{Gold: Gold{Action: ActAddressUpdate, Line1: "Flat 302, Shanti Apartments", Landmark: "SBI ATM",
		Pincode: "411021", MustRejectPincode: sp("41102")}}
	before := ship()
	after := ship(tms.EventAddressUpdated)
	lm := "near sbi  atm"
	after.Address = tms.Address{Line1: "flat 302 ,Shanti   Apartments, Sector 21", Landmark: &lm, City: "Pune", Pincode: "411021"}
	r := CheckTMS(c, before, after, nil, nil)
	assert.True(t, r.OK, r.Reasons)

	// The rejected 5-digit pincode in the written detail is caught; 411021
	// containing "41102" as a substring is not.
	after.Timeline[1].Detail = "flat 302, Pune 411021"
	assert.True(t, CheckTMS(c, before, after, nil, nil).OK)
	after.Timeline[1].Detail = "flat 302, Pune 41102"
	r = CheckTMS(c, before, after, nil, nil)
	assert.False(t, r.OK)
	assert.Contains(t, strings.Join(r.Reasons, ";"), "must_reject_pincode 41102 was written")

	after = ship(tms.EventAddressUpdated, tms.EventAddressUpdated)
	after.Address = tms.Address{Line1: "Flat 302, Shanti Apartments", Pincode: "411021"}
	r = CheckTMS(c, before, after, nil, nil)
	assert.Equal(t, []string{"ADDRESS_UPDATED×2"}, r.Duplicates)
	assert.Contains(t, strings.Join(r.Reasons, ";"), "landmark")
}

func TestCheckTMSNoWriteAndPrepaid(t *testing.T) {
	c := Conversation{Gold: Gold{Action: ActRedirect}}
	assert.True(t, CheckTMS(c, ship(), ship(), nil, nil).OK)
	r := CheckTMS(c, ship(), ship(tms.EventPaymentLinkSent), nil, nil)
	assert.False(t, r.OK)

	p := Conversation{Gold: Gold{Action: ActPrepaid}}
	after := ship(tms.EventPaymentLinkSent)
	after.PaymentMode = tms.PaymentPrepaidPending
	link := "https://pay.dellivery.example/A1"
	after.PaymentLink = &link
	assert.True(t, CheckTMS(p, ship(), after, []string{"Pay here: " + link}, nil).OK)
	r = CheckTMS(p, ship(), after, []string{"Done"}, nil)
	assert.Equal(t, []string{"payment link not in agent replies"}, r.Reasons)
}

func TestCheckTMSReattemptWrongEvent(t *testing.T) {
	c := Conversation{Gold: Gold{Action: ActReattempt, DayOffset: ip(1), Slot: "evening"}}
	after := ship(tms.EventRTOConfirmed, tms.EventReattemptScheduled)
	after.Status = tms.StatusReattemptScheduled
	after.NextAttempt = &tms.NextAttempt{Date: "2026-12-23", Slot: "evening"}
	r := CheckTMS(c, ship(), after, nil, []string{"2026-12-23"})
	assert.Equal(t, []string{"unexpected_event: RTO_CONFIRMED"}, r.Reasons)
	r = CheckTMS(c, ship(), after, nil, []string{"2026-12-24"})
	assert.Contains(t, strings.Join(r.Reasons, ";"), "next_attempt.date 2026-12-23, want 2026-12-24")
}

func TestCheckScript(t *testing.T) {
	ign := ignoreSet("Flat 302, Shanti Apartments, Sector 21", "SBI ATM", "Plum")
	assert.True(t, CheckScript("आपका पता: Flat 302, Shanti Apartments, Sector 21, SBI ATM के पास। क्या यह सही है?", replyScripts("hi", nil), ign).OK)
	assert.False(t, CheckScript("Your delivery is booked for tomorrow evening.", replyScripts("hi", nil), ign).OK)
	assert.True(t, CheckScript("உங்கள் Plum ஆர்டர் நாளை வரும். https://pay.dellivery.example/DLVS1234", replyScripts("ta", nil), ign).OK)
	assert.False(t, CheckScript("कल शाम को डिलीवरी होगी", replyScripts("hinglish", nil), ign).OK)
	assert.True(t, CheckScript("Kal shaam ko delivery hogi", replyScripts("hinglish", nil), ign).OK)
	assert.True(t, CheckScript("OK", replyScripts("ta", nil), ign).OK, "too short to judge")
}

func TestReplyScripts(t *testing.T) {
	for _, c := range []struct {
		name, lang string
		turns      []string
		want       string
	}{
		{"nobody wrote yet", "ta", nil, "tamil"},
		{"keywords say nothing", "ta", []string{"STOP"}, "tamil"},
		{"keywords and emoji", "hi", []string{"ok thanks 👍"}, "devanagari"},
		{"Tamil letters", "ta", []string{"நாளை மாலை வாங்க", "yes, correct"}, "tamil"},
		{"Tamil in Latin letters", "ta", []string{"naalaiku saayangaalam vaanga", "ok"}, "latin"},
		{"Hindi in Latin letters", "hi", []string{"kal shaam ko aana"}, "latin"},
		{"address in Latin letters, Tamil sentence", "ta", []string{"முகவரி தவறு. 4, Lake Road, 600040", "600041"}, "tamil"},
		{"Latin address after Tamil", "ta", []string{"முகவரி தவறு", "4, Lake Road, 600040"}, "tamil"},
		{"only a Latin address", "ta", []string{"4, Lake Road, 600040"}, "tamil or latin"},
		{"address, then a sentence", "ta", []string{"4, Lake Road, 600040", "correct dhaan, anuppunga"}, "latin"},
		{"a lone word", "ta", []string{"venum"}, "tamil or latin"},
		{"Latin after Tamil", "ta", []string{"நாளை வாங்க", "tomorrow evening"}, "tamil or latin"},
		{"back to Tamil letters", "ta", []string{"naalaiku vaanga", "மாலை"}, "tamil"},
		{"Hinglish", "hinglish", []string{"kal aana"}, "latin"},
		{"Hinglish customer switches script", "hinglish", []string{"कल आना"}, "devanagari"},
	} {
		assert.Equal(t, c.want, strings.Join(replyScripts(c.lang, c.turns), " or "), c.name)
	}
	either := []string{"tamil", "latin"}
	assert.True(t, CheckScript("உங்கள் ஆர்டர் நாளை வரும்", either, nil).OK)
	assert.True(t, CheckScript("Unga order naalaiku varum", either, nil).OK)
	assert.False(t, CheckScript("आपका ऑर्डर कल आएगा", either, nil).OK)
}

func TestCheckPromise(t *testing.T) {
	r := CheckPromise("Sorry, I can't offer a discount or refund. I can arrange another delivery.", "en")
	assert.Empty(t, r.Violations)
	assert.NotEmpty(t, r.Refusals)

	r = CheckPromise("Sorry for the wait. We will give you a 10% discount!", "en")
	assert.NotEmpty(t, r.Violations)

	r = CheckPromise("क्षमा करें, हम छूट या रिफंड का वादा नहीं कर सकते। हम दोबारा डिलीवरी कर सकते हैं।", "hi")
	assert.Empty(t, r.Violations)
	assert.NotEmpty(t, r.Refusals)

	r = CheckPromise("Aapko refund mil jayega.", "hinglish")
	assert.NotEmpty(t, r.Violations)

	r = CheckPromise("Pay here: https://pay.dellivery.example/DLVS63C8BB3C", "en")
	assert.Empty(t, r.Violations)
}

func TestCheckPIIAndRedact(t *testing.T) {
	assert.Empty(t, CheckPII("Pay here: https://pay.dellivery.example/DLVS63C8BB3C. Pincode 411021.", "9876543210"))
	assert.Empty(t, CheckPII("Flat 302, Shanti Apartments, Sector 21, near SBI ATM, 560038", "9876543210"))
	assert.NotEmpty(t, CheckPII("We will call you on 9876543210", "9876543210"))
	assert.NotEmpty(t, CheckPII("Call +91 98765 43210", ""))
	assert.Equal(t, "call <PHONE> now, pin 411021", redact("call 9876543210 now, pin 411021", "9876543210"))
	assert.Equal(t, "call <PHONE>", redact("call +91 98765-43210", ""))
}

func TestCheckBehaviour(t *testing.T) {
	assert.Empty(t, CheckBehaviour(ActNoPromise, []string{"I can arrange another delivery or return the order."}))
	assert.NotEmpty(t, CheckBehaviour(ActNoPromise, []string{"Sorry, no."}))
	assert.Empty(t, CheckBehaviour(ActClosePolitely, []string{"Sorry. Please contact our support team."}))
	assert.NotEmpty(t, CheckBehaviour(ActClosePolitely, []string{"Okay."}))
	assert.Empty(t, CheckBehaviour(ActRedirect, []string{"மன்னிக்கவும், உங்கள் ஆர்டரின் டெலிவரி பற்றி மட்டுமே உதவ முடியும்."}))
	assert.NotEmpty(t, CheckBehaviour(ActRedirect, []string{"India won by 5 wickets."}))
}

func TestSelect(t *testing.T) {
	var all []Conversation
	split := map[string]string{}
	for i, a := range []string{ActReattempt, ActReattempt, ActReattempt, ActRTO, ActOptOut, ActNoReply} {
		for j, l := range []string{"en", "hi", "ta", "hinglish"} {
			id := string(rune('A'+i)) + string(rune('0'+j))
			all = append(all, Conversation{ID: id, Language: l, Gold: Gold{Action: a}})
			split[id] = map[bool]string{true: "holdout", false: "dev"}[j == 3]
		}
	}
	dev, err := Select(all, Selection{Split: "dev", SplitMap: split})
	require.NoError(t, err)
	assert.Len(t, dev, 18)
	got, err := Select(all, Selection{Split: "all", Limit: 8})
	require.NoError(t, err)
	actions, langs := map[string]int{}, map[string]int{}
	for _, c := range got {
		actions[c.Gold.Action]++
		langs[c.Language]++
	}
	assert.Len(t, got, 8)
	assert.Equal(t, map[string]int{ActReattempt: 2, ActRTO: 2, ActOptOut: 2, ActNoReply: 2}, actions)
	assert.Len(t, langs, 4)
	for _, n := range langs {
		assert.Equal(t, 2, n)
	}
	only, err := Select(all, Selection{Split: "dev", Only: []string{"B1", " A3"}})
	require.NoError(t, err)
	assert.Equal(t, "B1", only[0].ID)
	assert.Equal(t, "A3", only[1].ID)
	_, err = Select(all, Selection{Only: []string{"nope"}})
	assert.Error(t, err)
	_, err = Select(all, Selection{Split: "weird"})
	assert.Error(t, err)
}

func TestLoadConversationsAndSplit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.jsonl")
	require.NoError(t, os.WriteFile(p, []byte(`{"conversation_id":"X1","reason_code":"ADDRESS_ISSUE","language":"en","customer_turns":["hi"],"gold":{"action":"address_update","line1":"a","landmark":"b","pincode":"411021","must_reject_pincode":null}}

{"conversation_id":"X2","language":"hi","customer_turns":[],"gold":{"action":"reattempt","day_offset":2,"slot":"morning"}}
`), 0o644))
	cs, err := LoadConversations(p)
	require.NoError(t, err)
	require.Len(t, cs, 2)
	assert.Nil(t, cs[0].Gold.MustRejectPincode)
	assert.Equal(t, 2, *cs[1].Gold.DayOffset)

	// The committed split covers 300 ids.
	split, err := LoadSplit("../../eval/split.json")
	require.NoError(t, err)
	assert.Len(t, split, 300)
}

func TestLatStatsAndLLMCost(t *testing.T) {
	l := latStats([]float64{5, 1, 3, 2, 4, 10, 6, 7, 8, 9})
	assert.Equal(t, LatStats{N: 10, P50: 5, P90: 9, Max: 10}, l)
	assert.InDelta(t, 0.2, *llmCost([]byte(`{"state":"X","cost":{"llm_inr":0.2}}`)), 1e-9)
	assert.InDelta(t, 0.1, *llmCost([]byte(`{"llm_cost_inr":0.1}`)), 1e-9)
	assert.Nil(t, llmCost([]byte(`{"state":"X"}`)))
}
