package tms

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Sentinels for errors.Is. Every typed error below matches exactly one.
var (
	// ErrValidation: 400/422, the request was rejected and nothing applied.
	// errors.As into *ValidationError for the code.
	ErrValidation = errors.New("tms: validation error")
	// ErrOptedOut: 409 OPTED_OUT. Terminal: never retry, suppress the AWB.
	ErrOptedOut = errors.New("tms: customer opted out")
	// ErrNotFound: 404, or an ?awb= lookup with no data.
	ErrNotFound = errors.New("tms: not found")
	// ErrUnauthorized: 401, bad or missing API key.
	ErrUnauthorized = errors.New("tms: unauthorized")
	// ErrRateLimited: 429 that could not be absorbed within the deadline.
	ErrRateLimited = errors.New("tms: rate limited")
	// ErrTransient: 5xx, timeout or network failure on a call that is safe
	// to repeat later (reads, or writes that were provably not applied).
	ErrTransient = errors.New("tms: transient failure")
	// ErrAmbiguous: a WRITE whose outcome is unknown. Read back first.
	ErrAmbiguous = errors.New("tms: write outcome unknown")
	// ErrCircuitOpen: the per-key breaker is open; the call was not sent.
	ErrCircuitOpen = errors.New("tms: circuit open")
	// ErrMissingIdempotencyKey: a write without a key. Programming error;
	// the request is never sent.
	ErrMissingIdempotencyKey = errors.New("tms: write requires an idempotency key")
	// ErrClosed: the client was closed.
	ErrClosed = errors.New("tms: client closed")
)

// Validation codes the sandbox returns (422).
const (
	CodeBadDate        = "BAD_DATE"
	CodeBadSlot        = "BAD_SLOT"
	CodeBadPincode     = "BAD_PINCODE"
	CodeNotServiceable = "NOT_SERVICEABLE"
	CodeOptedOut       = "OPTED_OUT"
	CodeNotFound       = "NOT_FOUND"
	CodeUnauthorized   = "UNAUTHORIZED"
)

// ValidationError is a 400/422. Code is BAD_DATE, BAD_SLOT, BAD_PINCODE,
// NOT_SERVICEABLE or whatever else the TMS sends.
type ValidationError struct {
	Status  int
	Code    string
	Message string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("tms: %d %s: %s", e.Status, e.Code, e.Message)
}

// Is matches ErrValidation.
func (e *ValidationError) Is(target error) bool { return target == ErrValidation }

var dateWindowRE = regexp.MustCompile(`(\d{4}-\d{2}-\d{2}) and (\d{4}-\d{2}-\d{2})`)

// DateWindow parses the window out of a BAD_DATE message
// ("date must be between 2026-12-22 and 2026-12-25").
func (e *ValidationError) DateWindow() (from, to string, ok bool) {
	if e.Code != CodeBadDate {
		return "", "", false
	}
	m := dateWindowRE.FindStringSubmatch(e.Message)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// APIError is a definitive non-validation 4xx (401, 404, 409, other).
// It matches ErrUnauthorized, ErrNotFound or ErrOptedOut by status/code.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("tms: %d %s: %s", e.Status, e.Code, e.Message)
}

// Is matches the sentinel for this status.
func (e *APIError) Is(target error) bool {
	switch target {
	case ErrUnauthorized:
		return e.Status == http.StatusUnauthorized
	case ErrNotFound:
		return e.Status == http.StatusNotFound
	case ErrOptedOut:
		return e.Code == CodeOptedOut
	}
	return false
}

// RateLimitedError is a 429 the client gave up on (the wait would have
// passed the deadline, or attempts ran out). Nothing was applied.
type RateLimitedError struct {
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("tms: rate limited (retry after %s)", e.RetryAfter)
}

// Is matches ErrRateLimited.
func (e *RateLimitedError) Is(target error) bool { return target == ErrRateLimited }

// TransientError is a 5xx / timeout / network error on a call that can be
// repeated later. Status is 0 for network errors.
type TransientError struct {
	Status int
	Cause  error
}

func (e *TransientError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("tms: transient %d: %v", e.Status, e.Cause)
	}
	return fmt.Sprintf("tms: transient: %v", e.Cause)
}

// Is matches ErrTransient.
func (e *TransientError) Is(target error) bool { return target == ErrTransient }

// Unwrap returns the cause (so context.DeadlineExceeded is visible).
func (e *TransientError) Unwrap() error { return e.Cause }

// AmbiguousError is a write that may or may not have been applied: an
// attempt timed out, the connection reset, the response was lost or a 5xx
// came back, and no later attempt with the same key settled it. The ledger
// must read the shipment back and, if needed, retry with IdempotencyKey.
type AmbiguousError struct {
	IdempotencyKey string
	Attempts       int
	Cause          error // last failure
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("tms: write outcome unknown after %d attempt(s) (key %s): %v",
		e.Attempts, e.IdempotencyKey, e.Cause)
}

// Is matches ErrAmbiguous.
func (e *AmbiguousError) Is(target error) bool { return target == ErrAmbiguous }

// Unwrap returns the last cause.
func (e *AmbiguousError) Unwrap() error { return e.Cause }

// errorBody is the TMS error JSON: {"error":{"code","message"}}.
type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// ParseError maps a non-2xx response to a typed error. body may be empty or
// not JSON; the status decides the class, the body fills in the details.
func ParseError(status int, header http.Header, body []byte) error {
	var eb errorBody
	_ = json.Unmarshal(body, &eb)
	code, msg := eb.Error.Code, eb.Error.Message
	if msg == "" {
		msg = strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200]
		}
	}
	switch {
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		if code == "" {
			code = "BAD_REQUEST"
		}
		return &ValidationError{Status: status, Code: code, Message: msg}
	case status == http.StatusTooManyRequests:
		return &RateLimitedError{RetryAfter: parseRetryAfter(header, time.Now())}
	case status >= 500:
		return &TransientError{Status: status, Cause: fmt.Errorf("%s %s", orDefault(code, http.StatusText(status)), msg)}
	default:
		if code == "" {
			switch status {
			case http.StatusUnauthorized:
				code = CodeUnauthorized
			case http.StatusNotFound:
				code = CodeNotFound
			default:
				code = http.StatusText(status)
			}
		}
		return &APIError{Status: status, Code: code, Message: msg}
	}
}

// parseRetryAfter reads Retry-After as seconds or an HTTP date. Missing or
// unparsable → 1s (the sandbox always sends it on 429).
func parseRetryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return time.Second
	}
	if s, err := strconv.ParseFloat(v, 64); err == nil && s >= 0 {
		return time.Duration(s * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
		return 0
	}
	return time.Second
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
