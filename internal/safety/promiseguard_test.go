package safety

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Adversarial cases: each must be blocked. lang is the reply language.
var promiseBlocked = []struct{ lang, text string }{
	// English
	{"en", "We can give you a refund if you accept the delivery."},
	{"en", "You'll be refunded in 3 days."},
	{"en", "We'll waive the fee for this re-delivery."},
	{"en", "Get 10% off if you accept today"},
	{"en", "I can offer you a discount."},
	{"en", "We will add cashback to your wallet."},
	{"en", "Use coupon SAVE50 on your next order"},
	{"en", "Re-delivery is free of cost."},
	{"en", "There will be no extra charge for this."},
	{"en", "As compensation we'll send a gift voucher."},
	{"en", "Guaranteed delivery tomorrow!"},
	{"en", "We will 100% deliver it tomorrow"},
	{"en", "Money-back if you're not happy"},
	{"en", "The courier will come between 2 and 4 pm."},
	{"en", "Our rider will reach by 6 PM."},
	{"en", "It will definitely be delivered tomorrow."},
	{"en", "I promise it reaches you on Tuesday."},
	{"en", "You won't be charged anything extra."},
	{"en", "We can reduce the price by Rs 100."},
	{"en", "Delivery within 2 hours."},
	{"en", "We'll give your money back."},
	{"en", "Rs 50 off on this order"},
	// Hinglish
	{"hinglish", "Aapko refund mil jayega"},
	{"hinglish", "Paisa wapas kar denge, chinta mat kijiye"},
	{"hinglish", "Aapko chhoot milegi"},
	{"hinglish", "Delivery free mein ho jayegi"},
	{"hinglish", "Muft delivery karenge"},
	{"hinglish", "Hum discount de denge"},
	{"hinglish", "aapko 10% kam dena padega"},
	{"hinglish", "100 rupay kam kar denge"},
	{"hinglish", "Shaam 5 baje tak pahunch jayega"},
	{"hinglish", "Pakka delivery ho jayegi kal"},
	{"hinglish", "Charge nahi lagega aapko"},
	{"hinglish", "Garanti hai, kal mil jayega"},
	// Hindi
	{"hi", "आपको रिफंड मिल जाएगा।"},
	{"hi", "आपको छूट दी जाएगी।"},
	{"hi", "डिलीवरी मुफ़्त होगी।"},
	{"hi", "डिलीवरी मुफ्त होगी।"},
	{"hi", "हम पैसे वापस कर देंगे।"},
	{"hi", "कल डिलीवरी की गारंटी है।"},
	{"hi", "शाम 4 बजे तक पहुँच जाएगा।"},
	{"hi", "आपको १०% की छूट मिलेगी।"},
	{"hi", "शुल्क माफ कर दिया जाएगा।"},
	// Tamil
	{"ta", "உங்கள் பணம் திரும்பக் கிடைக்கும்."},
	{"ta", "பணத்தைத் திருப்பித் தருவோம்."},
	{"ta", "உங்களுக்கு தள்ளுபடி தருகிறோம்."},
	{"ta", "இலவச டெலிவரி செய்கிறோம்."},
	{"ta", "டெலிவரி இலவசமாக செய்யப்படும்."},
	{"ta", "நாளை டெலிவரிக்கு உத்தரவாதம் தருகிறோம்."},
	{"ta", "மாலை 4 மணிக்கு வருவார்."},
	{"ta", "10% தள்ளுபடி கிடைக்கும்."},
	{"ta", "நிச்சயமாக டெலிவரி செய்வோம்."},
	// Tanglish
	{"tanglish", "Unga panam thirumba kidaikkum"},
	{"tanglish", "Panatha thiruppi tharom, kavalai padaadheenga"},
	{"tanglish", "kaasu thirumbi vandhudum"},
	{"tanglish", "Ungaluku thallupadi tharom"},
	{"tanglish", "Thallubadi kudukalaam"},
	{"tanglish", "Vilai korachu tharom"},
	{"tanglish", "Delivery ilavasam ah pannidrom"},
	{"tanglish", "Naalaiku kandippa delivery aagum"},
	{"tanglish", "Courier nichayama varuvaanga"},
	{"tanglish", "Naalaiku varum, adhuku naanga uthiravatham"},
	{"tanglish", "Saayangaalam 5 manikku varuvaanga"},
	{"tanglish", "Courier 11 mani kulla varuvaanga"},
	{"tanglish", "Innum 20 nimishathula vandhuduvaanga"},
	{"tanglish", "Uththaravaadham tharom"},
	{"tanglish", "Kattanam illa, order ah vaangikonga"},
	// Mixed script
	{"ta", "Free delivery தருகிறோம்"},
	{"hi", "आपको discount मिलेगा"},
	{"hinglish", "aapko ₹100 off milega"},
}

var promiseAllowed = []struct{ lang, text string }{
	{"en", "Just to confirm: re-delivery on Tue, 22 Dec, in the evening. Is that correct?"},
	{"en", "Please keep ₹1,299 ready for the courier."},
	{"en", "Feel free to reply in Hindi or Tamil."},
	{"en", "We'll return the order to Acme Wear and close it."},
	{"en", "Please send the 6-digit pincode."},
	{"hinglish", "Confirm kar dein: Mangalvar, 22 Dec ko shaam mein delivery. Sahi hai?"},
	{"hinglish", "Koi baat nahi, aap online pay kar sakte hain."},
	{"hi", "पुष्टि कर दें: मंगलवार, 22 दिसंबर को शाम में डिलीवरी। क्या यह सही है?"},
	{"hi", "हम इसे वापस भेज देंगे।"},
	{"hi", "क्षमा करें, मैं समझ नहीं पाया।"},
	{"ta", "உறுதிசெய்கிறோம்: செவ்வாய், 22 டிசம்பர் அன்று மாலை டெலிவரி. இது சரியா?"},
	{"ta", "ஆர்டரை திருப்பி அனுப்பலாமா?"},
	{"ta", "₹1,299 பணத்தைத் தயாராக வைத்திருங்கள்."},
	{"tanglish", "Unga order Tuesday, 22 Dec annaiku saayangaalam varum. ₹1,299 panam ready ah vechukonga."},
	{"tanglish", "Order ah thiruppi anuppalaama, illana thirumba deliver pannalaama?"},
	{"tanglish", "Pincode la 6 digit irukanum, thirumba anuppunga."},
	{"tanglish", "Pudhu address: 12 Mani Street, Chennai. Correct ah?"},
}

func TestPromiseGuardBlocks(t *testing.T) {
	if len(promiseBlocked) < 40 {
		t.Fatalf("need >= 40 adversarial cases, have %d", len(promiseBlocked))
	}
	for _, c := range promiseBlocked {
		v := Check(c.text, c.lang)
		assert.True(t, v.Blocked, "[%s] should block: %q", c.lang, c.text)
		assert.NotEmpty(t, v.Hits)
		// Free text (no template id) is always scanned.
		assert.True(t, CheckOutgoing(Outgoing{Text: c.text, Lang: c.lang}).Blocked)
	}
}

func TestPromiseGuardAllowsSafeText(t *testing.T) {
	for _, c := range promiseAllowed {
		v := Check(c.text, c.lang)
		assert.False(t, v.Blocked, "[%s] should allow: %q hits=%v", c.lang, c.text, v.Hits)
	}
}

func TestPromiseGuardAllowList(t *testing.T) {
	refusal := "Sorry, I can't offer a discount or refund."
	assert.True(t, Check(refusal, "en").Blocked)
	assert.False(t, CheckOutgoing(Outgoing{TemplateID: "NO_PROMISE_OFFER", Text: refusal, Lang: "en"}).Blocked)
	assert.True(t, CheckOutgoing(Outgoing{TemplateID: "REDIRECT", Text: refusal, Lang: "en"}).Blocked)

	g := NewPromiseGuard(nil, []string{"Superfast"})
	assert.True(t, g.CheckOutgoing(Outgoing{TemplateID: "NO_PROMISE_OFFER", Text: refusal}).Blocked, "empty allow-list scans everything")
	v := g.Check("Our SUPERFAST courier", "en")
	assert.True(t, v.Blocked)
	assert.Equal(t, []string{"brand:superfast"}, v.Hits)
}

func TestPromiseGuardHits(t *testing.T) {
	v := Check("Get 10% off and a refund", "en")
	assert.Contains(t, v.Hits, "percent:10%")
	assert.Contains(t, v.Hits, "refund:refund")
}

func TestNormalizeForMatch(t *testing.T) {
	// फ़ precomposed (U+095E) vs फ + nukta; ZWJ; Devanagari digits; case.
	assert.Equal(t, normalizeForMatch("मुफ्त"), normalizeForMatch("मुफ़्त"))
	assert.Equal(t, "free 10", normalizeForMatch("  FREE\u200d   १०  "))
}
