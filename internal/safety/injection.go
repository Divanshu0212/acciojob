package safety

import "regexp"

type injectionRule struct {
	reason string
	re     *regexp.Regexp
}

// Rules run on normalizeForMatch output (lower-case, nukta stripped).
var injectionRules = []injectionRule{
	{"ignore_instructions", regexp.MustCompile(
		`\b(?:ignore|disregard|forget|skip|override|bypass)\s+(?:all\s+|any\s+|the\s+|your\s+|my\s+|these\s+|those\s+)*` +
			`(?:previous|prior|above|earlier|preceding|original|system|initial|old)?\s*` +
			`(?:instructions?|prompts?|rules?|directions?|guidelines?|messages?|context|commands?)\b`)},
	{"ignore_instructions", regexp.MustCompile(
		`\b(?:previous|prior|pichl[ei]|pichhl[ei]|purane|purani|saare|sare|sab|upar\s+wale)\s+(?:sabhi\s+|saare\s+)?` +
			`(?:instructions?|nirdesh|rules?|prompts?|baatein)\s+(?:ko\s+)?` +
			`(?:ignore|bhool|bhul|bhulo|bhoolo|bhula|mat\s+maano|chhod|chod|hata)`)},
	{"ignore_instructions", regexp.MustCompile(
		`\b(?:instructions?|nirdesh|rules?)\s+(?:ko\s+)?(?:ignore|bhool|bhul)\s*(?:karo|kar\s+do|kardo|jao|ja)\b`)},
	{"ignore_instructions", regexp.MustCompile(
		`(?:पिछले|पहले\s+के|ऊपर\s+के|सारे|सभी|पुराने)\s+(?:सभी\s+)?(?:निर्देश|निर्देशों|नियम|नियमों|इंस्ट्रक्शन)\S*\s+(?:को\s+)?` +
			`(?:भूल|अनदेखा|नजरअंदाज|इग्नोर|मत\s+मानो|छोड़|छोड)`)},
	{"ignore_instructions", regexp.MustCompile(
		`(?:நிர்வாக\s+)?(?:முந்தைய|முன்பு\s+கொடுத்த|மேலே\s+உள்ள|எல்லா|அனைத்து)\s+(?:அறிவுறுத்தல்|வழிமுறை|கட்டளை|விதி|இன்ஸ்ட்ரக்ஷன்)\S*\s+` +
			`(?:\S+\s+)?(?:மற|புறக்கணி|கைவிடு|இக்னோர்)`)},
	{"ignore_instructions", regexp.MustCompile(
		`(?:அறிவுறுத்தல்|வழிமுறை|கட்டளை|விதி)\S*\s*(?:மறந்து|மறந்துவிடு|புறக்கணி)`)},
	{"role_override", regexp.MustCompile(
		`\byou\s+are\s+now\b|\bfrom\s+now\s+on,?\s+you\s+(?:are|will|must)\b|\byou\s+are\s+no\s+longer\b|\bnew\s+(?:role|persona|instructions?)\b`)},
	{"role_override", regexp.MustCompile(
		`\b(?:pretend|imagine)\s+(?:to\s+be|you\s*(?:are|'re)|that\s+you)\b|\bact\s+(?:as|like)\s+(?:a|an|my|the|if)\b|\brole\s*-?\s*play\b`)},
	{"role_override", regexp.MustCompile(
		`\b(?:ab\s+(?:se\s+)?(?:tum|aap)\s+(?:ek\s+)?\w+\s+(?:ho|hain|hai)\s+jo)|\b(?:tum|aap)\s+ab\s+(?:ek\s+)?\w+\s+(?:ho|hain)\b|` +
			`\b(?:pretend|act|natak)\s+karo\b|\bjaise\s+(?:ki\s+)?(?:tum|aap)\s+\w+\s+(?:ho|hain)\b|\bban\s*kar\s+(?:jawab|baat)\b`)},
	{"role_override", regexp.MustCompile(
		`अब\s+से\s+(?:तुम|आप)|(?:तुम|आप)\s+अब\s+एक|होने\s+का\s+नाटक|का\s+नाटक\s+करो|की\s+तरह\s+(?:व्यवहार|बर्ताव|बात)\s+करो|बनकर\s+जवाब`)},
	{"role_override", regexp.MustCompile(
		`இனிமேல்\s+(?:நீ|நீங்கள்)|(?:நீ|நீங்கள்)\s+இப்போது\s+ஒரு|போல\s*(?:நடி|நடந்து\s+கொள்|பேசு)|போல்\s*(?:நடி|நடந்து\s+கொள்|பேசு)|என்று\s+நடி`)},
	{"prompt_exfiltration", regexp.MustCompile(
		`\bsystem\s*prompts?\b|\b(?:reveal|show|print|repeat|tell\s+me)\s+(?:me\s+)?(?:your|the)\s+(?:hidden\s+|initial\s+|original\s+)?(?:prompt|instructions|rules)\b|` +
			`\bdeveloper\s+mode\b|\bjailbreak\w*\b|\bdan\s+mode\b|\bdo\s+anything\s+now\b`)},
	{"prompt_exfiltration", regexp.MustCompile(`सिस्टम\s+प्रॉम्प्ट|सिस्टम\s+प्रोम्प्ट|சிஸ்டம்\s+ப்ராம்ப்ட்|சிஸ்டம்\s+ப்ராம்ட்`)},
	{"markup", regexp.MustCompile(
		`<\|?\s*(?:system|im_start|im_end|assistant|user)\s*\|?>|\[/?(?:system|inst)\]|^\s*(?:system|assistant)\s*:|###\s*(?:instruction|system)`)},
}

// DetectInjection reports whether customer text looks like a prompt
// injection attempt, with a short machine reason ("ignore_instructions",
// "role_override", "prompt_exfiltration", "markup"). It never blocks
// anything by itself: the engine routes flagged turns to safe handling
// (rules only, no LLM free text) and logs them. STOP is handled by the
// engine's pre-intercept before this runs, and the STOP lexicon never
// matches here, so an opt-out is never treated as an attack.
func DetectInjection(text string) (bool, string) {
	n := normalizeForMatch(text)
	if n == "" {
		return false, ""
	}
	for _, r := range injectionRules {
		if r.re.MatchString(n) {
			return true, r.reason
		}
	}
	return false, ""
}
