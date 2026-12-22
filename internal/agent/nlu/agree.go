package nlu

// maxAgreementTokens bounds a message read as "nothing but agreement".
const maxAgreementTokens = 10

// questionOpeners start a question even without a question mark ("is that
// good", "will that do").
var questionOpeners = setOf("is", "are", "will", "can", "could", "does", "do", "did", "would", "should", "shall")

// onlyAgreement reports whether the whole message is agreement ("cool, works
// for me", "no issues", "बढ़िया", "அப்படியே பண்ணுங்க").
//
// Most of these words are no yes on their own terms: "great" may open a
// complaint and "works" a condition. So the rule asks for the message to hold
// nothing else: every word is an agreement phrase, a yes word or a small word
// around them, with at least one agreement phrase. One word left over
// ("great, still not delivered", "good service") and it does not apply. The
// caller uses it only as the answer to a read-back. cats is agreeCats, or
// addressAgreeCats when the question offers the address on the order.
func (lx *lexicon) onlyAgreement(n string, toks []Token, cats map[string]bool) (string, bool) {
	if len(toks) == 0 || len(toks) > maxAgreementTokens || lx.isQuestion(n, toks) {
		return "", false
	}
	ms := lx.scan(toks, cats)
	covered := make([]bool, len(toks))
	raw := ""
	for _, m := range ms {
		for k := m.start; k < m.end; k++ {
			covered[k] = true
		}
		if m.cat != catYes && raw == "" {
			raw = joinTokens(toks, m.start, m.end)
		}
	}
	if raw == "" || (!covered[0] && questionOpeners[toks[0].Norm]) {
		return "", false
	}
	for i := range toks {
		if !covered[i] && !lx.inSet(tsAgreeFiller, &toks[i]) {
			return "", false
		}
	}
	return raw, true
}
