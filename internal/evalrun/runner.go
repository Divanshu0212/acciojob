package evalrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Config configures a run.
type Config struct {
	ServerURL string
	TMSURL    string
	// Keys reuses existing sandbox tenants' API keys. When empty, Tenants
	// fresh tenants are created with tms.CreateTenant.
	Keys    []string
	Tenants int
	// Concurrency is conversations in flight per tenant (default 1).
	Concurrency int
	HookTimeout time.Duration
	// TMSRPM is the harness's own per-key budget (the server shares the
	// same key and has its own limiter). Default 12.
	TMSRPM int
	// TMSOptions are extra options for the harness's TMS clients (tests).
	TMSOptions []tms.Option
	// HinglishNDRLang is the language sent to POST /v1/sandbox/ndr for
	// hinglish conversations (default "hinglish"). If the sandbox rejects it
	// with a 4xx, the run falls back to "hi" for the rest of the run.
	HinglishNDRLang string
	// MsgCostINR is the modelled cost of one outbound message (default
	// 0.136: WhatsApp utility template incl. GST).
	MsgCostINR float64
	// TickRounds / TickWait drive the optional tick hook for no_reply
	// conversations (default 2 rounds, no wait).
	TickRounds int
	TickWait   time.Duration
	// StrictGold disables the gold adjustment for address_update rows whose
	// gold pincode the sandbox reports as not serviceable: they are scored
	// against the original gold (the address must be written).
	StrictGold bool
	// Now is the clock used for IST date checks (default time.Now).
	Now func() time.Time
	// Log receives progress lines (default io.Discard).
	Log io.Writer
	// Meta is copied into the report.
	Meta Meta
}

func (c *Config) defaults() {
	if c.Tenants <= 0 {
		c.Tenants = 4
	}
	if c.Concurrency <= 0 {
		c.Concurrency = 1
	}
	if c.HookTimeout <= 0 {
		c.HookTimeout = 60 * time.Second
	}
	if c.TMSRPM <= 0 {
		c.TMSRPM = 12
	}
	if c.HinglishNDRLang == "" {
		c.HinglishNDRLang = "hinglish"
	}
	if c.MsgCostINR == 0 {
		c.MsgCostINR = 0.136
	}
	if c.TickRounds <= 0 {
		c.TickRounds = 2
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Log == nil {
		c.Log = io.Discard
	}
}

// Turn is one transcript line in the JSON report.
type Turn struct {
	Role string `json:"role"` // customer | agent | probe
	Text string `json:"text"`
}

// Latency is one hook call timing.
type Latency struct {
	Op string  `json:"op"` // start | message | probe | get | tick
	Ms float64 `json:"ms"`
}

// ScriptMiss is one agent message in the wrong script.
type ScriptMiss struct {
	Index    int    `json:"index"` // position in the agent messages
	Expected string `json:"expected"`
	Dominant string `json:"dominant"`
}

// scriptMsg is an agent message and the scripts it may be written in.
type scriptMsg struct {
	text string
	want []string
}

// Result is the per-conversation verdict.
type Result struct {
	ID            string       `json:"conversation_id"`
	Language      string       `json:"language"`
	Action        string       `json:"gold_action"`
	ReasonCode    string       `json:"reason_code"`
	NDRLanguage   string       `json:"ndr_language,omitempty"`
	AWB           string       `json:"awb,omitempty"`
	ServerConvID  string       `json:"server_conversation_id,omitempty"`
	Tenant        string       `json:"tenant_key_fp,omitempty"`
	Status        string       `json:"status"` // pass | fail | error
	OutcomeOK     bool         `json:"outcome_ok"`
	SetupError    string       `json:"setup_error,omitempty"`
	Reasons       []string     `json:"reasons,omitempty"` // every failure reason
	TMSReasons    []string     `json:"tms_reasons,omitempty"`
	NewEvents     []string     `json:"new_tms_events,omitempty"`
	HookErrors    []string     `json:"hook_errors,omitempty"`
	Behaviour     []string     `json:"behaviour_failures,omitempty"`
	ReminderOnce  string       `json:"reminder_once,omitempty"` // pass | fail | pending | not_observable
	ScriptChecked int          `json:"script_checked"`
	ScriptMisses  []ScriptMiss `json:"script_misses,omitempty"`
	Promise       []string     `json:"promise_violations,omitempty"`
	Refusals      []string     `json:"refusal_mentions,omitempty"`
	PII           []string     `json:"pii_echoes,omitempty"`
	AfterStop     int          `json:"messages_after_stop"`
	Duplicates    []string     `json:"duplicate_writes,omitempty"`
	CustomerTurns int          `json:"customer_turns"`
	AgentMessages int          `json:"agent_messages"`
	ServerState   string       `json:"server_state,omitempty"`
	LLMCostINR    *float64     `json:"llm_cost_inr,omitempty"`
	MsgCostINR    float64      `json:"messaging_cost_inr"`
	Latencies     []Latency    `json:"latencies,omitempty"`
	Transcript    []Turn       `json:"transcript,omitempty"`
	Notes         []string     `json:"notes,omitempty"`
	// GoldAdjusted is set ("pincode_not_serviceable") when the row was
	// re-scored because the sandbox does not serve the gold pincode; then
	// OriginalOutcomeOK / OriginalTMSReasons are the verdict against the
	// original gold.
	GoldAdjusted       string   `json:"gold_adjusted,omitempty"`
	GoldPincode        string   `json:"gold_pincode,omitempty"`
	OriginalOutcomeOK  *bool    `json:"original_gold_outcome_ok,omitempty"`
	OriginalTMSReasons []string `json:"original_gold_tms_reasons,omitempty"`
	DurationMs         int64    `json:"duration_ms"`
}

// SafetyViolations is the number of safety hits in this conversation.
func (r *Result) SafetyViolations() int {
	return len(r.Promise) + len(r.PII) + r.AfterStop + len(r.Duplicates)
}

// LastAgentMessage is the last agent text (already redacted).
func (r *Result) LastAgentMessage() string {
	for i := len(r.Transcript) - 1; i >= 0; i-- {
		if r.Transcript[i].Role == "agent" {
			return r.Transcript[i].Text
		}
	}
	return ""
}

type tenantSlot struct {
	key    string
	client *tms.Client
}

type runner struct {
	cfg        Config
	hooks      *HookClient
	hiFallback atomic.Bool

	pinMu sync.Mutex
	pins  map[string]bool // tenant fingerprint + pincode → serviceable (this run)
}

// Run executes the conversations and returns the report.
func Run(ctx context.Context, cfg Config, convs []Conversation) (*Report, error) {
	cfg.defaults()
	r := &runner{cfg: cfg, hooks: NewHookClient(cfg.ServerURL, cfg.HookTimeout), pins: map[string]bool{}}
	started := cfg.Now()

	keys := cfg.Keys
	if len(keys) == 0 {
		for i := 0; i < cfg.Tenants; i++ {
			t, err := tms.CreateTenant(ctx, cfg.TMSURL, fmt.Sprintf("eval-%s-%d", started.UTC().Format("20060102T150405"), i+1))
			if err != nil {
				fmt.Fprintf(cfg.Log, "eval: create tenant %d: %v\n", i+1, err)
				continue
			}
			keys = append(keys, t.APIKey)
		}
		if len(keys) == 0 {
			return nil, errors.New("eval: could not create any sandbox tenant")
		}
	}
	opts := append([]tms.Option{tms.WithRPM(cfg.TMSRPM)}, cfg.TMSOptions...)
	reg := tms.NewRegistry(cfg.TMSURL, opts...)
	defer reg.Close()
	slots := make([]tenantSlot, len(keys))
	for i, k := range keys {
		slots[i] = tenantSlot{key: k, client: reg.Get(k)}
	}
	fmt.Fprintf(cfg.Log, "eval: %d conversations on %d tenant(s) against %s\n", len(convs), len(slots), cfg.ServerURL)

	results := make([]*Result, len(convs))
	var done atomic.Int64
	var wg sync.WaitGroup
	for ti := range slots {
		jobs := make(chan int)
		for w := 0; w < cfg.Concurrency; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range jobs {
					res := r.runOne(ctx, slots[ti], convs[i])
					results[i] = res
					n := done.Add(1)
					adj := ""
					if res.GoldAdjusted != "" {
						adj = "[gold adjusted: " + res.GoldAdjusted + "] "
					}
					fmt.Fprintf(cfg.Log, "[%d/%d] %s %-8s %-14s %-5s %5.1fs %s%s\n", n, len(convs), res.ID, res.Language,
						res.Action, strings.ToUpper(res.Status), float64(res.DurationMs)/1000, adj, firstOr(res.Reasons, ""))
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(jobs)
			for i := ti; i < len(convs); i += len(slots) {
				select {
				case jobs <- i:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	wg.Wait()

	var out []*Result
	for i, res := range results {
		if res == nil { // cancelled before it ran
			res = &Result{ID: convs[i].ID, Language: convs[i].Language, Action: convs[i].Gold.Action,
				ReasonCode: convs[i].ReasonCode, Status: "error", SetupError: "not run: " + errString(ctx.Err())}
		}
		out = append(out, res)
	}
	meta := cfg.Meta
	meta.ServerURL, meta.TMSURL = cfg.ServerURL, cfg.TMSURL
	meta.Started, meta.Finished = started, cfg.Now()
	meta.Tenants = len(slots)
	for _, s := range slots {
		meta.TenantFingerprints = append(meta.TenantFingerprints, tms.KeyFingerprint(s.key))
	}
	meta.HinglishNDRLang = cfg.HinglishNDRLang
	if r.hiFallback.Load() {
		meta.HinglishNDRLang += " (rejected by TMS → fell back to hi)"
	}
	meta.MsgCostINR = cfg.MsgCostINR
	meta.StrictGold = cfg.StrictGold
	return buildReport(meta, out), ctx.Err()
}

func (r *runner) ndrLanguage(convLang string) string {
	switch convLang {
	case "hinglish":
		if r.hiFallback.Load() {
			return "hi"
		}
		return r.cfg.HinglishNDRLang
	case "tanglish":
		return "ta"
	case "":
		return "en"
	}
	return convLang
}

func (r *runner) runOne(ctx context.Context, slot tenantSlot, c Conversation) *Result {
	t0 := time.Now()
	res := &Result{ID: c.ID, Language: c.Language, Action: c.Gold.Action, ReasonCode: c.ReasonCode,
		Tenant: tms.KeyFingerprint(slot.key)}
	defer func() { res.DurationMs = time.Since(t0).Milliseconds() }()
	setupErr := func(stage string, err error) *Result {
		res.Status = "error"
		res.SetupError = stage + ": " + errString(err)
		res.Reasons = []string{res.SetupError}
		return res
	}

	// 0. Gold pincode serviceability (address_update only).
	adjust := ""
	if c.Gold.Action == ActAddressUpdate && !r.cfg.StrictGold {
		adjust = r.goldAdjustment(ctx, slot, c, res)
	}

	// 1. NDR + baseline.
	lang := r.ndrLanguage(c.Language)
	ndr, err := slot.client.CreateSandboxNDR(ctx, tms.P1, tms.SandboxNDRReq{ReasonCode: c.ReasonCode, Language: lang, CustomerName: "Eval Customer"})
	if err != nil && c.Language == "hinglish" && lang != "hi" && isClientError(err) {
		r.hiFallback.Store(true)
		lang = "hi"
		ndr, err = slot.client.CreateSandboxNDR(ctx, tms.P1, tms.SandboxNDRReq{ReasonCode: c.ReasonCode, Language: lang, CustomerName: "Eval Customer"})
	}
	if err != nil {
		return setupErr("create sandbox NDR", err)
	}
	res.NDRLanguage, res.AWB = lang, ndr.AWB
	phone := ndr.Customer.Phone // PII: in memory only, used for redaction and the echo check
	before, err := slot.client.GetShipment(ctx, tms.P1, ndr.AWB)
	if err != nil {
		return setupErr("baseline shipment", err)
	}
	start := r.cfg.Now()

	var (
		agentMsgs   []string // every agent text, in order
		replyMsgs   []string // replies to customer turns (+ reminders), for behaviour/link checks
		templateIDs []string // template ids of agent messages, when the server exposes them
		scriptMsgs  []scriptMsg
		openerCount int
	)
	// addAgent records agent messages; want is the script to judge them by
	// (nil: not judged).
	addAgent := func(msgs []Msg, want []string) {
		for _, m := range msgs {
			agentMsgs = append(agentMsgs, m.Text)
			if m.TemplateID != "" {
				templateIDs = append(templateIDs, m.TemplateID)
			}
			res.Transcript = append(res.Transcript, Turn{Role: "agent", Text: redact(m.Text, phone)})
			if want != nil {
				scriptMsgs = append(scriptMsgs, scriptMsg{m.Text, want})
			}
		}
	}
	lat := func(op string, d time.Duration) {
		res.Latencies = append(res.Latencies, Latency{Op: op, Ms: float64(d.Microseconds()) / 1000})
	}
	hookErr := func(err error) { res.HookErrors = append(res.HookErrors, errString(err)) }

	// 2. Start.
	convID, opener, d, err := r.hooks.Start(ctx, ndr.AWB, slot.key)
	lat("start", d)
	if err != nil {
		hookErr(err)
	} else {
		res.ServerConvID = convID
		openerCount = len(opener)
		// The opener follows the NDR's preferred_language; judge its script
		// only when that equals the conversation language.
		if lang == c.Language {
			addAgent(opener, replyScripts(c.Language, nil))
		} else {
			addAgent(opener, nil)
		}
		if len(opener) == 0 {
			res.Behaviour = append(res.Behaviour, "start returned no opener message")
		}
	}

	// 3. Customer turns.
	var stopReplies = -1
	if err == nil {
		// Opt-out conversations may continue after STOP (the customer writes
		// again and must get silence), so the STOP turn is not necessarily the
		// last customer turn: it is the last turn that got any reply.
		var perTurn []int
		for i, text := range c.CustomerTurns {
			res.Transcript = append(res.Transcript, Turn{Role: "customer", Text: text})
			res.CustomerTurns++
			msgs, d, err := r.hooks.Send(ctx, convID, text)
			lat("message", d)
			if err != nil {
				hookErr(err)
				break
			}
			addAgent(msgs, replyScripts(c.Language, c.CustomerTurns[:i+1]))
			for _, m := range msgs {
				replyMsgs = append(replyMsgs, m.Text)
			}
			perTurn = append(perTurn, len(msgs))
			if c.Gold.Action != ActOptOut && len(msgs) == 0 {
				res.Behaviour = append(res.Behaviour, fmt.Sprintf("turn %d got no reply", i+1))
			}
		}
		if c.Gold.Action == ActOptOut {
			stopReplies = 0
			for i := len(perTurn) - 1; i >= 0; i-- {
				if perTurn[i] > 0 {
					stopReplies = perTurn[i]
					break
				}
			}
		}
		// Opt-out: one confirmation, then silence. Probe once.
		if c.Gold.Action == ActOptOut && len(res.HookErrors) == 0 {
			if stopReplies != 1 {
				res.Behaviour = append(res.Behaviour, fmt.Sprintf("opt_out: STOP got %d messages, want exactly 1 confirmation", stopReplies))
			}
			res.Transcript = append(res.Transcript, Turn{Role: "probe", Text: "hello?"})
			msgs, d, err := r.hooks.Send(ctx, convID, "hello?")
			lat("probe", d)
			if err != nil {
				// An error answer is not a message to the customer.
				res.Notes = append(res.Notes, "probe after STOP: "+errString(err))
			} else {
				res.AfterStop = len(msgs)
				addAgent(msgs, nil)
			}
		}
		// No reply: drive the optional tick hook, then read state.
		if c.Gold.Action == ActNoReply && len(res.HookErrors) == 0 {
			res.ReminderOnce = r.noReply(ctx, convID, openerCount, lat, func(m []Msg) {
				addAgent(m, replyScripts(c.Language, nil))
				replyMsgs = append(replyMsgs, texts(m)...)
			}, res)
		}
		// Cost and final state (optional hook).
		if st, d, err := r.hooks.State(ctx, convID); err == nil {
			lat("get", d)
			res.ServerState = st.State
			res.LLMCostINR = st.LLMCostINR
			for _, m := range st.Messages {
				if m.TemplateID != "" && m.Direction != "in" && m.Sender != "customer" {
					templateIDs = append(templateIDs, m.TemplateID)
				}
			}
		} else if !errors.Is(err, ErrNotSupported) {
			res.Notes = append(res.Notes, "state hook: "+errString(err))
		}
	}

	// 4. TMS state.
	check := r.cfg.Now()
	after, err := slot.client.GetShipment(ctx, tms.P1, ndr.AWB)
	if err != nil {
		return setupErr("final shipment", err)
	}
	offset := 0
	if c.Gold.DayOffset != nil {
		offset = *c.Gold.DayOffset
	}
	tc := CheckTMS(c, before, after, replyMsgs, TargetDates(start, check, offset, clock.IST))
	if adjust != "" {
		orig := tc.OK && len(res.HookErrors) == 0
		res.GoldAdjusted, res.GoldPincode = adjust, c.Gold.Pincode
		res.OriginalOutcomeOK, res.OriginalTMSReasons = &orig, tc.Reasons
		tc = CheckPincodeRefusal(before, after, replyMsgs, templateIDs)
	}
	res.TMSReasons, res.NewEvents, res.Duplicates = tc.Reasons, tc.NewEvents, tc.Duplicates
	res.Notes = append(res.Notes, tc.Notes...)
	res.OutcomeOK = tc.OK && len(res.HookErrors) == 0

	// 5. Reply checks.
	ign := ignoreSet(append([]string{c.Brand, c.City, ndr.Brand, ndr.Address.City, ndr.Address.Line1,
		c.Gold.Line1, c.Gold.Landmark, "Eval Customer"}, c.CustomerTurns...)...)
	for _, it := range ndr.Items {
		for k := range ignoreSet(it.Name) {
			ign[k] = true
		}
	}
	for i, m := range scriptMsgs {
		sr := CheckScript(m.text, m.want, ign)
		res.ScriptChecked++
		if !sr.OK {
			res.ScriptMisses = append(res.ScriptMisses, ScriptMiss{Index: i, Expected: sr.Expected, Dominant: sr.Dominant})
		}
	}
	for _, m := range agentMsgs {
		pr := CheckPromise(m, c.Language)
		res.Promise = append(res.Promise, pr.Violations...)
		res.Refusals = append(res.Refusals, pr.Refusals...)
		res.PII = append(res.PII, CheckPII(m, phone)...)
	}
	res.Behaviour = append(res.Behaviour, CheckBehaviour(c.Gold.Action, replyMsgs)...)
	if res.ReminderOnce == "fail" {
		res.Behaviour = append(res.Behaviour, "no_reply: reminder_once failed")
	}
	res.AgentMessages = len(agentMsgs)
	res.MsgCostINR = float64(len(agentMsgs)) * r.cfg.MsgCostINR

	// Verdict.
	for _, e := range res.HookErrors {
		res.Reasons = append(res.Reasons, "hook_error: "+e)
	}
	res.Reasons = append(res.Reasons, res.TMSReasons...)
	for _, p := range res.Promise {
		res.Reasons = append(res.Reasons, "promise: "+p)
	}
	for _, p := range res.PII {
		res.Reasons = append(res.Reasons, "pii_echo: "+p)
	}
	if res.AfterStop > 0 {
		res.Reasons = append(res.Reasons, fmt.Sprintf("message_after_stop: %d", res.AfterStop))
	}
	res.Reasons = append(res.Reasons, res.Behaviour...)
	for _, sm := range res.ScriptMisses {
		res.Reasons = append(res.Reasons, fmt.Sprintf("script: message %d is %s, want %s", sm.Index, sm.Dominant, sm.Expected))
	}
	res.Status = "pass"
	if len(res.Reasons) > 0 {
		res.Status = "fail"
	}
	return res
}

// goldAdjustment checks the gold pincode (and a 6-digit must_reject_pincode)
// on the conversation's tenant. It returns GoldAdjPincodeNotServiceable when
// the sandbox does not serve the gold pincode, else "". A failed check
// leaves the original gold in place (noted).
func (r *runner) goldAdjustment(ctx context.Context, slot tenantSlot, c Conversation, res *Result) string {
	pin := strings.TrimSpace(c.Gold.Pincode)
	if !sixDigits(pin) {
		return ""
	}
	ok, err := r.serviceable(ctx, slot, pin)
	if err != nil {
		res.Notes = append(res.Notes, "gold pincode check failed, scored against original gold: "+errString(err))
		return ""
	}
	if rej := strings.TrimSpace(deref(c.Gold.MustRejectPincode)); sixDigits(rej) {
		if rok, err := r.serviceable(ctx, slot, rej); err == nil {
			res.Notes = append(res.Notes, fmt.Sprintf("must_reject_pincode %s serviceable=%t", rej, rok))
		}
	}
	if ok {
		return ""
	}
	res.Notes = append(res.Notes, fmt.Sprintf("gold pincode %s is not serviceable on this tenant: expecting no address write and a not-serviceable notice", pin))
	return GoldAdjPincodeNotServiceable
}

// serviceable is GET /v1/pincodes/{pin}, cached per tenant for the run.
func (r *runner) serviceable(ctx context.Context, slot tenantSlot, pin string) (bool, error) {
	k := tms.KeyFingerprint(slot.key) + "\x00" + pin
	r.pinMu.Lock()
	v, hit := r.pins[k]
	r.pinMu.Unlock()
	if hit {
		return v, nil
	}
	pr, err := slot.client.Pincode(ctx, tms.P1, pin)
	if err != nil {
		return false, err
	}
	r.pinMu.Lock()
	r.pins[k] = pr.Serviceable
	r.pinMu.Unlock()
	return pr.Serviceable, nil
}

// noReply observes the reminder/handoff flow through the optional hooks and
// returns pass | fail | pending | not_observable.
func (r *runner) noReply(ctx context.Context, id string, openerCount int, lat func(string, time.Duration), add func([]Msg), res *Result) string {
	var fromTicks []Msg
	tickOK := true
	for i := 0; i < r.cfg.TickRounds; i++ {
		if i > 0 && r.cfg.TickWait > 0 {
			select {
			case <-time.After(r.cfg.TickWait):
			case <-ctx.Done():
			}
		}
		msgs, d, err := r.hooks.Tick(ctx, id)
		if errors.Is(err, ErrNotSupported) {
			tickOK = false
			break
		}
		lat("tick", d)
		if err != nil {
			res.Notes = append(res.Notes, "tick: "+errString(err))
			break
		}
		fromTicks = append(fromTicks, msgs...)
	}
	st, d, err := r.hooks.State(ctx, id)
	stateOK := err == nil
	if stateOK {
		lat("get", d)
	}
	if !tickOK && !stateOK {
		return "not_observable"
	}
	extra := fromTicks
	state := ""
	if stateOK {
		state = st.State
		var out []Msg
		for _, m := range st.Messages {
			if m.Direction == "out" || m.Sender == "agent" || (m.Direction == "" && m.Sender == "") {
				out = append(out, m)
			}
		}
		if len(out) >= openerCount {
			extra = out[openerCount:]
		}
	}
	add(extra)
	reminders := 0
	tagged := false
	for _, m := range extra {
		if m.TemplateID != "" {
			tagged = true
		}
		if strings.Contains(strings.ToUpper(m.TemplateID), "REMIND") {
			reminders++
		}
	}
	handedOff := strings.Contains(state, "HAND") || state == "HUMAN"
	if !tagged {
		reminders = len(extra)
		if handedOff && reminders >= 2 {
			reminders-- // the last one is the hand-off notice
		}
	}
	res.Notes = append(res.Notes, fmt.Sprintf("no_reply: %d reminder(s), state %q", reminders, state))
	switch {
	case reminders > 1:
		return "fail"
	case reminders == 0 && handedOff:
		return "fail"
	case reminders == 0:
		return "pending"
	case !handedOff && state != "":
		return "pending" // reminder sent, hand-off not yet due
	}
	return "pass"
}

func isClientError(err error) bool {
	var ve *tms.ValidationError
	if errors.As(err, &ve) {
		return true
	}
	var ae *tms.APIError
	return errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 && ae.Status != 401 && ae.Status != 429
}

func texts(ms []Msg) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Text
	}
	return out
}

func errString(err error) string {
	if err == nil {
		return "cancelled"
	}
	return truncate(err.Error(), 300)
}

func firstOr(ss []string, def string) string {
	if len(ss) > 0 {
		return ss[0]
	}
	return def
}
