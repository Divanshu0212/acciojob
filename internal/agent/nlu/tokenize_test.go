package nlu

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func norms(toks []Token) []string {
	out := make([]string, 0, len(toks))
	for _, t := range toks {
		out = append(out, t.Norm)
	}
	return out
}

func TestNormalize(t *testing.T) {
	assert.Equal(t, "411021", Normalize("४११०२१"), "Devanagari digits")
	assert.Equal(t, "641012", Normalize("௬௪௧௦௧௨"), "Tamil digits")
	assert.Equal(t, "don't", Normalize("don’t"), "curly apostrophe")
	assert.Equal(t, "ab", Normalize("a\u200bb"), "zero-width space removed")
	assert.Equal(t, "a b", Normalize("a b"), "nbsp → space")
	// NFC: decomposed हाँ (ह + ा + ँ) is already NFC; Tamil split vowel ொ composes
	assert.Equal(t, "ொ", Normalize("ொ"), "Tamil o-sign composes under NFC")
	assert.Equal(t, "�", Normalize("\xff"), "invalid UTF-8 replaced")
}

func TestTokenizeIndicMarksStayInWords(t *testing.T) {
	// Tamil vowel signs and pulli are combining marks: "சரி" and "நாளை" must stay whole.
	toks := Tokenize(Normalize("ஆம், சரி. நாளை மறுநாள்"))
	assert.Equal(t, []string{"ஆம்", "சரி", "நாளை", "மறுநாள்"}, norms(toks))
	assert.Equal(t, ScriptTamil, toks[0].Script)
	assert.Equal(t, 0, toks[1].Sent)
	assert.Equal(t, 1, toks[2].Sent, "'. ' ends a sentence")
	assert.Equal(t, 1, toks[1].Clause, "',' starts a clause")

	toks = Tokenize(Normalize("हाँ चाहिए, परसों शाम में आ जाइए।"))
	assert.Equal(t, []string{"हां", "चाहिए", "परसों", "शाम", "में", "आ", "जाइए"}, norms(toks), "chandrabindu folded to anusvara")
	assert.Equal(t, ScriptDevanagari, toks[0].Script)
}

func TestTokenizeFolding(t *testing.T) {
	toks := Tokenize(Normalize("माफ़ कीजिए, फ़ोन ऑर्डर"))
	assert.Equal(t, []string{"माफ", "कीजिए", "फोन", "ओर्डर"}, norms(toks), "nukta dropped, candra O folded")

	toks = Tokenize(Normalize("I DON'T want it, Haaan"))
	assert.Equal(t, []string{"i", "dont", "want", "it", "haaan"}, norms(toks))
	assert.Equal(t, "DON'T", toks[1].Text, "original text kept")
	assert.Equal(t, "han", toks[4].Sq)
}

func TestTokenizeNumbersAndOffsets(t *testing.T) {
	s := Normalize("B-17, pin ५६००३८")
	toks := Tokenize(s)
	require.Len(t, toks, 4)
	assert.Equal(t, []string{"b", "17", "pin", "560038"}, norms(toks))
	assert.True(t, toks[1].Number)
	assert.True(t, toks[3].Number)
	assert.Equal(t, ScriptNone, toks[3].Script)
	for _, tk := range toks {
		assert.Equal(t, tk.Text, s[tk.Start:tk.End])
	}
}

func TestSentenceDotRules(t *testing.T) {
	toks := Tokenize(Normalize("House no. 5 opp. temple. kal aana"))
	sents := map[string]int{}
	for _, tk := range toks {
		sents[tk.Norm] = tk.Sent
	}
	assert.Equal(t, sents["house"], sents["temple"], "'no.' and 'opp.' do not end a sentence")
	assert.NotEqual(t, sents["temple"], sents["kal"])
	toks = Tokenize(Normalize("4.5 rating"))
	assert.Equal(t, 0, toks[len(toks)-1].Sent)
}

func TestTokenizeEmptyAndSymbols(t *testing.T) {
	assert.Empty(t, Tokenize(""))
	assert.Empty(t, Tokenize(Normalize("👍 🙏 ?!")))
}
