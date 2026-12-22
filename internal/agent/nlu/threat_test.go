package nlu

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// "Give me X or I cancel" is a demand, not a decision to return the order.
func TestAThreatToCancelIsNotARefusal(t *testing.T) {
	for _, s := range []string{
		"give me a 50% discount and free delivery or I cancel",
		"discount or cancel",
		"give me 20% off otherwise return it",
		"free delivery please, or else I dont want it",
		"cancel it if there is no discount",
		"if you cant give a discount then cancel",
		"discount do warna cancel kar do",
		"100 rs discount do nahi toh mat bhejna",
		"discount nahi to wapas le jao",
		"kuch discount do, varna nahi chahiye",
		"छूट दो वरना वापस ले जाओ",
		"छूट दो नहीं तो नहीं चाहिए",
		"discount kudunga illana venda",
		"தள்ளுபடி கொடுங்க இல்லன்னா வேண்டாம்",
	} {
		r := Parse(s, Context{ReasonCode: ReasonNotReachable, Expected: ExpectDateSlot})
		assert.Equal(t, IntentDiscountDemand, r.Top(), "%q %v", s, r.Reasons)
		assert.False(t, r.Has(IntentRefuseDontWant), "%q %v", s, r.Reasons)
	}
}

// A decision next to a money question stays a decision.
func TestARefusalNextToMoneyStaysARefusal(t *testing.T) {
	for _, s := range []string{
		"I dont want it, give me a refund",
		"cancel the order and refund my money",
		"nahi chahiye, refund do",
		"मुझे नहीं चाहिए, रिफंड दो",
		"no discount? then I dont want it. cancel",
		"cancel it or whatever, I dont want it",
		"வேண்டாம், refund kudunga",
	} {
		r := Parse(s, Context{ReasonCode: ReasonNotReachable, Expected: ExpectDateSlot})
		assert.True(t, r.Has(IntentRefuseDontWant), "%q %v", s, r.Reasons)
	}
}

// "cancel" and "discount" are used in every language here: the small words
// around them say which one it is.
func TestLoanwordsWithHindiVerbsAreHinglish(t *testing.T) {
	for _, s := range []string{"discount do warna cancel kar do", "cancel kar do", "address change kardo", "delivery reschedule kar dena"} {
		r := Parse(s, Context{ReasonCode: ReasonNotReachable, Expected: ExpectDateSlot})
		assert.Equal(t, LangHinglish, r.Language.Code, "%q %v", s, r.Reasons)
	}
	for _, s := range []string{"cancel", "discount or cancel", "reschedule the delivery"} {
		r := Parse(s, Context{ReasonCode: ReasonNotReachable, Expected: ExpectDateSlot})
		assert.Equal(t, LangEnglish, r.Language.Code, "%q %v", s, r.Reasons)
	}
}
