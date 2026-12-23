// Package tmsfake is an in-process Dellivery TMS that reproduces the
// sandbox semantics observed in docs/PLANNING.md §1.1 (and re-verified by
// cmd/probe, see internal/tms/testdata/fixtures), plus fault injection.
//
//	fake := tmsfake.New(tmsfake.Config{})
//	srv := httptest.NewServer(fake)
//	tenant := fake.NewTenant("t1")
//	fake.Chaos().Set(tmsfake.Faults{PLostResponse: 0.3})
//
// Semantics worth knowing (all observed on the sandbox):
//   - The idempotency cache is keyed by (API key, Idempotency-Key) only, not
//     by path: a reused key returns the FIRST response, even for a different
//     body or a different AWB. Only 2xx responses are cached.
//   - Writes without a key always apply (duplicate timeline events).
//   - Reattempt and RTO close the NDR; address and prepaid leave it open.
//   - Reattempt after RTO is accepted.
//   - Any write after opt-out → 409 OPTED_OUT.
package tmsfake

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Config configures a Fake. The zero value is usable.
type Config struct {
	// Clock drives the reattempt window, timestamps and seeding (default real).
	Clock clock.Clock
	// NDRsPerTenant is how many NDRs each new tenant gets (default 120).
	NDRsPerTenant int
	// RPM is the per-key limit, enforced with a token bucket of burst RPM on
	// wall-clock time (default 30, like the sandbox). Negative disables it.
	RPM int
	// UnserviceablePrefixes: pincodes starting with any of these are not
	// serviceable. nil → {"0", "9"}; an empty non-nil slice → none.
	UnserviceablePrefixes []string
	// Unserviceable lists extra unserviceable pincodes.
	Unserviceable []string
	// Seed makes generated data deterministic (default 1).
	Seed uint64
	// IdempotencyScopePath scopes the idempotency cache by path as well.
	// Default false = what the sandbox actually does.
	IdempotencyScopePath bool
	// IgnoreIdempotency makes the fake ignore Idempotency-Key entirely:
	// every write applies again and no response is cached. Models a TMS
	// that "sometimes loses the response to a write that succeeded" and does
	// not honour keys for it. Changeable at runtime with SetIgnoreIdempotency.
	IgnoreIdempotency bool
	// Faults is the initial chaos configuration.
	Faults Faults
}

// Fake is the fake TMS. It is an http.Handler.
type Fake struct {
	cfg     Config
	clock   clock.Clock
	chaos   *Chaos
	handler http.Handler

	mu      sync.Mutex
	tenants map[string]*tenant // by API key
	awbs    map[string]*tenant // AWB → owner
	nTenant int
	rng     *rand.Rand
}

type tenant struct {
	id, name, key, hex4 string
	ndrs                []*record
	byAWB               map[string]*record
	idem                map[string]cachedResp
	webhooks            []string
	lim                 *rate.Limiter
}

type record struct {
	ndr    tms.NDR // Status always empty here
	closed bool
	ship   tms.Shipment
}

type cachedResp struct {
	status int
	body   []byte
}

// New returns a Fake.
func New(cfg Config) *Fake {
	if cfg.Clock == nil {
		cfg.Clock = clock.Real{}
	}
	if cfg.NDRsPerTenant <= 0 {
		cfg.NDRsPerTenant = 120
	}
	if cfg.RPM == 0 {
		cfg.RPM = 30
	}
	if cfg.UnserviceablePrefixes == nil {
		cfg.UnserviceablePrefixes = []string{"0", "9"}
	}
	if cfg.Seed == 0 {
		cfg.Seed = 1
	}
	f := &Fake{
		cfg:     cfg,
		clock:   cfg.Clock,
		chaos:   NewChaos(cfg.Faults),
		tenants: map[string]*tenant{},
		awbs:    map[string]*tenant{},
		rng:     rand.New(rand.NewPCG(cfg.Seed, cfg.Seed*31+7)), //nolint:gosec // deterministic fake data
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", f.docs)
	mux.HandleFunc("POST /v1/sandbox/tenants", f.createTenant)
	mux.HandleFunc("GET /v1/ndr", f.auth(f.listNDR))
	mux.HandleFunc("GET /v1/shipments/{awb}", f.auth(f.getShipment))
	mux.HandleFunc("POST /v1/shipments/{awb}/{action}", f.auth(f.write))
	mux.HandleFunc("GET /v1/pincodes/{pincode}", f.auth(f.pincode))
	mux.HandleFunc("POST /v1/webhooks", f.auth(f.webhook))
	mux.HandleFunc("POST /v1/sandbox/ndr", f.auth(f.sandboxNDR))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "No such route")
	})
	f.handler = f.chaos.Wrap(mux)
	return f
}

// ServeHTTP implements http.Handler.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) { f.handler.ServeHTTP(w, r) }

// Chaos returns the fault injector (mutable at runtime).
func (f *Fake) Chaos() *Chaos { return f.chaos }

// NewTenant creates a tenant directly (no HTTP, never faulted).
func (f *Fake) NewTenant(name string) tms.Tenant {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.newTenantLocked(name)
	return tms.Tenant{TenantID: t.id, APIKey: t.key, NDREvents: len(t.ndrs)}
}

func (f *Fake) newTenantLocked(name string) *tenant {
	f.nTenant++
	h := sha256.Sum256(binary.BigEndian.AppendUint64([]byte(fmt.Sprintf("tenant-%d-", f.nTenant)), f.cfg.Seed))
	id := hex.EncodeToString(h[:4])
	keyBytes := make([]byte, 16)
	for i := range keyBytes {
		keyBytes[i] = byte(f.rng.UintN(256))
	}
	t := &tenant{
		id:    "t" + id,
		name:  name,
		key:   "sk_fake_" + hex.EncodeToString(keyBytes),
		hex4:  strings.ToUpper(id[:4]),
		byAWB: map[string]*record{},
		idem:  map[string]cachedResp{},
	}
	if f.cfg.RPM > 0 {
		t.lim = rate.NewLimiter(rate.Limit(float64(f.cfg.RPM)/60), f.cfg.RPM)
	}
	r := rand.New(rand.NewPCG(f.cfg.Seed, uint64(f.nTenant))) //nolint:gosec // deterministic fake data
	for _, n := range generate(r, t.hex4, f.cfg.NDRsPerTenant, f.clock.Now()) {
		f.addNDRLocked(t, n)
	}
	f.tenants[t.key] = t
	return t
}

func (f *Fake) addNDRLocked(t *tenant, n tms.NDR) *record {
	rec := &record{ndr: n, ship: tms.Shipment{
		AWB: n.AWB, Brand: n.Brand, Status: tms.StatusNDR, PaymentMode: n.PaymentMode,
		CODAmount: n.CODAmount, Address: n.Address,
		Timeline: []tms.TimelineEvent{{At: n.AttemptedAt, Event: tms.EventDeliveryFailed, Detail: n.ReasonCode}},
	}}
	t.ndrs = append(t.ndrs, rec)
	t.byAWB[n.AWB] = rec
	f.awbs[n.AWB] = t
	return rec
}

// SetIgnoreIdempotency toggles Config.IgnoreIdempotency at runtime.
func (f *Fake) SetIgnoreIdempotency(ignore bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg.IgnoreIdempotency = ignore
}

// ---- inspection helpers (tests) ----

// SetPaymentMode changes a shipment's payment mode outside the API, e.g. when
// the customer pays the link. What the sandbox calls a paid shipment has not
// been observed.
func (f *Fake) SetPaymentMode(awb, mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.awbs[awb]; ok {
		t.byAWB[awb].ship.PaymentMode = mode
	}
}

// CourierVisit records the result of the next delivery attempt, which the
// sandbox never does by itself: delivered, or failed with a reason code.
func (f *Fake) CourierVisit(awb string, delivered bool, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.awbs[awb]
	if !ok {
		return
	}
	s := &t.byAWB[awb].ship
	e := tms.TimelineEvent{At: f.clock.Now(), Event: tms.EventDelivered}
	s.Status, s.NextAttempt = tms.EventDelivered, nil
	if !delivered {
		e.Event, e.Detail = tms.EventDeliveryFailed, reason
		s.Status = tms.StatusNDR
	}
	s.Timeline = append(s.Timeline, e)
}

// Shipment returns the current shipment state for awb (any tenant).
func (f *Fake) Shipment(awb string) (tms.Shipment, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.awbs[awb]
	if !ok {
		return tms.Shipment{}, false
	}
	return copyShipment(t.byAWB[awb].ship), true
}

// Timeline returns awb's timeline (nil if unknown).
func (f *Fake) Timeline(awb string) []tms.TimelineEvent {
	s, _ := f.Shipment(awb)
	return s.Timeline
}

// CountEvents counts timeline entries of event for awb.
func (f *Fake) CountEvents(awb, event string) int {
	s, _ := f.Shipment(awb)
	return s.CountEvents(event)
}

// AWBs returns the tenant's AWBs in feed order.
func (f *Fake) AWBs(apiKey string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tenants[apiKey]
	if !ok {
		return nil
	}
	out := make([]string, len(t.ndrs))
	for i, r := range t.ndrs {
		out[i] = r.ndr.AWB
	}
	return out
}

// NDRClosed reports whether awb's NDR is closed.
func (f *Fake) NDRClosed(awb string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.awbs[awb]; ok {
		return t.byAWB[awb].closed
	}
	return false
}

// Webhooks returns the URLs registered by apiKey.
func (f *Fake) Webhooks(apiKey string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.tenants[apiKey]; ok {
		return append([]string(nil), t.webhooks...)
	}
	return nil
}

// Serviceable reports the fake's serviceability rule for a pincode.
func (f *Fake) Serviceable(pin string) bool {
	if !sixDigits(pin) {
		return false
	}
	for _, p := range f.cfg.Unserviceable {
		if p == pin {
			return false
		}
	}
	for _, p := range f.cfg.UnserviceablePrefixes {
		if strings.HasPrefix(pin, p) {
			return false
		}
	}
	return true
}

// ---- handlers ----

func (f *Fake) auth(h func(http.ResponseWriter, *http.Request, *tenant)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.mu.Lock()
		t := f.tenants[strings.TrimSpace(key)]
		f.mu.Unlock()
		if !ok || t == nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing or invalid API key")
			return
		}
		if t.lim != nil {
			now := time.Now()
			if !t.lim.AllowN(now, 1) {
				res := t.lim.ReserveN(now, 1)
				d := res.DelayFrom(now)
				res.CancelAt(now)
				secs := int((d + time.Second - 1) / time.Second)
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many requests")
				return
			}
		}
		h(w, r, t)
	}
}

func (f *Fake) docs(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "Dellivery TMS API (fake). See internal/tms/tmsfake.")
}

func (f *Fake) createTenant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	t := f.NewTenant(body.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"tenant_id": t.TenantID, "api_key": t.APIKey, "ndr_events": t.NDREvents})
}

func (f *Fake) listNDR(w http.ResponseWriter, r *http.Request, t *tenant) {
	q := r.URL.Query()
	f.mu.Lock()
	defer f.mu.Unlock()
	if awb := q.Get("awb"); awb != "" {
		page := tms.NDRPage{Data: []tms.NDR{}, Page: 1, PerPage: 1}
		if rec, ok := t.byAWB[awb]; ok {
			n := copyNDR(rec.ndr)
			n.Status = tms.NDRStatusOpen
			if rec.closed {
				n.Status = tms.NDRStatusClosed
			}
			page.Data = append(page.Data, n)
			page.Total = 1
		}
		writeJSON(w, http.StatusOK, page)
		return
	}
	wantClosed := q.Get("status") == tms.NDRStatusClosed
	pageNo := atoiDefault(q.Get("page"), 1)
	if pageNo < 1 {
		pageNo = 1
	}
	per := atoiDefault(q.Get("per_page"), 50)
	if per < 1 {
		per = 50
	}
	if per > 100 {
		per = 100
	}
	var matching []*record
	for _, rec := range t.ndrs {
		if rec.closed == wantClosed {
			matching = append(matching, rec)
		}
	}
	page := tms.NDRPage{Data: []tms.NDR{}, Page: pageNo, PerPage: per, Total: len(matching)}
	from := (pageNo - 1) * per
	for i := from; i < len(matching) && i < from+per; i++ {
		page.Data = append(page.Data, copyNDR(matching[i].ndr)) // list items carry no status
	}
	if from+per < len(matching) {
		next := pageNo + 1
		page.NextPage = &next
	}
	writeJSON(w, http.StatusOK, page)
}

func (f *Fake) getShipment(w http.ResponseWriter, r *http.Request, t *tenant) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := t.byAWB[r.PathValue("awb")]
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "No such shipment")
		return
	}
	writeJSON(w, http.StatusOK, rec.ship)
}

func (f *Fake) pincode(w http.ResponseWriter, r *http.Request, _ *tenant) {
	pin := r.PathValue("pincode")
	writeJSON(w, http.StatusOK, tms.PincodeResult{Pincode: pin, Valid: sixDigits(pin), Serviceable: f.Serviceable(pin)})
}

func (f *Fake) webhook(w http.ResponseWriter, r *http.Request, t *tenant) {
	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.URL == "" {
		writeError(w, http.StatusUnprocessableEntity, "BAD_URL", "url is required")
		return
	}
	f.mu.Lock()
	t.webhooks = append(t.webhooks, body.URL)
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"url": body.URL})
}

func (f *Fake) sandboxNDR(w http.ResponseWriter, r *http.Request, t *tenant) {
	var body tms.SandboxNDRReq
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid JSON")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	// Like the sandbox: a clone of the tenant's first row with the requested
	// reason/language/name. courier_remark is NOT changed to match the
	// reason (observed: ADDRESS_ISSUE + "Phone switched off").
	n := copyNDR(t.ndrs[0].ndr)
	id := strings.ToUpper(fmt.Sprintf("%08x", f.rng.Uint32()))
	n.AWB = "DLVS" + id
	n.NDRID = "NDRS" + strings.ToUpper(fmt.Sprintf("%08x", f.rng.Uint32()))
	if body.ReasonCode != "" {
		n.ReasonCode = body.ReasonCode
	}
	if body.Language != "" {
		n.Customer.PreferredLanguage = ptr(body.Language)
	}
	if body.CustomerName != "" {
		n.Customer.Name = body.CustomerName
	}
	n.AttemptedAt = f.clock.Now().UTC().Truncate(time.Millisecond)
	f.addNDRLocked(t, n)
	writeJSON(w, http.StatusCreated, n)
}

func (f *Fake) write(w http.ResponseWriter, r *http.Request, t *tenant) {
	awb, action := r.PathValue("awb"), r.PathValue("action")
	switch action {
	case "reattempt", "address", "payment-mode", "rto", "opt-out":
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "No such route")
		return
	}
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		raw = json.RawMessage("{}")
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := t.byAWB[awb]
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "No such shipment")
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if f.cfg.IgnoreIdempotency {
		key = ""
	}
	cacheKey := key
	if f.cfg.IdempotencyScopePath {
		cacheKey = r.URL.Path + "\x00" + key
	}
	if key != "" {
		if c, ok := t.idem[cacheKey]; ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(c.status)
			_, _ = w.Write(c.body)
			return
		}
	}
	if rec.ship.OptedOut {
		writeError(w, http.StatusConflict, "OPTED_OUT", "Customer opted out of messages")
		return
	}
	now := f.clock.Now().UTC().Truncate(time.Millisecond)
	if code, msg := f.apply(rec, action, raw, now); code != "" {
		status := http.StatusUnprocessableEntity
		if code == "BAD_REQUEST" {
			status = http.StatusBadRequest
		}
		writeError(w, status, code, msg)
		return
	}
	s := rec.ship
	res := tms.WriteResult{AWB: s.AWB, Status: s.Status, PaymentMode: s.PaymentMode, Address: s.Address,
		NextAttempt: s.NextAttempt, OptedOut: s.OptedOut, PaymentLink: s.PaymentLink}
	b, _ := json.Marshal(res)
	b = append(b, '\n')
	if key != "" {
		t.idem[cacheKey] = cachedResp{status: http.StatusOK, body: b}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

// apply validates and applies one write. It returns a non-empty code on
// validation failure (nothing applied).
func (f *Fake) apply(rec *record, action string, raw json.RawMessage, now time.Time) (code, msg string) {
	s := &rec.ship
	switch action {
	case "reattempt":
		var b tms.ReattemptReq
		if json.Unmarshal(raw, &b) != nil {
			return "BAD_REQUEST", "invalid JSON"
		}
		today := f.clock.Now().In(clock.IST)
		from := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, clock.IST)
		to := from.AddDate(0, 0, 3)
		window := fmt.Sprintf("date must be between %s and %s", from.Format("2006-01-02"), to.Format("2006-01-02"))
		d, err := time.ParseInLocation("2006-01-02", b.Date, clock.IST)
		if err != nil || d.Before(from) || d.After(to) {
			return tms.CodeBadDate, window
		}
		if d.Weekday() == time.Sunday {
			return tms.CodeBadDate, "no deliveries on Sunday"
		}
		if !tms.ValidSlot(b.Slot) {
			return tms.CodeBadSlot, "slot must be morning, afternoon or evening"
		}
		detail := b.Date + " " + b.Slot
		if b.Note != "" {
			detail += ": " + b.Note
		}
		s.Status = tms.StatusReattemptScheduled
		s.NextAttempt = &tms.NextAttempt{Date: b.Date, Slot: b.Slot}
		s.Timeline = append(s.Timeline, tms.TimelineEvent{At: now, Event: tms.EventReattemptScheduled, Detail: detail})
		rec.closed = true
	case "address":
		var b tms.AddressReq
		if json.Unmarshal(raw, &b) != nil {
			return "BAD_REQUEST", "invalid JSON"
		}
		if !sixDigits(b.Pincode) {
			return tms.CodeBadPincode, "pincode must be 6 digits"
		}
		if !f.Serviceable(b.Pincode) {
			return tms.CodeNotServiceable, "We do not deliver to this pincode"
		}
		if strings.TrimSpace(b.Line1) == "" {
			return "BAD_ADDRESS", "line1 is required"
		}
		s.Address = tms.Address(b)
		s.Timeline = append(s.Timeline, tms.TimelineEvent{At: now, Event: tms.EventAddressUpdated,
			Detail: fmt.Sprintf("%s, %s %s", b.Line1, b.City, b.Pincode)})
	case "payment-mode":
		var b struct {
			Mode string `json:"mode"`
		}
		if json.Unmarshal(raw, &b) != nil {
			return "BAD_REQUEST", "invalid JSON"
		}
		if b.Mode != "prepaid" {
			return "BAD_MODE", "mode must be prepaid"
		}
		link := "https://pay.dellivery.example/" + s.AWB
		s.PaymentMode = tms.PaymentPrepaidPending
		s.PaymentLink = &link
		s.Timeline = append(s.Timeline, tms.TimelineEvent{At: now, Event: tms.EventPaymentLinkSent, Detail: link})
	case "rto":
		var b tms.RTOReq
		if json.Unmarshal(raw, &b) != nil {
			return "BAD_REQUEST", "invalid JSON"
		}
		s.Status = tms.StatusRTOConfirmed
		s.Timeline = append(s.Timeline, tms.TimelineEvent{At: now, Event: tms.EventRTOConfirmed, Detail: b.Reason})
		rec.closed = true
	case "opt-out":
		s.OptedOut = true
		s.Timeline = append(s.Timeline, tms.TimelineEvent{At: now, Event: tms.EventOptedOut, Detail: "customer opted out"})
	}
	return "", ""
}

// ---- helpers ----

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

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

func copyNDR(n tms.NDR) tms.NDR {
	n.Items = append([]tms.Item(nil), n.Items...)
	return n
}

func copyShipment(s tms.Shipment) tms.Shipment {
	s.Timeline = append([]tms.TimelineEvent(nil), s.Timeline...)
	if s.NextAttempt != nil {
		na := *s.NextAttempt
		s.NextAttempt = &na
	}
	return s
}
