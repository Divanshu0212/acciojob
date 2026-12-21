package nlu

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLexiconLoads(t *testing.T) {
	lx, err := loadLexicon(lexiconFS)
	require.NoError(t, err)
	assert.Greater(t, lx.phrases, 500)
	for _, code := range []LangCode{LangEnglish, LangHinglish, LangTanglish} {
		assert.NotEmpty(t, lx.markers[code], code)
	}
	// YAML 1.1 booleans must stay strings
	_, toks := Analyze("no")
	ms := lx.scan(toks, setOf(catNo))
	require.Len(t, ms, 1)
	assert.Equal(t, catNo, ms[0].cat)
}

func TestCompilePhrase(t *testing.T) {
	p, err := compilePhrase("order * nahi kiya")
	require.NoError(t, err)
	require.Len(t, p, 4)
	assert.True(t, p[1].gap)

	p, err = compilePhrase("ஆன்லைன*")
	require.NoError(t, err)
	assert.True(t, p[0].prefix)

	for _, bad := range []string{"", "* foo", "foo *", "%"} {
		_, err := compilePhrase(bad)
		assert.Error(t, err, bad)
	}
}

func TestScanLongestAndGap(t *testing.T) {
	_, toks := Analyze("maine yeh order kabhi nahi kiya")
	ms := defaultLexicon.scan(toks, setOf(catNotOrdered))
	require.Len(t, ms, 1)

	_, toks = Analyze("nahi chahiye")
	ms = defaultLexicon.scan(toks, intentPassCats)
	require.NotEmpty(t, ms)
	assert.Equal(t, catDontWant, ms[0].cat, "longest phrase wins over 'nahi' and 'chahiye'")
	assert.Equal(t, 2, ms[0].end)

	// prefix matching for Tamil inflection
	_, toks = Analyze("ஆன்லைனில் செலுத்தலாமா")
	ms = defaultLexicon.scan(toks, setOf(catPayOnline))
	require.NotEmpty(t, ms)
}
