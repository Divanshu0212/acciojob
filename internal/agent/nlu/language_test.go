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
		{"முகவரி தவறு. Flat 9, Lake Road, Green Park Extension, SBI ATM அருகில்", LangTamil, ScriptMixed},
		{"B-17, Green Park Extension, Hanuman temple அருகில்", LangTamil, ScriptMixed},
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
