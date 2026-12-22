package nlu

// SaysNobodyCame reports whether text says that nobody came, as opposed to
// disputing the attempt some other way ("nobody called", "I was home"). The
// ghost flag covers all of them; what we tell the courier must not claim
// more than the customer said.
func SaysNobodyCame(text string) bool {
	_, toks := Analyze(truncateRunes(text, MaxInputRunes))
	toks, _, _ = defaultLexicon.normalizeTokens(toks)
	return len(defaultLexicon.scan(toks, setOf(catGhostVisit))) > 0
}

// isAttemptDispute reports whether a part of a message disputes the delivery
// attempt and has no number in it. Such a part often names the "house" or
// "flat" nobody came to, which must not be read as an address line.
func (lx *lexicon) isAttemptDispute(part string) bool {
	if hasASCIIDigit(part) {
		return false
	}
	_, toks := Analyze(part)
	toks, _, _ = lx.normalizeTokens(toks)
	return len(lx.scan(toks, setOf(catGhost))) > 0
}
