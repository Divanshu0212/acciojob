package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// turn is the working state of one unit of work on a conversation, always
// under the conversation lock.
type turn struct {
	e         *Engine
	ctx       context.Context
	conv      store.Conversation
	ndr       store.NDREvent
	brand     brands.Config
	slots     Slots
	vault     *safety.Vault
	phoneHash string
	apiKey    string
	now       time.Time

	// deadline bounds this unit of work's TMS calls (TURN_DEADLINE from
	// the start of the turn, so the whole HTTP request stays inside it).
	deadline time.Time

	startState string
	inbound    *store.Message
	out        []store.Message // stored outbound (sent or draft) this turn
	trace      *TraceStep
	// disagree is set by maybeLLM when rules and LLM name different
	// dates/slots: the turn asks with chips instead of acting.
	disagree *disagreement
	// declined is the shift behind a proposal this message answered without a
	// yes. Asking for the same unbookable day or slot again gets the list of
	// options, not the same offer twice.
	declined *DateShift
}

// TraceStep is the Decision Trace for one customer turn (api-contract).
type TraceStep struct {
	MessageID  string       `json:"message_id"`
	At         time.Time    `json:"at"`
	MaskedText string       `json:"masked_text"`
	Rules      TraceRules   `json:"rules"`
	LLM        *TraceLLM    `json:"llm,omitempty"`
	Validation []TraceCheck `json:"validation"`
	// DateProposal is set when the day or slot asked for could not be booked
	// and another one was offered.
	DateProposal *TraceDateProposal `json:"date_proposal,omitempty"`
	Decision     string             `json:"decision"`
	TemplateID   string             `json:"template_id,omitempty"`
	TMSCalls     []TraceTMSCall     `json:"tms_calls"`
	State        string             `json:"state,omitempty"`
	Language     string             `json:"language,omitempty"`
}

// TraceRules is what the rules NLU found.
type TraceRules struct {
	Intents   []string          `json:"intents"`
	Date      string            `json:"date,omitempty"`
	Slot      string            `json:"slot,omitempty"`
	Address   map[string]string `json:"address,omitempty"`
	Reasons   []string          `json:"reasons"`
	Confident bool              `json:"confident"`
}

// TraceLLM is the LLM extraction for the turn, if one was attempted
// (api-contract TraceStep.llm: provider, model, json, confidence,
// latency_ms, cost_inr; the rest are additive). JSON is the model's masked
// structured output; Used says whether the policy acted on it (false when
// confident rules won, the LLM was unsure, it disagreed, or it failed).
type TraceLLM struct {
	Provider   string         `json:"provider"`
	Model      string         `json:"model"`
	JSON       map[string]any `json:"json"`
	Confidence float64        `json:"confidence"`
	LatencyMS  int64          `json:"latency_ms"`
	CostINR    float64        `json:"cost_inr"`
	Used       bool           `json:"used"`
	Mode       string         `json:"mode,omitempty"`    // LLM_MODE at the time
	Error      string         `json:"error,omitempty"`   // masked; the rules result was used
	Skipped    string         `json:"skipped,omitempty"` // why no call was made (turn budget)
}

// TraceDateProposal is the day and slot the customer asked for next to the
// ones the agent offered. ProposedSlot is empty while the slot is being asked.
type TraceDateProposal struct {
	Reason        string `json:"reason"`
	RequestedDate string `json:"requested_date"`
	RequestedSlot string `json:"requested_slot,omitempty"`
	ProposedDate  string `json:"proposed_date"`
	ProposedSlot  string `json:"proposed_slot,omitempty"`
}

// TraceCheck is one validator result.
type TraceCheck struct {
	Check  string `json:"check"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// TraceTMSCall is one TMS call made for the turn.
type TraceTMSCall struct {
	Method         string `json:"method"`
	Path           string `json:"path"`
	Status         int    `json:"status"`
	Attempt        int    `json:"attempt"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

func (t *turn) lang() string {
	if l := replyLang(t.conv.Language); l != "" {
		return l
	}
	return "en"
}

func (t *turn) client() (TMSClient, error) {
	if t.apiKey == "" {
		k, err := t.e.cfg.Tenants.APIKey(t.ctx, t.conv.TenantID)
		if err != nil {
			return nil, err
		}
		t.apiKey = k
	}
	return t.e.client(t.apiKey, t.conv.TenantID), nil
}

func (t *turn) check(name string, ok bool, detail string) {
	if t.trace != nil {
		t.trace.Validation = append(t.trace.Validation, TraceCheck{Check: name, OK: ok, Detail: detail})
	}
}

func (t *turn) tmsCall(method, path string, status, attempt int, key string) {
	if t.trace != nil {
		t.trace.TMSCalls = append(t.trace.TMSCalls, TraceTMSCall{Method: method, Path: path, Status: status, Attempt: attempt, IdempotencyKey: key})
	}
}

// ---- the pipeline -------------------------------------------------------------

func (t *turn) handle(in InboundMessage) (TurnResult, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return TurnResult{}, fmt.Errorf("%w: empty message", ErrBadInput)
	}
	channel := in.Channel
	if channel == "" {
		channel = t.conv.Channel
	}
	masked := t.vault.Mask(text)

	// 1. dedupe: the inbound row is unique per (conversation, client_msg_id)
	msg, created, err := store.InsertMessage(t.ctx, t.e.st.Pool, store.Message{
		ConversationID: t.conv.ID, Direction: store.DirectionIn, Channel: channel, Sender: store.SenderCustomer,
		Text: text, MaskedText: masked, ClientMsgID: in.ClientMsgID, Status: store.MessageReceived, CreatedAt: t.now,
	})
	if err != nil {
		return TurnResult{}, err
	}
	if !created {
		replies, err := store.ListReplies(t.ctx, t.e.st.Pool, msg.ID)
		if err != nil {
			return TurnResult{}, err
		}
		return TurnResult{Conversation: t.conv, Messages: onlySent(replies), Replayed: true}, nil
	}
	t.inbound = &msg
	t.e.publishMessage(t.conv, msg)
	t.event(store.ActorCustomer, "message.in", map[string]any{"message_id": msg.ID, "masked_text": masked, "channel": channel}, msg.ID)

	t.conv.LastInboundAt = &t.now
	if t.conv.FirstReplyAt == nil {
		t.conv.FirstReplyAt = &t.now
	}
	t.conv.LastActivityAt = t.now
	t.trace = &TraceStep{MessageID: msg.ID, At: t.now, MaskedText: masked, Validation: []TraceCheck{}, TMSCalls: []TraceTMSCall{}, Decision: DecisionNone}

	t.pipeline(text)

	if err := t.persist(); err != nil {
		return TurnResult{}, err
	}
	t.trace.State = t.conv.State
	t.trace.Language = t.conv.Language
	t.event(store.ActorAgent, "turn.trace", t.trace, msg.ID)
	t.e.log.Info("turn handled", "conversation_id", t.conv.ID, "decision", t.trace.Decision, "template_id", t.trace.TemplateID,
		"state", t.conv.State, "replies", len(t.sent()))
	return TurnResult{Conversation: t.conv, Messages: t.sent()}, nil
}

func (t *turn) pipeline(text string) {
	// The customer replied: no reminder or no-reply handoff any more.
	t.cancelTimers()

	// 2. pre-intercepts that need no NLU
	if t.conv.State == store.StateOptedOut || t.conv.HasFlag(store.FlagOptedOut) {
		t.trace.Decision = DecisionNone
		t.check("opted_out", false, "conversation opted out: no reply")
		return
	}
	in := nlu.Parse(text, nlu.Context{Expected: nlu.Expected(t.conv.Expected), ReasonCode: t.conv.ReasonCode, City: t.ndr.City,
		LandmarkAsked: t.landmarkAsked(), AddressOnOrder: t.addressFirstPending()})
	t.recordRules(in)

	// 3. language follows the customer (replies in their language/script)
	if l, ok := followable(in); ok && (l == t.conv.Language || !keepLanguage(t.conv.Language, t.conv.LanguageLocked, in, l)) {
		if l != t.conv.Language {
			t.event(store.ActorSystem, "language.changed", map[string]any{"from": t.conv.Language, "to": l}, "")
			t.conv.Language, t.conv.Script = l, scriptOf(replyLang(l))
		}
		t.conv.LanguageLocked = true
	}

	// STOP is global: any state, any owner.
	if in.Flags.Stop || (in.Top() == nlu.IntentStop && in.Confident) {
		t.optOut()
		return
	}
	if t.conv.Owner == store.OwnerHuman {
		t.trace.Decision = DecisionNone
		t.check("human_owned", false, "a human owns the conversation: stored and forwarded to the console only")
		return
	}
	switch t.conv.State {
	case store.StateClosedAbuse:
		t.trace.Decision = DecisionNone
		t.check("closed", false, "closed after abuse: no reply")
		return
	case store.StateClosed:
		if !t.slots.FollowupSent {
			t.slots.FollowupSent = true
			t.say(reply{id: templates.ClosedFollowup, final: true})
			t.trace.Decision = DecisionClose
		} else {
			t.check("closed", false, "followup already sent: silence")
		}
		return
	}
	if k, err := t.e.killed(t.ctx, t.brand); err == nil && k {
		t.conv.State = store.StateHandedToOps
		t.conv.SetFlag(store.FlagNeedsHuman)
		t.event(store.ActorSystem, "kill_switch", map[string]any{"routed_to": "ops"}, "")
		t.trace.Decision = DecisionHandoff
		return
	}

	// This chat acts on one shipment only. "Cancel DLV… of my neighbour" and
	// the yes after it must not cancel this one: a person looks at it.
	if namesOtherShipment(text, t.conv.AWB) {
		t.check("own_shipment", false, "the message names another shipment: nothing is written")
		t.slots.clearProposal()
		t.handoff("other_order", templates.HandoffHuman)
		return
	}

	// 4./5. LLM fallback when the rules are unsure (LLM_MODE)
	in = t.maybeLLM(text, in)
	if t.disagree != nil {
		t.clarifyDisagreement()
		return
	}
	if in.Flags.Ghost {
		if !t.conv.HasFlag(store.FlagGhostAttempt) {
			t.event(store.ActorCustomer, "ghost.disputed", map[string]any{"night_attempt": nightAttempt(t.ndr.AttemptedAt)}, "")
		}
		t.conv.SetFlag(store.FlagGhostAttempt)
	}

	// 6./7. policy
	t.decide(in)
}

func (t *turn) recordRules(in nlu.Result) {
	// The reasons quote the message ("address: landmark ... number 98..."),
	// so they are masked like the message itself.
	reasons := make([]string, len(in.Reasons))
	for i, r := range in.Reasons {
		reasons[i] = t.vault.Mask(r)
	}
	tr := TraceRules{Reasons: reasons, Confident: in.Confident}
	for _, i := range in.Intents {
		tr.Intents = append(tr.Intents, string(i.Name))
	}
	if in.Date != nil {
		if d, ok := t.resolveDate(in.Date); ok {
			tr.Date = d.Format("2006-01-02")
		} else {
			tr.Date = in.Date.Raw
		}
	}
	if in.Slot != nil {
		tr.Slot = *in.Slot
	}
	if a := in.Address; a != nil {
		tr.Address = map[string]string{"line1": t.vault.Mask(a.Line1), "landmark": t.vault.Mask(a.Landmark), "pincode": a.Pincode}
	}
	t.trace.Rules = tr
	if t.inbound != nil {
		masked := in
		masked.Reasons = reasons
		masked.Text = t.vault.Mask(in.Text)
		if masked.Address != nil {
			a := *masked.Address
			a.Line1, a.Landmark = t.vault.Mask(a.Line1), t.vault.Mask(a.Landmark)
			masked.Address = &a
		}
		b, _ := json.Marshal(masked)
		conf := 0.0
		if in.Confident {
			conf = 1
		}
		if err := store.InsertNLUResult(t.ctx, t.e.st.Pool, t.inbound.ID, "rules", b, conf, 0); err != nil {
			t.e.log.Warn("nlu_results insert", "err", err)
		}
	}
}

// ---- sending ---------------------------------------------------------------

func (t *turn) baseVars() templates.Vars {
	return templates.Vars{
		FirstName: firstName(t.ndr.CustomerName), Brand: t.ndr.Brand, Item: t.ndr.ItemNames(),
		CODAmount: float64(t.ndr.CODAmount), OpsContact: t.brand.OpsContact,
	}
}

func mergeVars(base, v templates.Vars) templates.Vars {
	if !v.Date.IsZero() {
		base.Date = v.Date
	}
	if v.Slot != "" {
		base.Slot = v.Slot
	}
	if v.Options != nil {
		base.Options = v.Options
	}
	if v.SlotOptions != nil {
		base.SlotOptions = v.SlotOptions
	}
	if v.Line1 != "" {
		base.Line1 = v.Line1
	}
	if v.Landmark != "" {
		base.Landmark = v.Landmark
	}
	if v.Pincode != "" {
		base.Pincode = v.Pincode
	}
	if v.City != "" {
		base.City = v.City
	}
	if v.NewCity != "" {
		base.NewCity = v.NewCity
	}
	if v.PaymentLink != "" {
		base.PaymentLink = v.PaymentLink
	}
	if !v.MaxDay.IsZero() {
		base.MaxDay = v.MaxDay
	}
	return base
}

func (t *turn) sayAll(rs []reply) {
	for _, r := range rs {
		t.say(r)
	}
}

// say renders and sends one reply through the gateway. A blocked send is
// recorded (gateway timeline) and skipped.
func (t *turn) say(r reply) {
	lang := t.lang()
	text := r.free
	tid := string(r.id)
	if text == "" {
		out, err := t.e.tpl.RenderFull(r.id, lang, t.brand.Tone, mergeVars(t.baseVars(), r.vars))
		if err != nil {
			t.e.log.Error("render template", "template_id", r.id, "lang", lang, "err", err)
			return
		}
		text = out.Text
		if r.appendHint != "" {
			if h, err := t.e.tpl.Render(templates.LangHint, r.appendHint, "", t.baseVars()); err == nil && h != "" {
				text += "\n" + h
			}
		}
	} else {
		tid = ""
	}
	m := channels.OutMessage{
		Sender: store.SenderAgent, Text: text, TemplateID: tid, Language: lang, Chips: r.chips, Card: r.card,
		Final: r.final, EchoesCustomerText: r.echoes, ForbiddenPhrases: t.brand.ForbiddenPhrases,
		Draft: t.brand.Autonomy == brands.AutonomyDraftOnly,
	}
	if t.inbound != nil {
		m.InReplyTo = t.inbound.ID
	}
	sent, err := t.e.cfg.Gateway.Send(t.ctx, t.conv, channels.Recipient{PhoneHash: t.phoneHash, Vault: t.vault}, m)
	if err != nil {
		if errors.Is(err, channels.ErrPromise) && r.free != "" {
			// Free text tripped the promise guard: the safe template instead.
			t.check("promise_guard", false, "llm reply blocked; NO_PROMISE_OFFER sent instead")
			t.say(reply{id: templates.NoPromiseOffer, chips: chips(lang, "deliver", "return")})
			return
		}
		t.e.log.Info("reply not sent", "conversation_id", t.conv.ID, "template_id", tid, "reason", err.Error())
		return
	}
	t.out = append(t.out, sent)
	t.conv.LastActivityAt = t.now
	if t.trace != nil {
		if t.trace.TemplateID == "" {
			t.trace.TemplateID = tid
		} else if tid != "" {
			t.trace.TemplateID += "+" + tid
		}
	}
}

func (t *turn) sent() []store.Message { return onlySent(t.out) }

func onlySent(ms []store.Message) []store.Message {
	out := make([]store.Message, 0, len(ms))
	for _, m := range ms {
		if m.Status == store.MessageSent {
			out = append(out, m)
		}
	}
	return out
}

// event appends a (masked) timeline event and publishes it.
func (t *turn) event(actor, typ string, payload any, corr string) {
	t.e.appendEvent(t.ctx, t.conv, actor, typ, payload, corr)
}

func (e *Engine) appendEvent(ctx context.Context, conv store.Conversation, actor, typ string, payload any, corr string) {
	cid := conv.ID
	at := e.clock.Now()
	id, err := store.Append(context.WithoutCancel(ctx), e.st.Pool, store.Event{
		ConversationID: &cid, AWB: conv.AWB, At: at, Actor: actor, Type: typ, Payload: payload, CorrelationID: corr,
	})
	if err != nil {
		e.log.Warn("timeline append failed", "type", typ, "err", err)
		return
	}
	b, _ := json.Marshal(payload)
	if len(b) == 0 || string(b) == "null" {
		b = []byte("{}")
	}
	e.cfg.Broker.Publish(channels.Event{Type: channels.EventTimelineAppended, ConversationID: conv.ID, Brand: conv.Brand, At: at,
		Data: channels.TimelineEvent{ConversationID: conv.ID, Event: channels.TimelineEntry{ID: id, At: at, Actor: actor, Type: typ,
			Payload: b, CorrelationID: corr}}})
}

func (e *Engine) publishMessage(conv store.Conversation, m store.Message) {
	e.cfg.Broker.Publish(channels.Event{Type: channels.EventMessageCreated, ConversationID: conv.ID, Brand: conv.Brand, At: m.CreatedAt,
		Data: channels.MessageEvent{ConversationID: conv.ID, Message: m}})
}

func (e *Engine) publishConv(conv store.Conversation) {
	e.cfg.Broker.Publish(channels.Event{Type: channels.EventConversationUpdated, ConversationID: conv.ID, Brand: conv.Brand,
		At: conv.UpdatedAt, Data: conv})
}

// persist saves the conversation (engine-owned columns) and publishes it.
func (t *turn) persist() error {
	t.conv.Slots = t.slots.encode()
	prev := t.startState
	saved, err := store.SaveConversation(context.WithoutCancel(t.ctx), t.e.st.Pool, t.conv, t.e.clock.Now())
	if err != nil {
		return err
	}
	if saved.State != prev {
		t.e.appendEvent(t.ctx, saved, store.ActorSystem, "state.changed", map[string]any{"from": prev, "to": saved.State}, "")
	}
	t.conv = saved
	t.startState = saved.State
	t.e.publishConv(saved)
	return nil
}

// cancelTimers clears the no-reply reminder/handoff (the customer replied).
func (t *turn) cancelTimers() {
	if t.conv.ReminderAt == nil && t.conv.HandoffAt == nil {
		return
	}
	t.conv.ReminderAt, t.conv.HandoffAt = nil, nil
	if err := t.e.sched.Cancel(t.ctx, t.conv.ID); err != nil {
		t.e.log.Warn("cancel timers", "conversation_id", t.conv.ID, "err", err)
	}
}

func (t *turn) today() time.Time {
	n := t.now.In(clock.IST)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, clock.IST)
}

// history returns the last n messages, masked, for the LLM.
func (t *turn) history(n int) []Turn {
	ms, err := store.ListMessages(t.ctx, t.e.st.Pool, t.conv.ID)
	if err != nil {
		return nil
	}
	var out []Turn
	for _, m := range ms {
		if m.Status == store.MessageDraft {
			continue
		}
		role := "agent"
		if m.Direction == store.DirectionIn {
			role = "customer"
		}
		// Re-mask with this turn's vault (not the stored masked_text): the
		// placeholders in the prompt must be ones this vault issued, so the
		// LLM's <ADDR_NUM_1> unmasks to the right value.
		out = append(out, Turn{Role: role, Text: t.vault.Mask(m.Text)})
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

func (t *turn) shipment() (tms.Shipment, error) {
	c, err := t.client()
	if err != nil {
		return tms.Shipment{}, err
	}
	ctx, cancel := context.WithTimeout(t.ctx, t.e.cfg.TurnDeadline)
	defer cancel()
	sh, err := c.GetShipment(ctx, tms.P0, t.conv.AWB)
	t.tmsCall("GET", "/v1/shipments/"+t.conv.AWB, statusOf(err), 1, "")
	return sh, err
}

func statusOf(err error) int {
	if err == nil {
		return 200
	}
	var ve *tms.ValidationError
	var ae *tms.APIError
	switch {
	case errors.As(err, &ve):
		return ve.Status
	case errors.As(err, &ae):
		return ae.Status
	}
	return 0
}
