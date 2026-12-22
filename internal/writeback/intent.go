// Package writeback is the exactly-once TMS write ledger
// (docs/PLANNING.md §5.2): guard → record intent → claim → send with a
// payload-derived Idempotency-Key → verify the response → on any doubt read
// the shipment back BEFORE retrying with the same key → park the write as
// PENDING_RECONCILE when the deadline runs out, for ReconcilePending.
//
// The engine calls Ledger.Execute once the customer has confirmed an
// outcome; a reconcile job calls Ledger.ReconcilePending periodically.
package writeback

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/ridernote"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Action is a TMS write kind. Values match tms_writes.action's CHECK.
type Action string

// Actions.
const (
	ActionReattempt     Action = "reattempt"
	ActionAddressUpdate Action = "address_update"
	ActionPrepaid       Action = "prepaid"
	ActionRTO           Action = "rto"
	ActionOptOut        Action = "opt_out"
)

// Actions lists every action.
var Actions = []Action{ActionReattempt, ActionAddressUpdate, ActionPrepaid, ActionRTO, ActionOptOut}

// Valid reports whether a is a known action.
func (a Action) Valid() bool {
	for _, x := range Actions {
		if a == x {
			return true
		}
	}
	return false
}

// Payload is the action-specific body of an intent. Implementations:
// ReattemptPayload, AddressPayload, PrepaidPayload, RTOPayload, OptOutPayload.
type Payload interface {
	Action() Action
	normalize() Payload
	validate() error
}

// ReattemptPayload: POST …/reattempt. The note is NOT part of the payload;
// the ledger builds it from the NoteTag and Intent.CourierNote.
type ReattemptPayload struct {
	Date string `json:"date"` // YYYY-MM-DD (IST)
	Slot string `json:"slot"` // morning | afternoon | evening
}

// AddressPayload: POST …/address. Landmark "" means none.
type AddressPayload struct {
	Line1    string `json:"line1"`
	Landmark string `json:"landmark,omitempty"`
	City     string `json:"city"`
	Pincode  string `json:"pincode"`
}

// PrepaidPayload: POST …/payment-mode {"mode":"prepaid"}.
type PrepaidPayload struct{}

// RTOPayload: POST …/rto. Reason is a short machine code such as
// "CUSTOMER_REFUSED" (no customer text, no PII). The TMS gets the NoteTag
// followed by Intent.CourierNote, or by the code when there is no note.
type RTOPayload struct {
	Reason string `json:"reason,omitempty"`
}

// OptOutPayload: POST …/opt-out.
type OptOutPayload struct{}

// Action implements Payload.
func (ReattemptPayload) Action() Action { return ActionReattempt }

// Action implements Payload.
func (AddressPayload) Action() Action { return ActionAddressUpdate }

// Action implements Payload.
func (PrepaidPayload) Action() Action { return ActionPrepaid }

// Action implements Payload.
func (RTOPayload) Action() Action { return ActionRTO }

// Action implements Payload.
func (OptOutPayload) Action() Action { return ActionOptOut }

var spaceRE = regexp.MustCompile(`\s+`)

func clean(s string) string { return strings.TrimSpace(spaceRE.ReplaceAllString(s, " ")) }

func (p ReattemptPayload) normalize() Payload {
	return ReattemptPayload{Date: strings.TrimSpace(p.Date), Slot: strings.ToLower(strings.TrimSpace(p.Slot))}
}

func (p AddressPayload) normalize() Payload {
	return AddressPayload{Line1: clean(p.Line1), Landmark: clean(p.Landmark), City: clean(p.City), Pincode: strings.TrimSpace(p.Pincode)}
}

func (p PrepaidPayload) normalize() Payload { return p }

func (p RTOPayload) normalize() Payload { return RTOPayload{Reason: clean(p.Reason)} }

func (p OptOutPayload) normalize() Payload { return p }

// ErrInvalidIntent: the intent is malformed (missing ids, wrong payload
// type, bad date format…). A programming error, never sent.
var ErrInvalidIntent = errors.New("writeback: invalid intent")

func (p ReattemptPayload) validate() error {
	if _, err := time.Parse("2006-01-02", p.Date); err != nil {
		return fmt.Errorf("%w: reattempt date %q is not YYYY-MM-DD", ErrInvalidIntent, p.Date)
	}
	if !tms.ValidSlot(p.Slot) {
		return fmt.Errorf("%w: reattempt slot %q", ErrInvalidIntent, p.Slot)
	}
	return nil
}

func (p AddressPayload) validate() error {
	if p.Line1 == "" || p.Pincode == "" {
		return fmt.Errorf("%w: address needs line1 and pincode", ErrInvalidIntent)
	}
	return nil
}

func (PrepaidPayload) validate() error { return nil }

func (p RTOPayload) validate() error {
	if len(p.Reason) > 200 {
		return fmt.Errorf("%w: rto reason too long", ErrInvalidIntent)
	}
	return nil
}

func (OptOutPayload) validate() error { return nil }

// Intent is one confirmed write. Everything except APIKey, PhoneHash,
// CreatedBy and CourierNote goes into the idempotency key, so a changed
// payload or a new revision is a new write, and a retry of the same intent is
// the same write.
type Intent struct {
	TenantID       string `json:"tenant_id"` // tenants.id (uuid)
	TenantFP       string `json:"tenant_fp"` // key fingerprint; "" → tms.KeyFingerprint(APIKey)
	APIKey         string `json:"-"`         // never persisted or logged
	ConversationID string `json:"conversation_id"`
	AWB            string `json:"awb"`
	NDRID          string `json:"ndr_id"`
	Action         Action `json:"action"`
	Payload        Payload
	// Revision is the customer's amendment number: 0 for the first confirmed
	// outcome, +1 for each re-confirmed change (conversations.revision).
	Revision int `json:"revision"`
	// PhoneHash (safety.PhoneHash) is optional; when set, an OPTED_OUT
	// answer suppresses the phone for this AWB in suppression_list.
	PhoneHash string `json:"-"`
	// CreatedBy is "agent" (default) or "ops:<user>".
	CreatedBy string `json:"-"`
	// CourierNote is the instruction the courier reads after the note tag
	// (reattempt and rto only; internal/ridernote, no PII). It is stored when
	// the intent is first recorded and that text is what every send uses: a
	// different note on a later call with the same intent is ignored.
	CourierNote string `json:"-"`
}

// normalized returns a copy with defaults filled and the payload normalized.
func (in Intent) normalized() Intent {
	if in.TenantFP == "" && in.APIKey != "" {
		in.TenantFP = tms.KeyFingerprint(in.APIKey)
	}
	if in.Payload != nil {
		in.Payload = in.Payload.normalize()
		if in.Action == "" {
			in.Action = in.Payload.Action()
		}
	}
	if in.CreatedBy == "" {
		in.CreatedBy = "agent"
	}
	if in.Action == ActionReattempt || in.Action == ActionRTO {
		in.CourierNote = ridernote.Clamp(in.CourierNote)
	} else {
		in.CourierNote = "" // the other writes have no note field
	}
	return in
}

func (in Intent) validate() error {
	switch {
	case in.TenantID == "", in.TenantFP == "", in.ConversationID == "", in.AWB == "":
		return fmt.Errorf("%w: tenant, conversation and awb are required", ErrInvalidIntent)
	case !in.Action.Valid():
		return fmt.Errorf("%w: unknown action %q", ErrInvalidIntent, in.Action)
	case in.Payload == nil:
		return fmt.Errorf("%w: payload is required", ErrInvalidIntent)
	case in.Payload.Action() != in.Action:
		return fmt.Errorf("%w: payload is for %s, action is %s", ErrInvalidIntent, in.Payload.Action(), in.Action)
	case in.Revision < 0:
		return fmt.Errorf("%w: negative revision", ErrInvalidIntent)
	}
	return in.Payload.validate()
}

// CanonicalPayload is the payload as JSON with sorted keys and normalized
// strings. Nil payload → "{}".
func CanonicalPayload(p Payload) []byte {
	if p == nil {
		return []byte("{}")
	}
	b, err := json.Marshal(p.normalize())
	if err != nil {
		return []byte("{}")
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return b
	}
	out, err := json.Marshal(v) // maps marshal with sorted keys
	if err != nil {
		return b
	}
	return out
}

// ConfirmHash identifies a confirmed outcome: the engine stores it when the
// customer says "yes" to the read-back, and passes it in ExecOpts. Execute
// refuses any intent whose payload does not hash to it (no confirm, no
// write).
func ConfirmHash(p Payload) string {
	if p == nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte(string(p.Action())+"|"), CanonicalPayload(p)...))
	return hex.EncodeToString(sum[:16])
}

// Key is the idempotency key:
// "ndr-" + first 32 hex of sha256(tenantFP|awb|ndr_id|action|canonical_payload|revision).
func (in Intent) Key() string { return IdempotencyKey(in) }

// IdempotencyKey computes in's key (see Intent.Key).
func IdempotencyKey(in Intent) string {
	in = in.normalized()
	parts := []string{in.TenantFP, in.AWB, in.NDRID, string(in.Action), string(CanonicalPayload(in.Payload)), strconv.Itoa(in.Revision)}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return "ndr-" + hex.EncodeToString(sum[:])[:32]
}

// IntentID is the short, stable id derived from the key (12 hex chars).
func IntentID(key string) string {
	id := strings.TrimPrefix(key, "ndr-")
	if len(id) > 12 {
		id = id[:12]
	}
	return id
}

// NoteTagPrefix marks every write the agent made in TMS timeline details.
const NoteTagPrefix = "ndr-agent:"

// NoteTag is "ndr-agent:<intent id>". It goes into the reattempt note and
// the RTO reason, so read-back can find this exact write in the timeline.
func NoteTag(key string) string { return NoteTagPrefix + IntentID(key) }

// NoteTag returns the intent's note tag.
func (in Intent) NoteTag() string { return NoteTag(in.Key()) }

// wireKey is the Idempotency-Key actually sent. Generation 0 is the intent
// key; a later generation is used only after the TMS answered the intent key
// with a cached body for some other write AND read-back proved ours did not
// land (the sandbox caches by key alone, so that key can never apply).
func wireKey(key string, generation int) string {
	if generation <= 0 {
		return key
	}
	sum := sha256.Sum256([]byte(key + "|g" + strconv.Itoa(generation)))
	return "ndr-" + hex.EncodeToString(sum[:])[:32]
}

// noteSep separates the tag from the courier's instruction.
const noteSep = " | "

// wireNote is the reattempt note: the tag first (read-back looks for it, and
// the TMS cuts long notes at the end), then the instruction.
func wireNote(tag, courierNote string) string {
	if courierNote == "" {
		return tag
	}
	return tag + noteSep + courierNote
}

// wireReason is the RTO reason: like wireNote, or the tag and the machine
// code for a write recorded without an instruction.
func wireReason(tag, courierNote string, p RTOPayload) string {
	if courierNote == "" && p.Reason != "" {
		return tag + " " + p.Reason
	}
	return wireNote(tag, courierNote)
}

// DecodePayload rebuilds a typed payload from its stored JSON.
func DecodePayload(action Action, raw []byte) (Payload, error) {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	var (
		p   Payload
		err error
	)
	switch action {
	case ActionReattempt:
		var v ReattemptPayload
		err = json.Unmarshal(raw, &v)
		p = v
	case ActionAddressUpdate:
		var v AddressPayload
		err = json.Unmarshal(raw, &v)
		p = v
	case ActionPrepaid:
		p = PrepaidPayload{}
	case ActionRTO:
		var v RTOPayload
		err = json.Unmarshal(raw, &v)
		p = v
	case ActionOptOut:
		p = OptOutPayload{}
	default:
		return nil, fmt.Errorf("%w: unknown action %q", ErrInvalidIntent, action)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: decode %s payload: %v", ErrInvalidIntent, action, err)
	}
	return p, nil
}

// maskedPayload is what goes into timeline events and logs: never the
// address line or landmark (only city/pincode), never a phone or name.
func maskedPayload(p Payload) map[string]any {
	switch v := p.(type) {
	case ReattemptPayload:
		return map[string]any{"date": v.Date, "slot": v.Slot}
	case AddressPayload:
		return map[string]any{"city": v.City, "pincode": v.Pincode, "has_landmark": v.Landmark != ""}
	case RTOPayload:
		return map[string]any{"reason": v.Reason}
	}
	return map[string]any{}
}
