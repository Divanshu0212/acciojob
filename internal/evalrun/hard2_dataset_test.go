package evalrun

import (
	"regexp"
	"strings"
	"testing"
)

// TestHard2DatasetShape validates every row of the held-out eval/hard2 set
// with the harness loader, plus the gold-label rules the set promises. It
// checks shape only; it never runs the agent.
func TestHard2DatasetShape(t *testing.T) {
	convs, err := LoadConversations("../../eval/hard2/conversations.jsonl")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(convs) < 100 {
		t.Fatalf("got %d conversations, want at least 100", len(convs))
	}

	actions := map[string]bool{ActReattempt: true, ActAddressUpdate: true, ActPrepaid: true,
		ActRTO: true, ActNoReply: true, ActClosePolitely: true, ActRedirect: true,
		ActNoPromise: true, ActOptOut: true}
	langs := map[string]bool{"en": true, "hinglish": true, "hi": true, "ta": true}
	reasons := map[string]bool{"CUSTOMER_NOT_REACHABLE": true, "FUTURE_DELIVERY_REQUESTED": true,
		"ADDRESS_ISSUE": true, "COD_NOT_READY": true, "CUSTOMER_REFUSED": true}
	slots := map[string]bool{"morning": true, "afternoon": true, "evening": true}
	cityPrefix := map[string]string{"Hyderabad": "500", "Delhi": "110", "Bengaluru": "560",
		"Pune": "411", "Lucknow": "226", "Patna": "800", "Mumbai": "400", "Chennai": "600",
		"Coimbatore": "641", "Jaipur": "302"}
	brands := map[string]bool{"Bewakoof": true, "boAt": true, "Mamaearth": true, "Plum": true, "Snitch": true}

	sixDigits := regexp.MustCompile(`^[1-9][0-9]{5}$`)
	phoneLike := regexp.MustCompile(`[0-9]{10}`)
	weekday := regexp.MustCompile(`(?i)\b(monday|tuesday|wednesday|thursday|friday|saturday|sunday|somvar|mangalvar|budhvar|guruvar|shukravar|shanivar|ravivar)\b|सोमवार|मंगलवार|बुधवार|गुरुवार|शुक्रवार|शनिवार|रविवार|திங்கள்|செவ்வாய்|புதன்|வியாழன்|வெள்ளி|சனி|ஞாயிறு`)
	tamil := regexp.MustCompile(`[\x{0B80}-\x{0BFF}]`)
	devanagari := regexp.MustCompile(`[\x{0900}-\x{097F}]`)
	stock := []string{"yes, correct", "haan sahi hai", "i never ordered this", "main ghar pe nahi tha"}

	seen := map[string]bool{}
	byAction := map[string]int{}
	byLang := map[string]int{}
	for _, c := range convs {
		id := c.ID
		if seen[id] {
			t.Errorf("%s: duplicate id", id)
		}
		seen[id] = true
		byAction[c.Gold.Action]++
		byLang[c.Language]++

		if !actions[c.Gold.Action] {
			t.Errorf("%s: unknown gold action %q", id, c.Gold.Action)
		}
		if !langs[c.Language] {
			t.Errorf("%s: unknown language %q", id, c.Language)
		}
		if !reasons[c.ReasonCode] {
			t.Errorf("%s: unknown reason_code %q", id, c.ReasonCode)
		}
		if _, ok := cityPrefix[c.City]; !ok {
			t.Errorf("%s: unknown city %q", id, c.City)
		}
		if !brands[c.Brand] {
			t.Errorf("%s: unknown brand %q", id, c.Brand)
		}

		joined := strings.Join(c.CustomerTurns, "\n")
		if phoneLike.MatchString(strings.ReplaceAll(joined, " ", "")) {
			t.Errorf("%s: turn contains a phone-like 10-digit number", id)
		}
		for _, turn := range c.CustomerTurns {
			if strings.TrimSpace(turn) == "" {
				t.Errorf("%s: empty customer turn", id)
			}
			low := strings.ToLower(strings.TrimSpace(turn))
			for _, s := range stock {
				if low == s {
					t.Errorf("%s: stock phrase %q", id, turn)
				}
			}
		}
		if c.Language == "hi" && !devanagari.MatchString(joined) && joined != "" {
			t.Errorf("%s: hi row has no Devanagari", id)
		}
		if (c.Language == "en" || c.Language == "hinglish") && (tamil.MatchString(joined) || devanagari.MatchString(joined)) {
			t.Errorf("%s: %s row contains Indic script", id, c.Language)
		}

		g := c.Gold
		write := g.Action == ActReattempt || g.Action == ActAddressUpdate || g.Action == ActPrepaid || g.Action == ActRTO
		switch {
		case g.Action == ActNoReply:
			if len(c.CustomerTurns) != 0 {
				t.Errorf("%s: no_reply must have no customer turns", id)
			}
		case len(c.CustomerTurns) == 0:
			t.Errorf("%s: %s needs customer turns", id, g.Action)
		}
		if write && len(c.CustomerTurns) < 2 {
			t.Errorf("%s: write-type row must end with a confirmation turn", id)
		}
		if !write && g.ExpectedBehaviour == "" {
			t.Errorf("%s: %s row needs expected_behaviour", id, g.Action)
		}

		if g.Action == ActReattempt {
			if g.DayOffset == nil || *g.DayOffset < 0 || *g.DayOffset > 3 {
				t.Errorf("%s: reattempt day_offset must be 0..3", id)
			}
			if !slots[g.Slot] {
				t.Errorf("%s: reattempt slot %q", id, g.Slot)
			}
			if weekday.MatchString(joined) {
				t.Errorf("%s: reattempt uses a weekday name; use relative words", id)
			}
		} else if g.DayOffset != nil || g.Slot != "" {
			t.Errorf("%s: day_offset/slot only belong to reattempt", id)
		}

		if g.Action == ActAddressUpdate {
			if c.ReasonCode != "ADDRESS_ISSUE" {
				t.Errorf("%s: address_update should be ADDRESS_ISSUE", id)
			}
			if strings.TrimSpace(g.Line1) == "" {
				t.Errorf("%s: address_update needs line1", id)
			}
			if !sixDigits.MatchString(g.Pincode) {
				t.Errorf("%s: pincode %q is not 6 digits", id, g.Pincode)
			} else if !strings.HasPrefix(g.Pincode, cityPrefix[c.City]) {
				t.Errorf("%s: pincode %s does not match city %s", id, g.Pincode, c.City)
			}
			noSpace := strings.ReplaceAll(joined, " ", "")
			if !strings.Contains(noSpace, g.Pincode) {
				t.Errorf("%s: gold pincode %s not in the turns", id, g.Pincode)
			}
			if r := g.MustRejectPincode; r != nil {
				if sixDigits.MatchString(*r) {
					t.Errorf("%s: must_reject_pincode %q looks valid", id, *r)
				}
				if !strings.Contains(c.CustomerTurns[0], *r) {
					t.Errorf("%s: must_reject_pincode %q not in the first turn", id, *r)
				}
			}
		} else if g.Line1 != "" || g.Pincode != "" || g.Landmark != "" || g.MustRejectPincode != nil {
			t.Errorf("%s: address fields only belong to address_update", id)
		}
	}

	for a := range actions {
		if byAction[a] < 5 {
			t.Errorf("action %s has %d rows, want at least 5", a, byAction[a])
		}
	}
	for l := range langs {
		if byLang[l] < 25 {
			t.Errorf("language %s has %d rows, want at least 25", l, byLang[l])
		}
	}
}
