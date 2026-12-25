// Package telegram carries conversations over a Telegram bot. It is a thin
// channel: inbound text goes to engine.HandleTurn like a web-chat message,
// and outbound messages are the ones the gateway already checked and stored,
// so the promise guard, STOP, takeover and the kill switch apply unchanged.
//
// A bot cannot write first. The customer opens a link
// (https://t.me/<bot>?start=<conversation + token>) that the console shows
// next to the web-chat link; from then on their Telegram chat follows that
// conversation. Off unless TELEGRAM_BOT_TOKEN is set.
//
// Updates are read by long polling, so no public URL is needed. Only one
// process may poll a bot: during a rolling deploy the second one gets a 409
// and waits.
package telegram

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// Engine is the slice of the engine the bridge uses.
type Engine interface {
	HandleTurn(ctx context.Context, convID string, in engine.InboundMessage) (engine.TurnResult, error)
}

// Config wires a Bridge.
type Config struct {
	Token   string // secret
	BaseURL string // default DefaultBaseURL
	Engine  Engine
	Store   *store.Store
	Broker  *channels.Broker
	// ValidToken checks the token of a chat link (httpapi.ValidChatToken).
	ValidToken func(convID, token string) bool
	// ChatToken makes one (httpapi.ChatToken).
	ChatToken func(convID string) string
	Clock     clock.Clock
	Logger    *slog.Logger
	HTTP      *http.Client
	// PollWait is the long-poll time (default 25s); SweepEvery re-checks for
	// undelivered messages (default 15s).
	PollWait, SweepEvery time.Duration
}

// Bridge moves messages between the engine and one Telegram bot.
type Bridge struct {
	cfg  Config
	api  *client
	log  *slog.Logger
	bot  atomic.Pointer[string] // username, once known
	kick chan string
}

// New builds a bridge; Run starts it.
func New(cfg Config) *Bridge {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.Real{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.PollWait <= 0 {
		cfg.PollWait = 25 * time.Second
	}
	if cfg.SweepEvery <= 0 {
		cfg.SweepEvery = 15 * time.Second
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: cfg.PollWait + 15*time.Second}
	}
	return &Bridge{cfg: cfg, api: &client{base: cfg.BaseURL, token: cfg.Token, hc: cfg.HTTP},
		log: cfg.Logger.With("component", "telegram"), kick: make(chan string, 256)}
}

// ---- links ----

// startPayload packs conversation id and link token into the 64 characters
// Telegram allows after ?start= (22 for the id, 24 for the token).
func startPayload(convID, token string) (string, error) {
	raw, err := hex.DecodeString(strings.ReplaceAll(convID, "-", ""))
	if err != nil || len(raw) != 16 {
		return "", errors.New("telegram: conversation id is not a uuid")
	}
	return base64.RawURLEncoding.EncodeToString(raw) + token, nil
}

func parsePayload(p string) (convID, token string, ok bool) {
	const idLen = 22
	if len(p) <= idLen {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(p[:idLen])
	if err != nil || len(raw) != 16 {
		return "", "", false
	}
	h := hex.EncodeToString(raw)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], p[idLen:], true
}

// LinkURL is the link that moves convID to Telegram; "" until the bot's name
// is known, or on a nil bridge.
func (b *Bridge) LinkURL(convID string) string {
	if b == nil || b.bot.Load() == nil {
		return ""
	}
	p, err := startPayload(convID, b.cfg.ChatToken(convID))
	if err != nil {
		return ""
	}
	return "https://t.me/" + *b.bot.Load() + "?start=" + p
}

// ---- running ----

// Run polls and delivers until ctx ends. It returns once a message that was
// on its way is noted: wait for it before closing the database.
func (b *Bridge) Run(ctx context.Context) {
	var name string
	for wait := time.Second; ; wait = min(wait*2, time.Minute) {
		var err error
		if name, err = b.api.username(ctx); err == nil && name != "" {
			break
		}
		var ae *APIError
		if errors.As(err, &ae) && (ae.Code == http.StatusUnauthorized || ae.Code == http.StatusNotFound) {
			b.log.Error("TELEGRAM_BOT_TOKEN was refused: Telegram is off")
			return
		}
		b.log.Warn("telegram is not reachable yet", "err", err)
		if !sleep(ctx, wait) {
			return
		}
	}
	b.bot.Store(&name)
	b.log.Info("telegram bot connected", "bot", name)
	var wg sync.WaitGroup
	wg.Go(func() { b.deliverLoop(ctx) })
	wg.Go(func() { b.pollLoop(ctx) })
	wg.Wait()
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ---- inbound ----

// pollLoop reads updates. A batch is acknowledged (by the next offset) only
// after every message in it was handled; a restart may repeat it, and what
// was handled before is dropped by its message id (the engine for a text,
// the link for a /start).
func (b *Bridge) pollLoop(ctx context.Context) {
	var offset int64
	for ctx.Err() == nil {
		ups, err := b.api.updates(ctx, offset, b.cfg.PollWait)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			wait := 3 * time.Second
			var ae *APIError
			if errors.As(err, &ae) {
				wait = max(ae.RetryAfter, 5*time.Second)
			}
			b.log.Warn("reading updates", "err", err)
			sleep(ctx, wait)
			continue
		}
		byChat := map[int64][]update{}
		for _, u := range ups {
			offset = max(offset, u.ID+1)
			if u.Message != nil && u.Message.Chat.Type == "private" {
				byChat[u.Message.Chat.ID] = append(byChat[u.Message.Chat.ID], u)
			}
		}
		// Chats in parallel, the messages of one chat in order.
		var wg sync.WaitGroup
		for _, us := range byChat {
			wg.Go(func() {
				for _, u := range us {
					b.inbound(ctx, u)
				}
			})
		}
		wg.Wait()
	}
}

// noLink answers somebody who found the bot without a link. It is about no
// order, so it does not go through the gateway.
const noLink = "Please open the link from your delivery message, so that we can find your order."

func (b *Bridge) inbound(ctx context.Context, u update) {
	chat := u.Message.Chat.ID
	text := strings.TrimSpace(u.Message.Text)
	if text == "" {
		text = strings.TrimSpace(u.Message.Caption)
	}
	if cmd, arg, _ := strings.Cut(text, " "); cmd == "/start" {
		b.start(ctx, chat, u.Message.ID, strings.TrimSpace(arg))
		return
	}
	switch {
	case text == "":
		text = "?" // a photo or a voice note: the agent asks again
	case strings.EqualFold(text, "/stop"):
		text = "STOP"
	}
	conv, err := store.TelegramConversation(ctx, b.cfg.Store.Pool, chat)
	if errors.Is(err, store.ErrNotFound) {
		b.plain(ctx, chat, noLink)
		return
	}
	if err != nil {
		b.log.Error("finding the conversation", "err", err)
		return
	}
	in := engine.InboundMessage{Text: b.chipValue(ctx, conv, text), Channel: "telegram", ClientMsgID: fmt.Sprintf("tg-%d-%d", chat, u.Message.ID)}
	if _, err := b.cfg.Engine.HandleTurn(ctx, conv, in); err != nil {
		b.log.Error("customer turn", "conversation_id", conv, "err", err)
	}
	b.wake(conv)
}

func (b *Bridge) start(ctx context.Context, chat, msg int64, payload string) {
	conv, token, ok := parsePayload(payload)
	if !ok || !b.cfg.ValidToken(conv, token) {
		b.plain(ctx, chat, noLink)
		return
	}
	c, err := store.GetConversation(ctx, b.cfg.Store.Pool, conv)
	if err != nil {
		b.plain(ctx, chat, noLink)
		return
	}
	if c.State == store.StateOptedOut || c.HasFlag(store.FlagOptedOut) {
		return // they said STOP: not a word, also not here
	}
	err = b.cfg.Store.WithTx(ctx, func(tx pgx.Tx) error {
		return store.LinkTelegram(ctx, tx, chat, msg, conv, b.cfg.Clock.Now())
	})
	if err != nil {
		b.log.Error("linking a chat", "conversation_id", conv, "err", err)
		return
	}
	b.log.Info("conversation moved to telegram", "conversation_id", conv)
	b.wake(conv)
}

// chipValue turns the text of a tapped button back into the value the chip
// stands for, as the web chat does.
func (b *Bridge) chipValue(ctx context.Context, conv, text string) string {
	ms, err := store.ListMessages(ctx, b.cfg.Store.Pool, conv)
	if err != nil {
		return text
	}
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].Direction != store.DirectionOut || len(ms[i].Chips) == 0 {
			continue
		}
		for _, c := range ms[i].Chips {
			if c.Label == text {
				return c.Value
			}
		}
		return text
	}
	return text
}

func (b *Bridge) plain(ctx context.Context, chat int64, text string) {
	if err := b.api.send(ctx, chat, text, nil); err != nil {
		b.log.Warn("answering a chat without a link", "err", err)
	}
}

// ---- outbound ----

// finishWithin bounds one send, and one note of it in the database.
const finishWithin = 10 * time.Second

// finish is ctx without its cancellation. A message that is on its way must
// be sent and noted as delivered also when the server is stopping, or the
// next start sends it again.
func finish(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), finishWithin)
}

func (b *Bridge) wake(conv string) {
	select {
	case b.kick <- conv:
	default: // the sweep finds it
	}
}

// deliverLoop sends stored messages in order, from one goroutine. It wakes on
// every new message and sweeps for anything it missed.
func (b *Bridge) deliverLoop(ctx context.Context) {
	events := b.cfg.Broker.Subscribe(ctx, func(e channels.Event) bool { return e.Type == channels.EventMessageCreated })
	sweep := time.NewTicker(b.cfg.SweepEvery)
	defer sweep.Stop()
	b.deliver(ctx, "")
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-events:
			if !ok {
				return
			}
			b.deliver(ctx, e.ConversationID)
		case conv := <-b.kick:
			b.deliver(ctx, conv)
		case <-sweep.C:
			b.deliver(ctx, "")
		}
	}
}

func (b *Bridge) deliver(ctx context.Context, conv string) {
	links, err := store.TelegramPending(ctx, b.cfg.Store.Pool, conv)
	if err != nil {
		if ctx.Err() == nil {
			b.log.Error("finding messages to deliver", "err", err)
		}
		return
	}
	for _, l := range links {
		if err := b.deliverTo(ctx, l); err != nil && ctx.Err() == nil {
			b.log.Warn("delivering", "conversation_id", l.ConversationID, "err", err)
		}
	}
}

func (b *Bridge) deliverTo(ctx context.Context, l store.TelegramLink) error {
	ms, err := store.ListMessages(ctx, b.cfg.Store.Pool, l.ConversationID)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if m.Seq <= l.LastSeq || m.Direction != store.DirectionOut || m.Status != store.MessageSent {
			continue
		}
		// STOP may arrive while messages wait here: after it, only the one
		// confirmation goes out.
		c, err := store.GetConversation(ctx, b.cfg.Store.Pool, l.ConversationID)
		if err != nil {
			return err
		}
		stopped := c.State == store.StateOptedOut || c.HasFlag(store.FlagOptedOut)
		if !stopped || m.TemplateID == channels.OptOutAckTemplate {
			if err := b.send(ctx, l.ChatID, m); err != nil {
				var ae *APIError
				if errors.As(err, &ae) && ae.Code == http.StatusForbidden { // blocked by the customer
					return b.note(ctx, func(ctx context.Context) error { return store.TelegramDead(ctx, b.cfg.Store.Pool, l.ChatID) })
				}
				return err // last_seq stays: the sweep tries again
			}
		}
		if err := b.note(ctx, func(ctx context.Context) error {
			return store.TelegramDelivered(ctx, b.cfg.Store.Pool, l.ChatID, m.Seq)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bridge) note(ctx context.Context, write func(context.Context) error) error {
	ctx, cancel := finish(ctx)
	defer cancel()
	return write(ctx)
}

func (b *Bridge) send(ctx context.Context, chat int64, m store.Message) error {
	text := m.Text
	if m.Sender != store.SenderAgent && m.SenderName != "" {
		text = m.SenderName + ": " + text
	}
	if m.Card != nil && m.Card.URL != "" && !strings.Contains(text, m.Card.URL) {
		text += "\n" + m.Card.URL
	}
	buttons := make([]string, 0, len(m.Chips))
	for _, c := range m.Chips {
		buttons = append(buttons, c.Label)
	}
	send := func() error {
		ctx, cancel := finish(ctx)
		defer cancel()
		return b.api.send(ctx, chat, text, buttons)
	}
	err := send()
	var ae *APIError
	if errors.As(err, &ae) && ae.RetryAfter > 0 && ae.RetryAfter <= time.Minute && sleep(ctx, ae.RetryAfter) {
		err = send()
	}
	return err
}
