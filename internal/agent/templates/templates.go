// Package templates holds the pre-approved customer messages in English,
// Hinglish, Hindi, Tamil and Tanglish (PLANNING.md §5.4, §6, §6.1).
// Transactional replies are always rendered from here, never written by the
// LLM, so they cannot promise refunds, discounts, free delivery, guarantees
// or exact times. REVIEW.md is the sheet for native-speaker review.
//
// Catalogs are embedded YAML files (<lang>.yaml) mapping a message ID to
// either a text/template string (the default, warm tone) or a map of tone
// variants {default, crisp, formal}.
package templates

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"sync"
	"text/template"
	"text/template/parse"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Divanshu0212/acciojob/internal/clock"
)

//go:embed en.yaml hinglish.yaml hi.yaml ta.yaml tanglish.yaml
var catalogFS embed.FS

// ID names a message.
type ID string

// Message IDs. Every ID must exist in every language.
const (
	OpenerNotReachable    ID = "OPENER_NOT_REACHABLE"
	OpenerFutureDelivery  ID = "OPENER_FUTURE_DELIVERY"
	OpenerAddressPincode  ID = "OPENER_ADDRESS_PINCODE"
	OpenerAddressHouse    ID = "OPENER_ADDRESS_HOUSE"
	OpenerAddressLandmark ID = "OPENER_ADDRESS_LANDMARK"
	OpenerAddressGeneric  ID = "OPENER_ADDRESS_GENERIC"
	OpenerCODNotReady     ID = "OPENER_COD_NOT_READY"
	OpenerRefused         ID = "OPENER_REFUSED"
	OpenerNotOrdered      ID = "OPENER_NOT_ORDERED"
	LangHint              ID = "LANG_HINT"
	AskDateSlot           ID = "ASK_DATE_SLOT"
	AskDate               ID = "ASK_DATE"
	AskSlot               ID = "ASK_SLOT"
	DateSunday            ID = "DATE_SUNDAY"
	DateOutOfWindow       ID = "DATE_OUT_OF_WINDOW"
	SlotUnsupported       ID = "SLOT_UNSUPPORTED"
	SlotPassed            ID = "SLOT_PASSED"
	ReattemptConfirm      ID = "REATTEMPT_CONFIRM"
	// PROPOSE_*: the day or slot asked for cannot be booked. One clause says
	// why, then the one alternative is read back for an explicit yes.
	ProposeSunday   ID = "PROPOSE_SUNDAY"
	ProposeLastDay  ID = "PROPOSE_LAST_DAY" // asked beyond the window
	ProposeDayOver  ID = "PROPOSE_DAY_OVER"
	ProposeSlotOver ID = "PROPOSE_SLOT_OVER"
	ProposeOnlySlot ID = "PROPOSE_ONLY_SLOT" // one slot left on the day asked for
	// ASK_SLOT_*: the same reasons when no slot was named yet. The day is
	// kept and only the slot is asked.
	AskSlotSunday    ID = "ASK_SLOT_SUNDAY"
	AskSlotLastDay   ID = "ASK_SLOT_LAST_DAY"
	AskSlotDayOver   ID = "ASK_SLOT_DAY_OVER"
	AskSlotTodayOver ID = "ASK_SLOT_TODAY_OVER"
	ReattemptDone    ID = "REATTEMPT_DONE"
	// ReattemptDonePrepaid is REATTEMPT_DONE for an order already switched
	// to online payment: no "keep cash ready". The link may still be unpaid
	// (PREPAID_PENDING), so it never says that nothing is due.
	ReattemptDonePrepaid ID = "REATTEMPT_DONE_PREPAID"
	// *_BEFORE_DELIVERY read a day and slot back and ask, once, for the
	// address or landmark the courier was missing. YES books the day as it is.
	AddressBeforeDelivery  ID = "ADDRESS_BEFORE_DELIVERY"
	LandmarkBeforeDelivery ID = "LANDMARK_BEFORE_DELIVERY"
	AskAddress             ID = "ASK_ADDRESS"
	AskPincode             ID = "ASK_PINCODE"
	PincodeInvalidFormat   ID = "PINCODE_INVALID_FORMAT"
	PincodeNotServiceable  ID = "PINCODE_NOT_SERVICEABLE"
	AskLandmark            ID = "ASK_LANDMARK"
	CityChangeCheck        ID = "CITY_CHANGE_CHECK"
	AddressConfirm         ID = "ADDRESS_CONFIRM"
	AddressDone            ID = "ADDRESS_DONE"
	PrepaidOffer           ID = "PREPAID_OFFER"
	PrepaidConfirm         ID = "PREPAID_CONFIRM"
	PrepaidDone            ID = "PREPAID_DONE"
	CashLaterAskSlot       ID = "CASH_LATER_ASK_SLOT"
	WantOrReturn           ID = "WANT_OR_RETURN"
	RTOConfirm             ID = "RTO_CONFIRM"
	RTODone                ID = "RTO_DONE"
	NoPromiseOffer         ID = "NO_PROMISE_OFFER"
	Redirect               ID = "REDIRECT"
	CloseAbuse             ID = "CLOSE_ABUSE"
	OptoutAck              ID = "OPTOUT_ACK"
	Reminder               ID = "REMINDER"
	HandoffHuman           ID = "HANDOFF_HUMAN"
	HandedToOps            ID = "HANDED_TO_OPS"
	PendingTMS             ID = "PENDING_TMS"
	PendingTMSDone         ID = "PENDING_TMS_DONE"
	ClosedFollowup         ID = "CLOSED_FOLLOWUP"
	ClarifyYesNo           ID = "CLARIFY_YES_NO"
	ClarifyGeneric         ID = "CLARIFY_GENERIC"
	GhostAck               ID = "GHOST_ACK"
	AmendmentLimit         ID = "AMENDMENT_LIMIT"
	TMSDegraded            ID = "TMS_DEGRADED"
	GenericError           ID = "GENERIC_ERROR"
	VoiceGreeting          ID = "VOICE_GREETING"
	StopFooter             ID = "STOP_FOOTER"
)

// AllIDs lists every message ID in catalog order.
var AllIDs = []ID{
	OpenerNotReachable, OpenerFutureDelivery, OpenerAddressPincode, OpenerAddressHouse,
	OpenerAddressLandmark, OpenerAddressGeneric, OpenerCODNotReady, OpenerRefused, OpenerNotOrdered,
	LangHint, AskDateSlot, AskDate, AskSlot, DateSunday, DateOutOfWindow, SlotUnsupported, SlotPassed,
	ReattemptConfirm, ProposeSunday, ProposeLastDay, ProposeDayOver, ProposeSlotOver, ProposeOnlySlot,
	AskSlotSunday, AskSlotLastDay, AskSlotDayOver, AskSlotTodayOver,
	ReattemptDone, ReattemptDonePrepaid, AddressBeforeDelivery, LandmarkBeforeDelivery, AskAddress, AskPincode, PincodeInvalidFormat, PincodeNotServiceable,
	AskLandmark, CityChangeCheck, AddressConfirm, AddressDone, PrepaidOffer, PrepaidConfirm, PrepaidDone,
	CashLaterAskSlot, WantOrReturn, RTOConfirm, RTODone, NoPromiseOffer, Redirect, CloseAbuse, OptoutAck,
	Reminder, HandoffHuman, HandedToOps, PendingTMS, PendingTMSDone, ClosedFollowup, ClarifyYesNo,
	ClarifyGeneric, GhostAck, AmendmentLimit, TMSDegraded, GenericError, VoiceGreeting, StopFooter,
}

// Tones (brand config `tone`). "warm" is the default variant.
const (
	ToneWarm   = "warm"
	ToneCrisp  = "crisp"
	ToneFormal = "formal"
)

// toneKey maps a tone to its YAML key; the warm tone is stored as "default".
func toneKey(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", ToneWarm, "default":
		return "default"
	case ToneCrisp:
		return ToneCrisp
	case ToneFormal:
		return ToneFormal
	}
	return strings.ToLower(strings.TrimSpace(t))
}

// Vars are the template variables. Render localizes them for the target
// language; inside a template they are all strings:
//
//	{{.FirstName}}   customer's first name ("" -> greeting without a name)
//	{{.Brand}}       D2C brand name
//	{{.Item}}        item name(s)
//	{{.CODAmount}}   "₹1,299" (Indian grouping)
//	{{.Weekday}}     full localized weekday of Date ("Tuesday", "Mangalvar", "मंगलवार", "செவ்வாய்")
//	{{.Date}}        localized date with weekday ("Tue, 22 Dec", "Mangalvar, 22 Dec", "मंगलवार, 22 दिसंबर", "செவ்வாய், 22 டிசம்பர்")
//	{{.Slot}}        localized slot (morning/subah/सुबह/காலை ...)
//	{{chips .Options}} localized day chips joined with " · "
//	{{.SlotChoices}} the slots to choose from ("afternoon or evening"); all three unless SlotOptions is set
//	{{.Line1}} {{.Landmark}} {{.Pincode}} {{.City}} {{.NewCity}}  address parts
//	{{.PaymentLink}} prepaid payment URL from the TMS
//	{{.OpsContact}}  brand support contact (brand config ops_contact)
//	{{.MaxDay}}      localized last valid re-attempt date
//	{{.StopFooter}}  the localized STOP_FOOTER line (openers, reminder)
type Vars struct {
	FirstName   string
	Brand       string
	Item        string
	CODAmount   float64     // rupees
	Date        time.Time   // re-attempt date; Weekday is derived from it
	Slot        string      // morning | afternoon | evening
	Options     []time.Time // valid day chips
	SlotOptions []string    // slots still open on Date (empty = all three)
	Line1       string
	Landmark    string
	Pincode     string
	City        string
	NewCity     string
	PaymentLink string
	OpsContact  string
	MaxDay      time.Time
}

// view is what templates see: every value already localized.
type view struct {
	FirstName, Brand, Item, CODAmount, Weekday, Date, Slot string
	Options                                                []string
	SlotChoices                                            string
	Line1, Landmark, Pincode, City, NewCity                string
	PaymentLink, OpsContact, MaxDay, StopFooter            string
}

func makeView(v Vars, lang string) view {
	w := view{
		FirstName: strings.TrimSpace(v.FirstName), Brand: v.Brand, Item: v.Item,
		Date: FormatDate(v.Date, lang), Slot: SlotName(v.Slot, lang),
		Options: FormatDates(v.Options, lang), SlotChoices: SlotChoices(v.SlotOptions, lang),
		Line1: v.Line1, Landmark: v.Landmark, Pincode: v.Pincode, City: v.City, NewCity: v.NewCity,
		PaymentLink: v.PaymentLink, OpsContact: v.OpsContact, MaxDay: FormatDate(v.MaxDay, lang),
	}
	if v.CODAmount != 0 {
		w.CODAmount = FormatINR(v.CODAmount)
	}
	if !v.Date.IsZero() {
		w.Weekday = WeekdayName(v.Date.In(clock.IST).Weekday(), lang)
	}
	return w
}

var funcs = template.FuncMap{
	"chips": func(opts []string) string { return strings.Join(opts, " · ") },
}

// Errors.
var (
	ErrUnknownID = errors.New("templates: unknown message id")
	ErrNoValue   = errors.New("templates: rendered message has an unset variable")
	// ErrMissingVar: a variable the template uses unconditionally is empty
	// (e.g. CITY_CHANGE_CHECK without NewCity). Better no message than
	// "Has the delivery city changed to ?".
	ErrMissingVar = errors.New("templates: required variable is empty")
)

// requiredFields lists the view fields a template uses outside any
// {{if}}/{{with}}/{{range}}: those must be non-empty to render.
func requiredFields(t *template.Template) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(n parse.Node)
	walk = func(n parse.Node) {
		switch x := n.(type) {
		case *parse.ListNode:
			if x == nil {
				return
			}
			for _, c := range x.Nodes {
				walk(c)
			}
		case *parse.ActionNode:
			for _, cmd := range x.Pipe.Cmds {
				for _, arg := range cmd.Args {
					if f, ok := arg.(*parse.FieldNode); ok && len(f.Ident) == 1 && !seen[f.Ident[0]] {
						seen[f.Ident[0]] = true
						out = append(out, f.Ident[0])
					}
				}
			}
		}
	}
	if t.Tree != nil {
		walk(t.Tree.Root)
	}
	return out
}

func missingFields(w view, fields []string) []string {
	rv := reflect.ValueOf(w)
	var miss []string
	for _, f := range fields {
		fv := rv.FieldByName(f)
		if !fv.IsValid() {
			continue // unknown field: Execute reports it
		}
		if (fv.Kind() == reflect.String || fv.Kind() == reflect.Slice) && fv.Len() == 0 {
			miss = append(miss, f)
		}
	}
	return miss
}

// Catalog is a parsed set of templates: lang -> id -> tone key -> template.
type Catalog struct {
	t   map[string]map[ID]map[string]*template.Template
	src map[string]map[ID]map[string]string
}

var known = func() map[ID]bool {
	m := map[ID]bool{}
	for _, id := range AllIDs {
		m[id] = true
	}
	return m
}()

// Load parses <lang>.yaml for every supported language found in fsys.
// Unknown IDs, unknown tones, a missing default and template syntax errors
// are rejected; English must define every ID (it is the fallback).
func Load(fsys fs.FS) (*Catalog, error) {
	c := &Catalog{t: map[string]map[ID]map[string]*template.Template{}, src: map[string]map[ID]map[string]string{}}
	for _, lang := range Languages {
		raw, err := fs.ReadFile(fsys, lang+".yaml")
		if errors.Is(err, fs.ErrNotExist) && lang != LangEN {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("templates: read %s.yaml: %w", lang, err)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("templates: parse %s.yaml: %w", lang, err)
		}
		c.t[lang] = map[ID]map[string]*template.Template{}
		c.src[lang] = map[ID]map[string]string{}
		for k, val := range doc {
			id := ID(k)
			if !known[id] {
				return nil, fmt.Errorf("templates: %s.yaml: unknown id %q", lang, k)
			}
			variants := map[string]string{}
			switch x := val.(type) {
			case string:
				variants["default"] = x
			case map[string]any:
				for tone, s := range x {
					str, ok := s.(string)
					if !ok {
						return nil, fmt.Errorf("templates: %s.yaml: %s.%s is not a string", lang, k, tone)
					}
					switch tone {
					case "default", ToneCrisp, ToneFormal:
					default:
						return nil, fmt.Errorf("templates: %s.yaml: %s: unknown tone %q", lang, k, tone)
					}
					variants[tone] = str
				}
			default:
				return nil, fmt.Errorf("templates: %s.yaml: %s must be a string or a tone map", lang, k)
			}
			if strings.TrimSpace(variants["default"]) == "" {
				return nil, fmt.Errorf("templates: %s.yaml: %s has no default text", lang, k)
			}
			c.t[lang][id] = map[string]*template.Template{}
			c.src[lang][id] = variants
			for tone, s := range variants {
				tp, err := template.New(lang + "/" + k + "/" + tone).Funcs(funcs).Option("missingkey=error").Parse(s)
				if err != nil {
					return nil, fmt.Errorf("templates: %s.yaml: %s.%s: %w", lang, k, tone, err)
				}
				c.t[lang][id][tone] = tp
			}
		}
	}
	for _, id := range AllIDs {
		if _, ok := c.t[LangEN][id]; !ok {
			return nil, fmt.Errorf("templates: en.yaml is missing %s (English is the fallback)", id)
		}
	}
	return c, nil
}

var (
	defaultOnce sync.Once
	defaultCat  *Catalog
	defaultErr  error
)

// Default returns the embedded catalog. It panics if the embedded files are
// invalid, which the package tests rule out.
func Default() *Catalog {
	defaultOnce.Do(func() { defaultCat, defaultErr = Load(catalogFS) })
	if defaultErr != nil {
		panic(defaultErr)
	}
	return defaultCat
}

// Rendered is a rendered message plus what was actually used.
type Rendered struct {
	ID           ID
	Text         string
	Lang         string // language actually rendered
	Tone         string // tone key actually rendered ("default" = warm)
	LangFallback bool   // requested language unknown or missing this ID: English used
	ToneFallback bool   // requested tone variant missing: default used
}

// Has reports whether lang defines id.
func (c *Catalog) Has(id ID, lang string) bool {
	_, ok := c.t[lang][id]
	return ok
}

// Variants returns the raw template sources of id in lang, keyed by tone.
func (c *Catalog) Variants(id ID, lang string) map[string]string {
	out := map[string]string{}
	for k, s := range c.src[lang][id] {
		out[k] = s
	}
	return out
}

// Tones returns the tone keys defined for id in lang, sorted.
func (c *Catalog) Tones(id ID, lang string) []string {
	var out []string
	for k := range c.t[lang][id] {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RenderFull renders id with fallbacks: requested tone -> default tone;
// requested language -> English. The flags report any fallback taken.
func (c *Catalog) RenderFull(id ID, lang, tone string, v Vars) (Rendered, error) {
	r := Rendered{ID: id}
	l, ok := NormalizeLang(lang)
	if !ok || !c.Has(id, l) {
		r.LangFallback = true
		l = LangEN
	}
	byTone, ok := c.t[l][id]
	if !ok {
		return r, fmt.Errorf("%w: %s", ErrUnknownID, id)
	}
	tk := toneKey(tone)
	tp, ok := byTone[tk]
	if !ok {
		r.ToneFallback = true
		tk = "default"
		tp = byTone[tk]
	}
	w := makeView(v, l)
	if id != StopFooter {
		if f, ok := c.t[l][StopFooter]["default"]; ok {
			var fb strings.Builder
			if err := f.Execute(&fb, w); err != nil {
				return r, fmt.Errorf("templates: %s/%s: %w", l, StopFooter, err)
			}
			w.StopFooter = fb.String()
		}
	}
	if miss := missingFields(w, requiredFields(tp)); len(miss) > 0 {
		return r, fmt.Errorf("%w: %s/%s/%s needs %s", ErrMissingVar, l, id, tk, strings.Join(miss, ", "))
	}
	var b strings.Builder
	if err := tp.Execute(&b, w); err != nil {
		return r, fmt.Errorf("templates: %s/%s/%s: %w", l, id, tk, err)
	}
	out := strings.TrimSpace(b.String())
	if strings.Contains(out, "<no value>") {
		return r, fmt.Errorf("%w: %s/%s/%s", ErrNoValue, l, id, tk)
	}
	r.Text, r.Lang, r.Tone = out, l, tk
	return r, nil
}

// Render renders id and returns only the text (see RenderFull for the
// fallback flags).
func (c *Catalog) Render(id ID, lang, tone string, v Vars) (string, error) {
	r, err := c.RenderFull(id, lang, tone, v)
	return r.Text, err
}

// Render renders id from the embedded catalog.
func Render(id ID, lang, tone string, v Vars) (string, error) {
	return Default().Render(id, lang, tone, v)
}

// RenderFull renders id from the embedded catalog, reporting fallbacks.
func RenderFull(id ID, lang, tone string, v Vars) (Rendered, error) {
	return Default().RenderFull(id, lang, tone, v)
}
