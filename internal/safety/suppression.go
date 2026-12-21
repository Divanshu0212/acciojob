package safety

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
)

// NormalizePhone returns the last 10 digits of phone (Devanagari and Tamil
// digits are mapped to ASCII; "+91 90000-00001", "090000 00001" and
// "9000000001" all normalize to "9000000001"). Fewer than 10 digits are
// returned as they are.
func NormalizePhone(phone string) string {
	d := digitsOf(phone)
	if len(d) > 10 {
		d = d[len(d)-10:]
	}
	return d
}

// PhoneHash is hex(HMAC-SHA256(secret, NormalizePhone(phone))). It is the
// only phone identifier stored in the suppression list, so a dump of that
// table does not reveal numbers.
func PhoneHash(phone, secret string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(NormalizePhone(phone)))
	return hex.EncodeToString(m.Sum(nil))
}

// Suppressor answers whether a recipient has opted out. awb "" asks only
// about phone-wide suppression. Implementations: MemorySuppressor (tests,
// demos); a Postgres one over suppression_list comes with the store.
type Suppressor interface {
	IsSuppressed(ctx context.Context, phoneHash, awb string) (bool, error)
}

// Send-gate errors.
var (
	ErrSuppressed    = errors.New("safety: recipient opted out (suppressed)")
	ErrNoRecipient   = errors.New("safety: missing recipient phone hash")
	ErrNoSuppressor  = errors.New("safety: no suppressor configured")
	ErrSuppressCheck = errors.New("safety: suppression check failed")
)

// CanSend is the channel gateway's last check before any outbound message
// (replies, reminders, voice, ops replies). It returns nil only when the
// recipient is known not to be suppressed; every failure is fail-closed
// (a lookup error blocks the send). Match errors with errors.Is.
func CanSend(ctx context.Context, s Suppressor, phoneHash, awb string) error {
	if s == nil {
		return ErrNoSuppressor
	}
	if phoneHash == "" {
		return ErrNoRecipient
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrSuppressCheck, err)
	}
	sup, err := s.IsSuppressed(ctx, phoneHash, awb)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSuppressCheck, err)
	}
	if sup {
		return ErrSuppressed
	}
	return nil
}

type supKey struct{ phoneHash, awb string }

// MemorySuppressor is an in-memory Suppressor, safe for concurrent use.
type MemorySuppressor struct {
	mu sync.RWMutex
	m  map[supKey]struct{}
}

// NewMemorySuppressor returns an empty suppressor.
func NewMemorySuppressor() *MemorySuppressor {
	return &MemorySuppressor{m: map[supKey]struct{}{}}
}

// Suppress records an opt-out. awb "" suppresses every shipment for the
// phone (what STOP does: legal says never message them again); a non-empty
// awb suppresses only that shipment.
func (s *MemorySuppressor) Suppress(phoneHash, awb string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[supKey{phoneHash, awb}] = struct{}{}
}

// IsSuppressed implements Suppressor: true if the phone is suppressed
// phone-wide or for this awb.
func (s *MemorySuppressor) IsSuppressed(ctx context.Context, phoneHash, awb string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.m[supKey{phoneHash, ""}]; ok {
		return true, nil
	}
	if awb == "" {
		return false, nil
	}
	_, ok := s.m[supKey{phoneHash, awb}]
	return ok, nil
}

var _ Suppressor = (*MemorySuppressor)(nil)
