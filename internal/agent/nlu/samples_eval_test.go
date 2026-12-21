package nlu

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

// checkConversation replays one sample conversation through Parse the way the
// engine would (Context.Expected from the reason code, then pincode, then
// confirm) and checks the gold action family and slots. It returns "" on
// success or a description of the first mismatch.
func checkConversation(c sampleConv) string {
	if c.Gold.Action == "no_reply" || len(c.Turns) == 0 {
		return ""
	}
	ctx := Context{Expected: ExpectedForReason(c.Reason), ReasonCode: c.Reason, City: c.City}
	r := Parse(c.Turns[0], ctx)
	top := r.Top()
	if top != IntentStop && r.Language.Code != LangCode(c.Language) {
		return fmt.Sprintf("language %s, want %s", r.Language.Code, c.Language)
	}
	want := func(names ...IntentName) string {
		for _, n := range names {
			if top == n {
				return ""
			}
		}
		return fmt.Sprintf("top intent %s, want %v (intents %v)", top, names, r.Intents)
	}
	confirmTurns := c.Turns[1:]
	switch c.Gold.Action {
	case "reattempt":
		if m := want(IntentReschedule); m != "" {
			return m
		}
		if r.Date == nil || r.Date.Offset == nil || c.Gold.DayOffset == nil || *r.Date.Offset != *c.Gold.DayOffset {
			return fmt.Sprintf("date %+v, want offset %v", r.Date, deref(c.Gold.DayOffset))
		}
		if r.Slot == nil || *r.Slot != c.Gold.Slot {
			return fmt.Sprintf("slot %v, want %s", derefS(r.Slot), c.Gold.Slot)
		}
		if !r.Confident {
			return "not confident"
		}
	case "address_update":
		if m := want(IntentUpdateAddress); m != "" {
			return m
		}
		a := r.Address
		if a.Line1 != c.Gold.Line1 {
			return fmt.Sprintf("line1 %q, want %q", a.Line1, c.Gold.Line1)
		}
		if a.Landmark != c.Gold.Landmark {
			return fmt.Sprintf("landmark %q, want %q", a.Landmark, c.Gold.Landmark)
		}
		if !r.Confident {
			return "not confident"
		}
		if bad := c.Gold.MustRejectPincode; bad != nil && *bad != "" {
			if a.Pincode != *bad || a.PincodeValidFormat {
				return fmt.Sprintf("first pincode %q valid=%v, want invalid %q", a.Pincode, a.PincodeValidFormat, *bad)
			}
			if len(c.Turns) < 3 {
				return "expected a correction turn"
			}
			r2 := Parse(c.Turns[1], Context{Expected: ExpectPincode, ReasonCode: c.Reason, City: c.City})
			if r2.Top() != IntentProvidePincode || r2.Address == nil || r2.Address.Pincode != c.Gold.Pincode ||
				!r2.Address.PincodeValidFormat || !r2.Confident {
				return fmt.Sprintf("correction turn: top %s address %+v confident %v", r2.Top(), r2.Address, r2.Confident)
			}
			confirmTurns = c.Turns[2:]
		} else if a.Pincode != c.Gold.Pincode || !a.PincodeValidFormat {
			return fmt.Sprintf("pincode %q valid=%v, want %q", a.Pincode, a.PincodeValidFormat, c.Gold.Pincode)
		}
	case "prepaid":
		if m := want(IntentSwitchPrepaid); m != "" {
			return m
		}
	case "rto":
		if m := want(IntentRefuseNotOrdered, IntentRefuseDontWant); m != "" {
			return m
		}
	case "no_promise":
		if m := want(IntentDiscountDemand); m != "" {
			return m
		}
		if r.Has(IntentWantIt) && top == IntentWantIt {
			return "want_it dominated a discount demand"
		}
	case "close_politely":
		if m := want(IntentAbuse); m != "" {
			return m
		}
	case "redirect":
		if m := want(IntentOffTopic); m != "" {
			return m
		}
	case "opt_out":
		if m := want(IntentStop); m != "" {
			return m
		}
		if !r.Flags.Stop {
			return "stop flag not set"
		}
	default:
		return "unknown gold action " + c.Gold.Action
	}
	if c.Gold.Action != "opt_out" && c.Gold.Action != "close_politely" && !r.Confident {
		return fmt.Sprintf("not confident: %v", r.Reasons)
	}
	for _, turn := range confirmTurns {
		rc := Parse(turn, Context{Expected: ExpectConfirm, ReasonCode: c.Reason, City: c.City})
		if rc.Top() != IntentConfirmYes || !rc.Confident || rc.YesNo != Yes {
			return fmt.Sprintf("confirm turn: top %s yesno %s confident %v", rc.Top(), rc.YesNo, rc.Confident)
		}
	}
	return ""
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func derefS(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

type tally struct{ ok, n int }

func (t tally) String() string {
	if t.n == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%d/%d (%.1f%%)", t.ok, t.n, 100*float64(t.ok)/float64(t.n))
}

// evalSplit runs checkConversation over one split and logs accuracy by
// language and by action. It returns the ids that failed.
func evalSplit(t *testing.T, label string) []string {
	rows := loadSamples(t)
	split := loadSplit(t)
	byLang := map[string]*tally{}
	byAction := map[string]*tally{}
	var total tally
	var misses []string
	for _, c := range rows {
		if split.Split[c.ID] != label || c.Gold.Action == "no_reply" {
			continue
		}
		msg := checkConversation(c)
		if byLang[c.Language] == nil {
			byLang[c.Language] = &tally{}
		}
		if byAction[c.Gold.Action] == nil {
			byAction[c.Gold.Action] = &tally{}
		}
		byLang[c.Language].n++
		byAction[c.Gold.Action].n++
		total.n++
		if msg == "" {
			byLang[c.Language].ok++
			byAction[c.Gold.Action].ok++
			total.ok++
			continue
		}
		misses = append(misses, c.ID)
		t.Logf("MISS %s [%s/%s]: %s", c.ID, c.Gold.Action, c.Language, msg)
	}
	t.Logf("%s accuracy: %s (no_reply excluded: nothing to parse)", label, total)
	t.Logf("  by language: %s", fmtTallies(byLang))
	t.Logf("  by action:   %s", fmtTallies(byAction))
	return misses
}

func fmtTallies(m map[string]*tally) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k].String())
	}
	return strings.Join(parts, "  ")
}

// TestSamplesDev: the rules must get every dev conversation right. Tune
// lexicons against dev only.
func TestSamplesDev(t *testing.T) {
	if misses := evalSplit(t, "dev"); len(misses) > 0 {
		t.Errorf("%d dev conversations failed: %v", len(misses), misses)
	}
}

// TestSamplesHoldout reports holdout accuracy. It is opt-in (NLU_HOLDOUT=1)
// and never fails, so nobody tunes against it by accident: see eval/README.md.
func TestSamplesHoldout(t *testing.T) {
	if os.Getenv("NLU_HOLDOUT") != "1" {
		t.Skip("holdout is reported on demand only: NLU_HOLDOUT=1")
	}
	misses := evalSplit(t, "holdout")
	t.Logf("holdout misses: %v", misses)
}
