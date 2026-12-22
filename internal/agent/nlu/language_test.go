package nlu

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDetect(t *testing.T) {
	cases := []struct {
		text   string
		code   LangCode
		script Script
	}{
		{"Please deliver it tomorrow evening", LangEnglish, ScriptLatin},
		{"Sorry, it is 400021", LangEnglish, ScriptLatin},
		{"I never asked for this parcel", LangEnglish, ScriptLatin},
		{"kal shaam ko aa jana bhaiya", LangHinglish, ScriptLatin},
		{"Sorry, 411021 hai", LangHinglish, ScriptLatin},
		{"Address galat hai, flat 9 hai", LangHinglish, ScriptLatin},
		{"stop bhejna band karo", LangHinglish, ScriptLatin},
		{"Ek accha phone batao", LangHinglish, ScriptLatin},
		{"कल शाम को भेज दीजिए", LangHindi, ScriptDevanagari},
		{"पता गलत है। Flat 9, Lake Road, SBI ATM के पास, पिनकोड 800012", LangHindi, ScriptMixed},
		{"நாளை மாலை வாருங்கள்", LangTamil, ScriptTamil},
		{"முகவரி தவறு. Flat 9, Lake Road, Lake Garden Extension, SBI ATM அருகில்", LangTamil, ScriptMixed},
		{"C-24, Lake Garden Extension, Hanuman temple அருகில்", LangTamil, ScriptMixed},
		{"naalai kaalaila vaanga", LangTanglish, ScriptLatin},
		{"enakku vendam", LangTanglish, ScriptLatin},
		{"STOP", LangUnknown, ScriptLatin},
		{"ok", LangUnknown, ScriptLatin},
		{"Yes, correct", LangUnknown, ScriptLatin},
		{"411021", LangUnknown, ScriptNone},
		{"👍", LangUnknown, ScriptNone},
		{"", LangUnknown, ScriptNone},
	}
	for _, c := range cases {
		t.Run(c.text, func(t *testing.T) {
			got := Detect(c.text)
			assert.Equal(t, c.code, got.Code)
			assert.Equal(t, c.script, got.Script)
			if c.code != LangUnknown {
				assert.Greater(t, got.Confidence, 0.0)
			}
		})
	}
}

// Hinglish and Tanglish share the Latin script, many English loanwords and
// some words. A wrong guess answers a Tamil speaker in Hindi (or the other
// way round), so when in doubt Detect must say "unknown", never the other.
func TestTanglishAndHinglishAreNeverSwapped(t *testing.T) {
	tanglish := []string{
		"naalaiku saayangaalam kondu vaanga",
		"innaiku mudiyathu, thursday kaalaila varalaam",
		"eppo varum en order",
		"yaar vandhaanga nethu, phone um varala",          // "yaar": who / Hindi buddy
		"na office la iruken, veetla kudunga",             // "na": I / Hindi tag
		"sari anna, evening anuppunga",                    // "sari": ok / Hindi all
		"cancel panna mudiyuma",                           // "panna": to do / a Hindi name
		"nalla irukku, aana delivery late",                // "nalla": good / Hindi drain
		"please deliver tomorrow evening, veetla iruppen", // mostly loanwords
		"online la katturen, link anupunga",
		"adhu en order illa, return eduthukonga",
	}
	hinglish := []string{
		"kal shaam ko le aana",
		"aaj nahi ho payega, guruvar subah aa jao",
		"mera order kab aayega",
		"kaun aaya tha kal yaar, phone bhi nahi aaya",
		"main office mein hoon na, ghar pe de do",
		"nala ke paas wali gali, makan 4",
		"panna lal ke ghar ke saamne",
		"anna nagar mein rehta hoon, kal aana",
		"amma ko de dena, main bahar hoon",
		"sari cheezein sahi hai",
		"paani ki tanki ke peeche wala makan",
		"please deliver tomorrow evening, ghar pe rahunga main",
		"online pay karunga, link bhejo",
		"ye mera order nahi hai, wapas le jao",
	}
	for _, s := range tanglish {
		assert.Equal(t, LangTanglish, Detect(s).Code, s)
	}
	for _, s := range hinglish {
		assert.Equal(t, LangHinglish, Detect(s).Code, s)
	}
	// as much of one as of the other: no guess
	for _, s := range []string{"nahi illa", "naan wali dukan", "dhaan mandi ke peeche", "bada nalla ke samne"} {
		assert.Equal(t, LangUnknown, Detect(s).Code, s)
	}
}

// Names, streets and English words that look like Tamil do not turn an
// English message into Tanglish or Hinglish.
func TestEnglishWithTamilNamesStaysEnglish(t *testing.T) {
	for _, s := range []string{
		"I want it later than Friday",
		"No later than Thursday please",
		"Better than last time, thanks",
		"12, Anna Nagar 2nd Avenue, near SBI ATM, 600040",
		"Flat 4, Thambi Chetty Street, Chennai 600001",
		"Door 8, Appa Rao Road, opposite Amma Unavagam, 600017",
		"House 4, Panna Lal Street, 110006",
		"3, Nalla Thanni Street, 600013",
		"5 Kaila Devi Road, near the temple",
		"My name is Anna, please deliver tomorrow",
		"Give it to Akka at home, I am out",
		"Bad service",
		"Hi, do come tomorrow",
	} {
		got := Detect(s).Code
		assert.NotEqual(t, LangTanglish, got, s)
		assert.NotEqual(t, LangHinglish, got, s)
	}
}

func TestLoanwordsAreWeakEvidenceOfEnglish(t *testing.T) {
	for _, s := range []string{"tomorrow evening", "Wednesday, 23 Dec evening", "online payment", "cancel order", "ok thanks",
		"Flat 4, 2nd Street, near SBI ATM, 600040"} {
		got := Detect(s)
		assert.Equal(t, LangEnglish, got.Code, s)
		assert.InDelta(t, LoanwordsOnly, got.Confidence, 1e-9, s)
	}
	for _, s := range []string{"Please come tomorrow evening", "I will pay online", "my address is Flat 4, 2nd Street", "Can you deliver on Friday?"} {
		got := Detect(s)
		assert.Equal(t, LangEnglish, got.Code, s)
		assert.Greater(t, got.Confidence, LoanwordsOnly, s)
	}
}

// Our STOP line begins with "Messages vendaam": a customer who repeats it
// asks for silence, not for a return of the order.
func TestTanglishNoMessagesIsAnOptOut(t *testing.T) {
	for _, s := range []string{"messages vendaam", "Message vendam.", "inime message venaam pls", "sms vendaam", "STOP pannunga"} {
		r := Parse(s, Context{Expected: ExpectWantOrReturn, ReasonCode: ReasonRefused})
		assert.Equal(t, IntentStop, r.Top(), "%q: %v", s, r.Reasons)
		assert.True(t, r.Flags.Stop, s)
	}
	for _, s := range []string{"order vendaam", "vendaam", "enakku indha order vendaam"} {
		r := Parse(s, Context{Expected: ExpectWantOrReturn, ReasonCode: ReasonRefused})
		assert.Equal(t, IntentRefuseDontWant, r.Top(), "%q: %v", s, r.Reasons)
		assert.False(t, r.Flags.Stop, s)
	}
}

// A Tanglish marker must not be a common Hindi or English word: one such
// word would answer the customer in Tamil. Family names and particles may
// carry a weak weight, which never decides alone.
func TestTanglishMarkersAreNotHindiOrEnglishWords(t *testing.T) {
	for _, w := range []string{
		"main", "mera", "kya", "kaun", "kab", "hai", "karo", "karna", "aana", "aao", "jana", "jao", "dunga", "lunga", "bhejo",
		"nahi", "aaj", "kal", "parso", "subah", "shaam", "dopahar", "ghar", "gali", "nala", "naala", "paani", "pani", "tanki", "dukan",
		"mandir", "panna", "paana", "sola", "malai", "dhaan", "aapa", "amma", "appa", "anna", "akka", "sari", "yaar", "accha",
		"chahiye", "paisa", "wapas", "galat", "sahi", "theek", "shukriya", "samajh",
		"than", "then", "them", "bad", "bar", "any", "can", "pin", "van", "seven", "even", "ring", "along", "among",
	} {
		assert.NotEqual(t, LangTanglish, Detect(w).Code, w)
	}
}
