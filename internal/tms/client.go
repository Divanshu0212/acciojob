package tms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Divanshu0212/acciojob/internal/clock"
)

// Limiter defaults: 80% of the sandbox's 30 req/min/key.
const (
	DefaultRPM        = 24
	DefaultBurst      = 3
	DefaultPincodeTTL = 24 * time.Hour
	maxBodyBytes      = 8 << 20
)

// CallRecord is one HTTP attempt, for the tms_calls log and the Resilience
// page. It never carries the API key or any request/response body.
//
// KeyFP and TenantID are stamped by the client, so one Observer shared by a
// whole Registry can attribute every call to its key.
type CallRecord struct {
	Method         string
	Path           string // includes the query string
	Lane           Lane
	Status         int // 0: no response (network error, circuit open, cancelled)
	Latency        time.Duration
	Attempt        int // 1-based
	IdempotencyKey string
	Err            string
	// KeyFP is KeyFingerprint(apiKey) (first 8 hex of sha256), never the key.
	KeyFP string
	// TenantID is our tenants.id for the key, "" if the client was not told
	// (WithTenantID, Client.SetTenantID, Registry.GetForTenant).
	TenantID string
}

// Observer receives every attempt. It must be fast and non-blocking.
type Observer interface {
	OnCall(CallRecord)
}

// ObserverFunc adapts a function to Observer.
type ObserverFunc func(CallRecord)

// OnCall calls f.
func (f ObserverFunc) OnCall(r CallRecord) { f(r) }

type nopObserver struct{}

func (nopObserver) OnCall(CallRecord) {}

// Option configures a Client.
type Option func(*options)

type options struct {
	hc         *http.Client
	rpm, burst int
	clock      clock.Clock
	retry      RetryPolicy
	observer   Observer
	breaker    BreakerSettings
	pincodeTTL time.Duration
	seed       uint64
	// retryAmbiguous: re-send a write with the same key after an outcome
	// that may have applied (default true; see RetryAmbiguousWrites).
	retryAmbiguous bool
	tenantID       string
}

// WithHTTPClient sets the transport (default: a client with no global
// timeout; per-attempt timeouts come from the RetryPolicy).
func WithHTTPClient(hc *http.Client) Option { return func(o *options) { o.hc = hc } }

// WithRPM sets the token-bucket rate (requests/minute, default 24).
func WithRPM(rpm int) Option { return func(o *options) { o.rpm = rpm } }

// WithBurst sets the bucket size (default 3).
func WithBurst(b int) Option { return func(o *options) { o.burst = b } }

// WithClock sets the clock used for the pincode cache TTL.
func WithClock(c clock.Clock) Option { return func(o *options) { o.clock = c } }

// WithRetryPolicy replaces the retry policy (zero fields take defaults).
func WithRetryPolicy(p RetryPolicy) Option { return func(o *options) { o.retry = p } }

// WithObserver sets the per-attempt observer.
func WithObserver(obs Observer) Option { return func(o *options) { o.observer = obs } }

// WithBreaker configures the circuit breaker.
func WithBreaker(s BreakerSettings) Option { return func(o *options) { o.breaker = s } }

// WithPincodeTTL sets the pincode cache TTL (default 24h).
func WithPincodeTTL(d time.Duration) Option { return func(o *options) { o.pincodeTTL = d } }

// WithJitterSeed makes backoff jitter deterministic (tests).
func WithJitterSeed(seed uint64) Option { return func(o *options) { o.seed = seed } }

// RetryAmbiguousWrites sets the client-wide default for shipment writes
// whose attempt may have applied (5xx, timeout, reset after the request was
// written). true (the default) re-sends with the same Idempotency-Key, which
// is safe only if the TMS honours keys for that write; false returns
// *AmbiguousError on the first such outcome so the caller can read back
// first. Override per call with WithAmbiguousWriteRetry. See retry.go for
// the full classification.
func RetryAmbiguousWrites(retry bool) Option { return func(o *options) { o.retryAmbiguous = retry } }

// WithTenantID stamps tenantID on every CallRecord (our tenants.id, not a
// secret). Prefer Registry.GetForTenant when clients come from a Registry.
func WithTenantID(tenantID string) Option { return func(o *options) { o.tenantID = tenantID } }

// ClientStats is a snapshot for the Resilience page.
type ClientStats struct {
	KeyFingerprint      string
	Lanes               LaneStats
	Breaker             BreakerState
	ConsecutiveFailures uint32
	Attempts            uint64 // HTTP attempts sent
	Retries             uint64 // attempts beyond the first
	RateLimited         uint64 // 429s received
	Ambiguous           uint64 // writes returned as ErrAmbiguous
	PincodeCacheSize    int
}

// Client talks to the TMS with one API key. Safe for concurrent use; create
// one per key (see Registry) so the limiter and breaker are per key.
type Client struct {
	base     string
	apiKey   string
	fp       string
	hc       *http.Client
	clock    clock.Clock
	retry    RetryPolicy
	observer Observer
	lanes    *dispatcher
	breaker  *breaker
	jitter   *jitterSource

	retryAmbiguous bool
	tenantID       atomic.Pointer[string]

	pinMu  sync.Mutex
	pinTTL time.Duration
	pins   map[string]pinEntry

	attempts, retries, rateLimited, ambiguous atomic.Uint64
}

type pinEntry struct {
	res PincodeResult
	exp time.Time
}

// New creates a client and starts its dispatcher goroutine. Call Close
// when done.
func New(baseURL, apiKey string, opts ...Option) *Client {
	o := options{rpm: DefaultRPM, burst: DefaultBurst, clock: clock.Real{}, retry: DefaultRetryPolicy(),
		observer: nopObserver{}, pincodeTTL: DefaultPincodeTTL, seed: uint64(time.Now().UnixNano()), retryAmbiguous: true}
	for _, opt := range opts {
		opt(&o)
	}
	if o.hc == nil {
		o.hc = &http.Client{}
	}
	if o.observer == nil {
		o.observer = nopObserver{}
	}
	fp := KeyFingerprint(apiKey)
	c := &Client{
		base:     strings.TrimRight(baseURL, "/"),
		apiKey:   apiKey,
		fp:       fp,
		hc:       o.hc,
		clock:    o.clock,
		retry:    o.retry.normalized(),
		observer: o.observer,
		lanes:    newDispatcher(o.rpm, o.burst),
		breaker:  newBreaker("tms-"+fp, o.breaker, nil),
		jitter:   newJitterSource(o.seed),
		pinTTL:   o.pincodeTTL,
		pins:     map[string]pinEntry{},

		retryAmbiguous: o.retryAmbiguous,
	}
	c.SetTenantID(o.tenantID)
	return c
}

// SetTenantID sets the tenant id stamped on later CallRecords ("" clears).
func (c *Client) SetTenantID(tenantID string) {
	if tenantID == "" {
		c.tenantID.Store(nil)
		return
	}
	c.tenantID.Store(&tenantID)
}

// TenantID returns the tenant id stamped on CallRecords ("" if unknown).
func (c *Client) TenantID() string {
	if p := c.tenantID.Load(); p != nil {
		return *p
	}
	return ""
}

// Close stops the dispatcher; waiting and future calls fail with ErrClosed.
func (c *Client) Close() { c.lanes.close() }

// Fingerprint is KeyFingerprint(apiKey): safe to log.
func (c *Client) Fingerprint() string { return c.fp }

// BreakerState reports the circuit breaker state.
func (c *Client) BreakerState() BreakerState { return c.breaker.state() }

// Stats returns a snapshot of limiter, breaker and counters.
func (c *Client) Stats() ClientStats {
	c.pinMu.Lock()
	n := len(c.pins)
	c.pinMu.Unlock()
	return ClientStats{
		KeyFingerprint:      c.fp,
		Lanes:               c.lanes.stats(),
		Breaker:             c.breaker.state(),
		ConsecutiveFailures: c.breaker.counts().ConsecutiveFailures,
		Attempts:            c.attempts.Load(),
		Retries:             c.retries.Load(),
		RateLimited:         c.rateLimited.Load(),
		Ambiguous:           c.ambiguous.Load(),
		PincodeCacheSize:    n,
	}
}

// ---- reads ----

// ListNDR fetches one page of the NDR feed. status is "open", "closed" or ""
// (TMS default).
func (c *Client) ListNDR(ctx context.Context, lane Lane, status string, page, perPage int) (NDRPage, error) {
	q := url.Values{}
	if status != "" {
		q.Set("status", status)
	}
	if page > 0 {
		q.Set("page", strconv.Itoa(page))
	}
	if perPage > 0 {
		q.Set("per_page", strconv.Itoa(perPage))
	}
	var out NDRPage
	err := c.do(ctx, call{method: http.MethodGet, path: "/v1/ndr?" + q.Encode(), lane: lane, out: &out})
	return out, err
}

// GetNDRByAWB looks one NDR up with ?awb= (the only read that has reason,
// customer and language). Status is set ("open"/"closed"). ErrNotFound if
// the TMS returns no data.
func (c *Client) GetNDRByAWB(ctx context.Context, lane Lane, awb string) (NDR, error) {
	var out NDRPage
	q := url.Values{"awb": {awb}}
	if err := c.do(ctx, call{method: http.MethodGet, path: "/v1/ndr?" + q.Encode(), lane: lane, out: &out}); err != nil {
		return NDR{}, err
	}
	for _, n := range out.Data {
		if n.AWB == awb {
			return n, nil
		}
	}
	return NDR{}, &APIError{Status: http.StatusNotFound, Code: CodeNotFound, Message: "no NDR for awb"}
}

// GetShipment reads the shipment, its status and timeline.
func (c *Client) GetShipment(ctx context.Context, lane Lane, awb string) (Shipment, error) {
	var out Shipment
	err := c.do(ctx, call{method: http.MethodGet, path: shipmentPath(awb, ""), lane: lane, out: &out})
	return out, err
}

// Pincode checks serviceability. Results are cached per client for the TTL;
// strings that are not 6 digits are answered locally as invalid (the TMS
// answers the same, valid:false) without spending a request.
func (c *Client) Pincode(ctx context.Context, lane Lane, pincode string) (PincodeResult, error) {
	pincode = strings.TrimSpace(pincode)
	if !sixDigits(pincode) {
		return PincodeResult{Pincode: pincode}, nil
	}
	now := c.clock.Now()
	c.pinMu.Lock()
	if e, ok := c.pins[pincode]; ok && now.Before(e.exp) {
		c.pinMu.Unlock()
		return e.res, nil
	}
	c.pinMu.Unlock()

	var out PincodeResult
	if err := c.do(ctx, call{method: http.MethodGet, path: "/v1/pincodes/" + url.PathEscape(pincode), lane: lane, out: &out}); err != nil {
		return PincodeResult{}, err
	}
	c.pinMu.Lock()
	c.pins[pincode] = pinEntry{res: out, exp: c.clock.Now().Add(c.pinTTL)}
	c.pinMu.Unlock()
	return out, nil
}

func sixDigits(s string) bool {
	if len(s) != 6 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ---- shipment writes (idempotency key mandatory) ----

// Reattempt schedules a reattempt. Put "ndr-agent:<intent_id>" in req.Note
// so read-back can find this exact write in the timeline.
func (c *Client) Reattempt(ctx context.Context, lane Lane, awb string, req ReattemptReq, idemKey string) (WriteResult, error) {
	return c.write(ctx, lane, shipmentPath(awb, "reattempt"), req, idemKey)
}

// UpdateAddress replaces the delivery address (the NDR stays open).
func (c *Client) UpdateAddress(ctx context.Context, lane Lane, awb string, req AddressReq, idemKey string) (WriteResult, error) {
	return c.write(ctx, lane, shipmentPath(awb, "address"), req, idemKey)
}

// SwitchPrepaid switches to prepaid: PREPAID_PENDING plus a payment_link
// (the NDR stays open).
func (c *Client) SwitchPrepaid(ctx context.Context, lane Lane, awb string, idemKey string) (WriteResult, error) {
	return c.write(ctx, lane, shipmentPath(awb, "payment-mode"), map[string]string{"mode": "prepaid"}, idemKey)
}

// ConfirmRTO returns the shipment to origin. Put "ndr-agent:<intent_id>" in
// req.Reason. NOTE: the TMS still accepts a reattempt afterwards.
func (c *Client) ConfirmRTO(ctx context.Context, lane Lane, awb string, req RTOReq, idemKey string) (WriteResult, error) {
	return c.write(ctx, lane, shipmentPath(awb, "rto"), req, idemKey)
}

// OptOut marks the customer opted out; every later write returns 409.
func (c *Client) OptOut(ctx context.Context, lane Lane, awb string, idemKey string) (WriteResult, error) {
	return c.write(ctx, lane, shipmentPath(awb, "opt-out"), struct{}{}, idemKey)
}

func (c *Client) write(ctx context.Context, lane Lane, path string, body any, idemKey string) (WriteResult, error) {
	var out WriteResult
	err := c.do(ctx, call{method: http.MethodPost, path: path, lane: lane, body: body, idemKey: idemKey, write: true, out: &out})
	return out, err
}

// ---- other endpoints ----

// RegisterWebhook registers url for ndr.created events.
func (c *Client) RegisterWebhook(ctx context.Context, lane Lane, hookURL string) error {
	var out WebhookRegistration
	return c.do(ctx, call{method: http.MethodPost, path: "/v1/webhooks", lane: lane, body: map[string]string{"url": hookURL}, out: &out})
}

// CreateSandboxNDR creates a fresh NDR (eval/testing). Retried on transient
// failures: a duplicate sandbox NDR is harmless, the caller uses the one
// returned.
func (c *Client) CreateSandboxNDR(ctx context.Context, lane Lane, req SandboxNDRReq) (NDR, error) {
	var out NDR
	err := c.do(ctx, call{method: http.MethodPost, path: "/v1/sandbox/ndr", lane: lane, body: req, out: &out})
	return out, err
}

// CreateTenant creates a sandbox tenant (own isolated copy of the 2,000
// NDRs). It is not rate-limited per key and retries 5xx up to 3 times.
func CreateTenant(ctx context.Context, baseURL, name string) (Tenant, error) {
	payload, _ := json.Marshal(map[string]string{"name": name})
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/sandbox/tenants", bytes.NewReader(payload))
		if err != nil {
			return Tenant{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			lastErr = &TransientError{Cause: err}
		} else {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
			resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				var t Tenant
				if err := json.Unmarshal(b, &t); err != nil || t.APIKey == "" {
					return Tenant{}, fmt.Errorf("tms: decode tenant: %v", err)
				}
				return t, nil
			}
			lastErr = ParseError(resp.StatusCode, resp.Header, b)
			if classifyStatus(resp.StatusCode) == outcomeDefinitive {
				return Tenant{}, lastErr
			}
		}
		if !sleepCtx(ctx, time.Duration(attempt)*time.Second) {
			break
		}
	}
	return Tenant{}, lastErr
}

func shipmentPath(awb, action string) string {
	p := "/v1/shipments/" + url.PathEscape(awb)
	if action != "" {
		p += "/" + action
	}
	return p
}

// ---- core ----

type call struct {
	method  string
	path    string
	lane    Lane
	body    any
	idemKey string
	write   bool // shipment write: key required; unsure failures → ErrAmbiguous
	out     any
}

type attemptResult struct {
	status int
	header http.Header
	body   []byte
}

func (c *Client) do(ctx context.Context, cl call) error {
	if cl.write && strings.TrimSpace(cl.idemKey) == "" {
		return ErrMissingIdempotencyKey
	}
	var payload []byte
	if cl.body != nil {
		b, err := json.Marshal(cl.body) // marshalled once: identical bytes on every attempt
		if err != nil {
			return fmt.Errorf("tms: encode body: %w", err)
		}
		payload = b
	}

	retryAmbiguous := c.retryAmbiguous
	if v, ok := ambiguousRetryFrom(ctx); ok {
		retryAmbiguous = v
	}

	var (
		lastErr  error
		unsure   bool // some attempt may have been applied
		attempts int
	)
	for attempt := 1; attempt <= c.retry.MaxAttempts; attempt++ {
		// The breaker keeps background work off a failing TMS. A live turn
		// (P0) goes through: its customer is waiting, it has less time than
		// the breaker stays open, and the limiter and ctx still bound it.
		if cl.lane != P0 && c.breaker.state() == BreakerOpen {
			c.record(cl, attempt, 0, 0, ErrCircuitOpen)
			lastErr = ErrCircuitOpen
			break
		}
		if err := c.lanes.acquire(ctx, cl.lane); err != nil {
			if !errors.Is(err, ErrRateLimited) && !errors.Is(err, ErrClosed) {
				err = &TransientError{Cause: err}
			}
			lastErr = err
			break
		}
		attempts = attempt
		if attempt > 1 {
			c.retries.Add(1)
		}
		c.attempts.Add(1)

		start := time.Now()
		var wrote atomic.Bool // the request was fully written to the connection
		send := func() (*attemptResult, error) { return c.attempt(ctx, cl, payload, &wrote) }
		res, err := c.breaker.execute(send)
		if cl.lane == P0 && errors.Is(err, ErrCircuitOpen) { // rejected without sending
			res, err = send()
		}
		latency := time.Since(start)
		status := 0
		if res != nil {
			status = res.status
		}

		var (
			oc       outcome
			retryNow bool // skip the backoff sleep (429: the dispatcher pause waits)
		)
		var bf breakerFailure
		switch {
		case errors.Is(err, ErrCircuitOpen):
			c.record(cl, attempt, 0, latency, err)
			lastErr = err
			oc = outcomeFatal
		case errors.As(err, &bf):
			lastErr = bf.error
			if res != nil {
				oc = classifyStatus(res.status)
			} else {
				oc = classifyNetErr(bf.error)
				if oc == outcomeRetryUnsure && !wrote.Load() {
					// Failed before the request was fully written: the TMS
					// cannot have applied an incomplete request.
					oc = outcomeRetrySafe
				}
			}
			c.record(cl, attempt, status, latency, lastErr)
		case err != nil: // caller cancelled mid-attempt
			lastErr = &TransientError{Cause: err}
			oc = outcomeFatal
			if cl.write && wrote.Load() {
				unsure = true // the request may have reached the TMS
			}
			c.record(cl, attempt, status, latency, err)
		default:
			oc = classifyStatus(res.status)
			switch oc {
			case outcomeOK:
				if cl.out != nil && len(res.body) > 0 {
					if derr := json.Unmarshal(res.body, cl.out); derr != nil {
						lastErr = &TransientError{Status: res.status, Cause: fmt.Errorf("decode response: %w", derr)}
						oc = outcomeRetryUnsure // same key → cached body next time
						c.record(cl, attempt, status, latency, lastErr)
						break
					}
				}
				c.record(cl, attempt, status, latency, nil)
				return nil
			case outcomeRetrySafe: // 429
				c.rateLimited.Add(1)
				ra := parseRetryAfter(res.header, time.Now())
				c.lanes.pause(time.Now().Add(ra))
				lastErr = &RateLimitedError{RetryAfter: ra}
				retryNow = true
				c.record(cl, attempt, status, latency, lastErr)
			default: // definitive 4xx
				perr := ParseError(res.status, res.header, res.body)
				c.record(cl, attempt, status, latency, perr)
				return perr
			}
		}

		if oc == outcomeRetryUnsure && cl.write {
			unsure = true
			if !retryAmbiguous {
				break // let the caller read back before any re-send
			}
		}
		if oc == outcomeFatal || attempt == c.retry.MaxAttempts {
			break
		}
		if !retryNow && !sleepCtx(ctx, c.retry.backoff(attempt, c.jitter)) {
			break
		}
	}

	if cl.write && unsure {
		c.ambiguous.Add(1)
		return &AmbiguousError{IdempotencyKey: cl.idemKey, Attempts: attempts, Cause: lastErr}
	}
	if lastErr == nil {
		lastErr = &TransientError{Cause: errors.New("no attempt made")}
	}
	return lastErr
}

// attempt sends one request. HTTP responses come back as res; 5xx and
// transport failures are wrapped in breakerFailure so they count towards
// tripping. If the caller's ctx ended, the bare ctx error is returned.
func (c *Client) attempt(ctx context.Context, cl call, payload []byte, wrote *atomic.Bool) (*attemptResult, error) {
	actx, cancel := context.WithTimeout(ctx, c.retry.PerAttemptTimeout)
	defer cancel()
	actx = httptrace.WithClientTrace(actx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				wrote.Store(true)
			}
		},
	})
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(actx, cl.method, c.base+cl.path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
		// net/http treats a request with an Idempotency-Key header as
		// replayable and silently re-sends it when a reused connection dies,
		// which would hide an ambiguous outcome behind a later answer (e.g.
		// a 429 for a write that WAS applied). Without GetBody the transport
		// cannot replay: every re-send is one of our counted attempts.
		req.GetBody = nil
	}
	if cl.idemKey != "" {
		req.Header.Set("Idempotency-Key", cl.idemKey)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if cerr := callerCtxErr(ctx); cerr != nil {
			return nil, cerr
		}
		return nil, breakerFailure{&TransientError{Cause: scrubURL(err)}}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		if cerr := callerCtxErr(ctx); cerr != nil {
			return nil, cerr
		}
		return nil, breakerFailure{&TransientError{Status: resp.StatusCode, Cause: fmt.Errorf("read body: %w", err)}}
	}
	res := &attemptResult{status: resp.StatusCode, header: resp.Header, body: b}
	if resp.StatusCode >= 500 {
		return res, breakerFailure{ParseError(resp.StatusCode, resp.Header, b)}
	}
	return res, nil
}

// callerCtxErr reports the caller's ctx ending mid-attempt. A deadline is
// counted as a breaker failure (a TMS too slow for our turn budget is
// degraded); an explicit cancel says nothing about TMS health.
func callerCtxErr(ctx context.Context) error {
	switch err := ctx.Err(); {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return breakerFailure{&TransientError{Cause: err}}
	default:
		return err
	}
}

// scrubURL drops the base URL from *url.Error messages (keeps them short;
// the key is never in a URL anyway).
func scrubURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}

func (c *Client) record(cl call, attempt, status int, latency time.Duration, err error) {
	r := CallRecord{Method: cl.method, Path: cl.path, Lane: cl.lane, Status: status, Latency: latency,
		Attempt: attempt, IdempotencyKey: cl.idemKey, KeyFP: c.fp, TenantID: c.TenantID()}
	if err != nil {
		r.Err = err.Error()
	}
	c.observer.OnCall(r)
}
