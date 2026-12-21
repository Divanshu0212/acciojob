package llm

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

// ConfidentThreshold: LLM confidence below this triggers a clarification
// question with chips, never a guess (PLANNING §5.3 confidence rules).
const ConfidentThreshold = 0.7

// Enum values of the extraction schema.
var (
	schemaLanguages = []string{
		string(nlu.LangEnglish), string(nlu.LangHinglish), string(nlu.LangHindi),
		string(nlu.LangTamil), string(nlu.LangTanglish),
	}
	schemaIntents = []string{
		string(nlu.IntentReschedule), string(nlu.IntentUpdateAddress), string(nlu.IntentProvidePincode),
		string(nlu.IntentSwitchPrepaid), string(nlu.IntentCashLater), string(nlu.IntentRefuseNotOrdered),
		string(nlu.IntentRefuseDontWant), string(nlu.IntentWantIt), string(nlu.IntentConfirmYes),
		string(nlu.IntentConfirmNo), string(nlu.IntentDiscountDemand), string(nlu.IntentAbuse),
		string(nlu.IntentOffTopic), string(nlu.IntentStop), string(nlu.IntentHuman),
		string(nlu.IntentGhostDispute), string(nlu.IntentUnknown),
	}
	schemaWeekdays = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}
	schemaSlots    = []string{nlu.SlotMorning, nlu.SlotAfternoon, nlu.SlotEvening, nlu.SlotUnsupported}
	schemaYesNo    = []string{string(nlu.Yes), string(nlu.No), string(nlu.NoAnswer)}
)

// Extraction mirrors ExtractionSchema exactly.
type Extraction struct {
	Language       string           `json:"language"`
	Intent         string           `json:"intent"`
	Date           ExtractedDate    `json:"date"`
	Slot           *string          `json:"slot"`
	YesNo          string           `json:"yes_no"`
	Address        ExtractedAddress `json:"address"`
	WantsPrepaid   bool             `json:"wants_prepaid"`
	Abuse          bool             `json:"abuse"`
	OffTopic       bool             `json:"off_topic"`
	AsksHuman      bool             `json:"asks_human"`
	GhostDispute   bool             `json:"ghost_dispute"`
	DiscountDemand bool             `json:"discount_demand"`
	Confidence     float64          `json:"confidence"`
	Reason         string           `json:"reason"`
}

// ExtractedDate is a relative day: at most one of Offset and Weekday is set.
type ExtractedDate struct {
	Offset  *int    `json:"offset"`
	Weekday *string `json:"weekday"`
}

// ExtractedAddress may contain vault placeholders (<ADDR_NUM_1>); unmask it
// before use.
type ExtractedAddress struct {
	Line1    *string `json:"line1"`
	Landmark *string `json:"landmark"`
	Pincode  *string `json:"pincode"`
	City     *string `json:"city"`
}

// Schema helpers. Nullable values use anyOf [X, null], which Anthropic
// structured outputs and OpenAI-style strict schemas both accept. Numeric
// bounds (minimum/maximum) are not supported by Anthropic structured
// outputs, so ranges are stated in descriptions and checked in Validate.
func sStr(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
func sEnum(desc string, vals []string) map[string]any {
	return map[string]any{"type": "string", "enum": toAny(vals), "description": desc}
}
func sBool(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}
func sNullable(desc string, s map[string]any) map[string]any {
	return map[string]any{"anyOf": []any{s, map[string]any{"type": "null"}}, "description": desc}
}
func sObject(props map[string]any, order []string) map[string]any {
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             toAny(order),
		"additionalProperties": false,
	}
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// extractionOrder is the property order (also Gemini propertyOrdering).
var extractionOrder = []string{
	"language", "intent", "date", "slot", "yes_no", "address", "wants_prepaid", "abuse",
	"off_topic", "asks_human", "ghost_dispute", "discount_demand", "confidence", "reason",
}

// ExtractionSchema returns the strict JSON schema for Extraction (a fresh
// map on every call, so callers may not corrupt a shared copy).
func ExtractionSchema() map[string]any {
	return sObject(map[string]any{
		"language": sEnum("Language of the customer's latest message.", schemaLanguages),
		"intent":   sEnum("Single dominant intent of the latest message.", schemaIntents),
		"date": sObject(map[string]any{
			"offset":  sNullable("Days from today (0 = today, 1 = tomorrow). Integer 0..30. null if no day was said or a weekday was named.", map[string]any{"type": "integer"}),
			"weekday": sNullable("Weekday named by the customer, lowercase English. null if none.", sEnum("", schemaWeekdays)),
		}, []string{"offset", "weekday"}),
		"slot":   sNullable("Delivery slot; unsupported for a time outside all slots; null if none said.", sEnum("", schemaSlots)),
		"yes_no": sEnum("Answer to the agent's previous yes/no question.", schemaYesNo),
		"address": sObject(map[string]any{
			"line1":    sNullable("House/flat/building/street/area as written; copy <PLACEHOLDERS> verbatim.", sStr("")),
			"landmark": sNullable("Landmark as written.", sStr("")),
			"pincode":  sNullable("Pincode digits as written.", sStr("")),
			"city":     sNullable("City if named.", sStr("")),
		}, []string{"line1", "landmark", "pincode", "city"}),
		"wants_prepaid":   sBool("Wants to pay online / UPI / link instead of cash."),
		"abuse":           sBool("Insults, slurs or threats."),
		"off_topic":       sBool("Unrelated to this delivery."),
		"asks_human":      sBool("Asks for a human / call / manager."),
		"ghost_dispute":   sBool("Says nobody came or called, or the attempt was fake."),
		"discount_demand": sBool("Asks for discount, refund, cashback, free delivery or compensation."),
		"confidence":      map[string]any{"type": "number", "description": "0..1 confidence in intent and slots together."},
		"reason":          sStr("Under 15 English words; why this intent. No customer data."),
	}, extractionOrder)
}

// SummarySchema is the strict JSON schema for the handoff summary.
func SummarySchema() map[string]any {
	return sObject(map[string]any{
		"reason":          sStr("Line 1: NDR reason and current state, English, max 20 words."),
		"customer_said":   sStr("Line 2: what the customer said or wants, English, max 25 words."),
		"blocked":         sStr("Line 3: what is blocked and what ops must decide, English, max 20 words."),
		"suggested_reply": sStr("One message ops could send, in the customer's language and script, max 2 short sentences, no promises."),
	}, []string{"reason", "customer_said", "blocked", "suggested_reply"})
}

// parseJSONOutput decodes model text into v, tolerating a ```json fence
// (some providers add one in json_object mode).
func parseJSONOutput(raw string, v any) error {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```json")
		s = strings.TrimPrefix(s, "```JSON")
		s = strings.TrimPrefix(s, "```")
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	}
	if s == "" {
		return fmt.Errorf("%w: empty output", ErrBadOutput)
	}
	if err := json.Unmarshal([]byte(s), v); err != nil {
		return fmt.Errorf("%w: %v", ErrBadOutput, err)
	}
	return nil
}

// ParseExtraction decodes and validates model output.
func ParseExtraction(raw string) (Extraction, error) {
	var e Extraction
	if err := parseJSONOutput(raw, &e); err != nil {
		return Extraction{}, err
	}
	if err := e.Validate(); err != nil {
		return Extraction{}, err
	}
	return e, nil
}

// ParseSummary decodes model output into the summary fields.
func ParseSummary(raw string) (SummaryResponse, error) {
	var s SummaryResponse
	if err := parseJSONOutput(raw, &s); err != nil {
		return SummaryResponse{}, err
	}
	if strings.TrimSpace(s.Reason) == "" && strings.TrimSpace(s.CustomerSaid) == "" {
		return SummaryResponse{}, fmt.Errorf("%w: empty summary", ErrBadOutput)
	}
	s.Provider, s.Model, s.Usage, s.SuggestedReplyBlocked = "", "", Usage{}, false
	return s, nil
}

func in(v string, set []string) bool {
	for _, s := range set {
		if v == s {
			return true
		}
	}
	return false
}

// Validate rejects unknown enum values (ErrBadOutput) and normalizes the
// rest: confidence clamped to [0,1], empty strings to null, contradictory
// or out-of-range dates cleared with confidence lowered.
func (e *Extraction) Validate() error {
	e.Language = strings.ToLower(strings.TrimSpace(e.Language))
	e.Intent = strings.ToLower(strings.TrimSpace(e.Intent))
	e.YesNo = strings.ToLower(strings.TrimSpace(e.YesNo))
	if !in(e.Language, schemaLanguages) {
		return fmt.Errorf("%w: language %q", ErrBadOutput, e.Language)
	}
	if !in(e.Intent, schemaIntents) {
		return fmt.Errorf("%w: intent %q", ErrBadOutput, e.Intent)
	}
	if e.YesNo == "" {
		e.YesNo = string(nlu.NoAnswer)
	}
	if !in(e.YesNo, schemaYesNo) {
		return fmt.Errorf("%w: yes_no %q", ErrBadOutput, e.YesNo)
	}
	e.Slot = normPtr(e.Slot, true)
	if e.Slot != nil && !in(*e.Slot, schemaSlots) {
		return fmt.Errorf("%w: slot %q", ErrBadOutput, *e.Slot)
	}
	e.Date.Weekday = normPtr(e.Date.Weekday, true)
	if e.Date.Weekday != nil && !in(*e.Date.Weekday, schemaWeekdays) {
		return fmt.Errorf("%w: weekday %q", ErrBadOutput, *e.Date.Weekday)
	}
	if math.IsNaN(e.Confidence) || e.Confidence < 0 {
		e.Confidence = 0
	}
	if e.Confidence > 1 {
		e.Confidence = 1
	}
	if o := e.Date.Offset; o != nil && (*o < 0 || *o > 30) {
		e.Date.Offset = nil
		e.Confidence = math.Min(e.Confidence, 0.5)
	}
	if e.Date.Offset != nil && e.Date.Weekday != nil { // contradictory: ask, never guess
		e.Date = ExtractedDate{}
		e.Confidence = math.Min(e.Confidence, 0.5)
	}
	e.Address.Line1 = normPtr(e.Address.Line1, false)
	e.Address.Landmark = normPtr(e.Address.Landmark, false)
	e.Address.City = normPtr(e.Address.City, false)
	e.Address.Pincode = normPtr(e.Address.Pincode, false)
	if p := e.Address.Pincode; p != nil {
		d := strings.Map(func(r rune) rune {
			if r == ' ' || r == '-' {
				return -1
			}
			return r
		}, *p)
		e.Address.Pincode = &d
	}
	if utf8.RuneCountInString(e.Reason) > 200 {
		e.Reason = string([]rune(e.Reason)[:200])
	}
	return nil
}

func normPtr(p *string, lower bool) *string {
	if p == nil {
		return nil
	}
	s := strings.TrimSpace(*p)
	if lower {
		s = strings.ToLower(s)
	}
	if s == "" || s == "null" {
		return nil
	}
	return &s
}

var weekdayByName = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
}

func scriptFor(code nlu.LangCode) nlu.Script {
	switch code {
	case nlu.LangHindi:
		return nlu.ScriptDevanagari
	case nlu.LangTamil:
		return nlu.ScriptTamil
	}
	return nlu.ScriptLatin
}

// ToNLU maps an LLM extraction into the rules layer's Result type so the
// validator and playbooks treat both sources identically. Result.Text is
// left empty (the caller has the raw text). Address fields may contain
// placeholders: unmask them (Vault.UnmaskInto) before validation.
// Confident is true when confidence >= ConfidentThreshold and the intent is
// known.
func ToNLU(resp ExtractResponse) nlu.Result {
	e := resp.Extraction
	lang := nlu.LangCode(e.Language)
	res := nlu.Result{
		Language: nlu.Language{Code: lang, Script: scriptFor(lang), Confidence: e.Confidence},
		YesNo:    nlu.YesNo(e.YesNo),
		Flags: nlu.Flags{
			Abuse:          e.Abuse || e.Intent == string(nlu.IntentAbuse),
			OffTopic:       e.OffTopic || e.Intent == string(nlu.IntentOffTopic),
			HumanRequest:   e.AsksHuman || e.Intent == string(nlu.IntentHuman),
			Ghost:          e.GhostDispute || e.Intent == string(nlu.IntentGhostDispute),
			DiscountDemand: e.DiscountDemand || e.Intent == string(nlu.IntentDiscountDemand),
		},
	}
	if res.YesNo == "" {
		res.YesNo = nlu.NoAnswer
	}

	top := nlu.IntentName(e.Intent)
	if top == "" {
		top = nlu.IntentUnknown
	}
	res.Intents = []nlu.Intent{{Name: top, Score: round2(e.Confidence)}}
	addIntent := func(cond bool, name nlu.IntentName) {
		if cond && !res.Has(name) {
			res.Intents = append(res.Intents, nlu.Intent{Name: name, Score: round2(e.Confidence * 0.8)})
		}
	}
	addIntent(e.Abuse, nlu.IntentAbuse)
	addIntent(e.AsksHuman, nlu.IntentHuman)
	addIntent(e.GhostDispute, nlu.IntentGhostDispute)
	addIntent(e.DiscountDemand, nlu.IntentDiscountDemand)
	addIntent(e.WantsPrepaid, nlu.IntentSwitchPrepaid)
	addIntent(e.OffTopic, nlu.IntentOffTopic)

	switch {
	case e.Date.Offset != nil:
		o := *e.Date.Offset
		res.Date = &nlu.DateExpr{Offset: &o, Raw: fmt.Sprintf("llm:offset=%d", o)}
	case e.Date.Weekday != nil:
		if wd, ok := weekdayByName[*e.Date.Weekday]; ok {
			res.Date = &nlu.DateExpr{Weekday: &wd, Raw: "llm:" + *e.Date.Weekday}
		}
	}
	if e.Slot != nil {
		s := *e.Slot
		res.Slot = &s
	}

	a := e.Address
	if a.Line1 != nil || a.Landmark != nil || a.Pincode != nil || a.City != nil {
		ax := &nlu.AddressExpr{}
		if a.Line1 != nil {
			ax.Line1 = *a.Line1
		}
		if a.Landmark != nil {
			ax.Landmark = *a.Landmark
		}
		if a.City != nil {
			ax.CityMention = *a.City
		}
		if a.Pincode != nil {
			ax.Pincode = *a.Pincode
			ax.PincodeValidFormat = nlu.ValidFormat(ax.Pincode)
			res.PincodeCandidates = []string{ax.Pincode}
		}
		res.Address = ax
	}

	res.Confident = e.Confidence >= ConfidentThreshold && top != nlu.IntentUnknown
	provider := resp.Provider
	if provider == "" {
		provider = "unknown"
	}
	res.Reasons = []string{
		"llm:" + provider,
		fmt.Sprintf("llm model=%s intent=%s confidence=%.2f confident=%v", resp.Model, top, e.Confidence, res.Confident),
	}
	if e.Reason != "" {
		res.Reasons = append(res.Reasons, "llm reason: "+e.Reason)
	}
	return res
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
