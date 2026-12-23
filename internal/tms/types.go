// Package tms is the integration layer for the Dellivery TMS sandbox
// (docs/PLANNING.md §1.1, §5.1): typed requests and responses, typed errors,
// a per-key priority-lane rate limiter, retries with jittered backoff, a
// circuit breaker, a pincode cache and an NDR paginator.
//
// Writes are only ever sent with an Idempotency-Key, and the same key is
// reused on every retry. A write whose outcome is unknown surfaces as
// *AmbiguousError so the write ledger can read back before deciding.
package tms

import (
	"strings"
	"time"
)

// Reason codes seen in the NDR feed.
const (
	ReasonCustomerNotReachable    = "CUSTOMER_NOT_REACHABLE"
	ReasonAddressIssue            = "ADDRESS_ISSUE"
	ReasonFutureDeliveryRequested = "FUTURE_DELIVERY_REQUESTED"
	ReasonCustomerRefused         = "CUSTOMER_REFUSED"
	ReasonCODNotReady             = "COD_NOT_READY"
)

// ReasonCodes lists every known reason code.
var ReasonCodes = []string{
	ReasonCustomerNotReachable, ReasonAddressIssue, ReasonFutureDeliveryRequested,
	ReasonCustomerRefused, ReasonCODNotReady,
}

// Reattempt slots (the only values the TMS accepts).
const (
	SlotMorning   = "morning"
	SlotAfternoon = "afternoon"
	SlotEvening   = "evening"
)

// Slots lists the valid reattempt slots.
var Slots = []string{SlotMorning, SlotAfternoon, SlotEvening}

// ValidSlot reports whether s is an accepted slot.
func ValidSlot(s string) bool {
	for _, v := range Slots {
		if s == v {
			return true
		}
	}
	return false
}

// Shipment statuses (Shipment.Status, WriteResult.Status).
const (
	StatusNDR                = "NDR"
	StatusReattemptScheduled = "REATTEMPT_SCHEDULED"
	StatusRTOConfirmed       = "RTO_CONFIRMED"
)

// NDR feed statuses (the ?status= filter and NDR.Status on ?awb= lookups).
const (
	NDRStatusOpen   = "open"
	NDRStatusClosed = "closed"
)

// Timeline events. DELIVERY_FAILED, REATTEMPT_SCHEDULED and RTO_CONFIRMED
// were observed on the sandbox; PAYMENT_LINK_SENT is from PLANNING §1.1.
// ADDRESS_UPDATED and OPTED_OUT are what tmsfake emits and are NOT verified
// against the sandbox: treat unknown events as opaque strings.
const (
	EventDeliveryFailed     = "DELIVERY_FAILED"
	EventReattemptScheduled = "REATTEMPT_SCHEDULED"
	EventRTOConfirmed       = "RTO_CONFIRMED"
	EventPaymentLinkSent    = "PAYMENT_LINK_SENT"
	EventAddressUpdated     = "ADDRESS_UPDATED"
	EventOptedOut           = "OPTED_OUT"
	// EventDelivered has not been observed: the sandbox never delivers
	// anything. It is our assumption about the real TMS (internal/outcomes).
	EventDelivered = "DELIVERED"
)

// Payment modes.
const (
	PaymentCOD            = "COD"
	PaymentPrepaidPending = "PREPAID_PENDING"
)

// Customer is the NDR's customer block. Name and phone are PII: never log
// them (internal/safety masks them).
type Customer struct {
	Name              string  `json:"name"`
	Phone             string  `json:"phone"`
	PreferredLanguage *string `json:"preferred_language"`
}

// Address is a delivery address. Landmark is absent on seeded shipments and
// explicitly null after an address write without one.
type Address struct {
	Line1    string  `json:"line1"`
	Landmark *string `json:"landmark,omitempty"`
	City     string  `json:"city"`
	Pincode  string  `json:"pincode"`
}

// Item is one line item.
type Item struct {
	SKU  string `json:"sku"`
	Name string `json:"name"`
	Qty  int    `json:"qty"`
}

// NDR is one non-delivery report from GET /v1/ndr.
type NDR struct {
	NDRID         string    `json:"ndr_id"`
	AWB           string    `json:"awb"`
	Brand         string    `json:"brand"`
	ReasonCode    string    `json:"reason_code"`
	CourierRemark string    `json:"courier_remark"`
	AttemptNo     int       `json:"attempt_no"`
	AttemptedAt   time.Time `json:"attempted_at"`
	PaymentMode   string    `json:"payment_mode"`
	CODAmount     int       `json:"cod_amount"`
	Customer      Customer  `json:"customer"`
	Address       Address   `json:"address"`
	Items         []Item    `json:"items"`
	// Status is "open" or "closed". The sandbox only sets it on ?awb=
	// lookups; list pages omit it.
	Status string `json:"status,omitempty"`
}

// NDRPage is one page of GET /v1/ndr.
type NDRPage struct {
	Data     []NDR `json:"data"`
	Page     int   `json:"page"`
	PerPage  int   `json:"per_page"`
	Total    int   `json:"total"`
	NextPage *int  `json:"next_page"`
}

// NextAttempt is the scheduled reattempt.
type NextAttempt struct {
	Date string `json:"date"` // YYYY-MM-DD (IST)
	Slot string `json:"slot"`
}

// TimelineEvent is one shipment timeline entry. Detail for a reattempt is
// "<date> <slot>: <note>", for RTO the reason, for DELIVERY_FAILED the
// reason code.
type TimelineEvent struct {
	At     time.Time `json:"at"`
	Event  string    `json:"event"`
	Detail string    `json:"detail"`
}

// Shipment is GET /v1/shipments/{awb}: the read-back source of truth.
type Shipment struct {
	AWB         string          `json:"awb"`
	Brand       string          `json:"brand"`
	Status      string          `json:"status"`
	PaymentMode string          `json:"payment_mode"`
	CODAmount   int             `json:"cod_amount"`
	Address     Address         `json:"address"`
	NextAttempt *NextAttempt    `json:"next_attempt"`
	OptedOut    bool            `json:"opted_out"`
	PaymentLink *string         `json:"payment_link,omitempty"`
	Timeline    []TimelineEvent `json:"timeline"`
}

// CountEvents returns how many timeline entries have the given event.
func (s Shipment) CountEvents(event string) int {
	n := 0
	for _, e := range s.Timeline {
		if e.Event == event {
			n++
		}
	}
	return n
}

// FindEvent returns the first timeline entry with the given event whose
// detail contains substr (e.g. the ledger's "ndr-agent:<intent_id>" tag).
func (s Shipment) FindEvent(event, substr string) (TimelineEvent, bool) {
	for _, e := range s.Timeline {
		if e.Event == event && strings.Contains(e.Detail, substr) {
			return e, true
		}
	}
	return TimelineEvent{}, false
}

// WriteResult is the body every shipment write returns. It is shipment-like
// but has no brand, cod_amount or timeline. For a reused Idempotency-Key it
// is the FIRST response for that key, possibly for a different body or even
// a different AWB: always verify it against the intent.
type WriteResult struct {
	AWB         string       `json:"awb"`
	Status      string       `json:"status"`
	PaymentMode string       `json:"payment_mode"`
	Address     Address      `json:"address"`
	NextAttempt *NextAttempt `json:"next_attempt"`
	OptedOut    bool         `json:"opted_out"`
	PaymentLink *string      `json:"payment_link"`
}

// PincodeResult is GET /v1/pincodes/{pincode}.
type PincodeResult struct {
	Pincode     string `json:"pincode"`
	Valid       bool   `json:"valid"`
	Serviceable bool   `json:"serviceable"`
}

// ReattemptReq is the body of POST /v1/shipments/{awb}/reattempt.
type ReattemptReq struct {
	Date string `json:"date"` // YYYY-MM-DD, today..today+3 IST, not Sunday
	Slot string `json:"slot"`
	Note string `json:"note,omitempty"` // appears in timeline detail, silently cut at 200 characters
}

// AddressReq is the body of POST /v1/shipments/{awb}/address.
type AddressReq struct {
	Line1    string  `json:"line1"`
	Landmark *string `json:"landmark,omitempty"`
	City     string  `json:"city"`
	Pincode  string  `json:"pincode"`
}

// RTOReq is the body of POST /v1/shipments/{awb}/rto.
type RTOReq struct {
	Reason string `json:"reason"` // appears in timeline detail, silently cut at 200 characters
}

// SandboxNDRReq is the body of POST /v1/sandbox/ndr.
type SandboxNDRReq struct {
	ReasonCode   string `json:"reason_code"`
	Language     string `json:"language"`
	CustomerName string `json:"customer_name"`
}

// Tenant is the result of POST /v1/sandbox/tenants. APIKey is a secret.
type Tenant struct {
	TenantID  string `json:"tenant_id"`
	APIKey    string `json:"api_key"`
	NDREvents int    `json:"ndr_events"`
}

// WebhookRegistration is the body POST /v1/webhooks returns.
type WebhookRegistration struct {
	URL string `json:"url"`
}
