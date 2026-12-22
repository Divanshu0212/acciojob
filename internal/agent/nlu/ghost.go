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
