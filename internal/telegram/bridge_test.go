package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/httpapi"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

const testToken = "12345:telegram-test-token"

// fakeBot is the Bot API for one bot.
type fakeBot struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	nextID  int64
	pending []map[string]any
	sent    []sentMsg
	blocked bool
	onSend  func() // runs once a message has arrived, before it is confirmed
}

type sentMsg struct {
	Chat    int64
	Text    string
	Buttons []string
}

func newFakeBot(t *testing.T) *fakeBot {
	f := &fakeBot{t: t, nextID: 100}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeBot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+testToken+"/")
	answer := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": v}) }
	refuse := func(code int, d string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "description": d})
	}
	if !ok {
		refuse(http.StatusUnauthorized, "Unauthorized")
		return
	}
	body, _ := io.ReadAll(r.Body)
	switch method {
	case "getMe":
		answer(map[string]any{"username": "ndr_test_bot"})
	case "getUpdates":
		var in struct{ Offset int64 }
		_ = json.Unmarshal(body, &in)
		f.mu.Lock()
		out := []map[string]any{}
		for _, u := range f.pending {
			if u["update_id"].(int64) >= in.Offset {
				out = append(out, u)
			}
		}
		f.pending = out
		f.mu.Unlock()
		if len(out) == 0 {
			time.Sleep(5 * time.Millisecond) // a very short long poll
		}
		answer(out)
	case "sendMessage":
		var in struct {
			ChatID int64  `json:"chat_id"`
			Text   string `json:"text"`
			Markup struct {
				Keyboard [][]keyButton `json:"keyboard"`
			} `json:"reply_markup"`
		}
		assert.NoError(f.t, json.Unmarshal(body, &in))
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.blocked {
			refuse(http.StatusForbidden, "Forbidden: bot was blocked by the user")
			return
		}
		m := sentMsg{Chat: in.ChatID, Text: in.Text}
		for _, row := range in.Markup.Keyboard {
			m.Buttons = append(m.Buttons, row[0].Text)
		}
		f.sent = append(f.sent, m)
		if f.onSend != nil {
			f.onSend()
		}
		answer(map[string]any{})
	default:
		refuse(http.StatusNotFound, "Not Found")
	}
}

// write is a customer typing in chat; it returns the update for a replay.
func (f *fakeBot) write(chat int64, text string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	u := map[string]any{"update_id": f.nextID, "message": map[string]any{"message_id": f.nextID, "text": text,
		"chat": map[string]any{"id": chat, "type": "private"}}}
	f.pending = append(f.pending, u)
	return u
}

func (f *fakeBot) messages(chat int64) []sentMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sentMsg
	for _, m := range f.sent {
		if m.Chat == chat {
			out = append(out, m)
		}
	}
	return out
}

// wait returns the n-th message of chat (1-based) once it has arrived.
func (f *fakeBot) wait(chat int64, n int) sentMsg {
	f.t.Helper()
	require.Eventually(f.t, func() bool { return len(f.messages(chat)) >= n }, 10*time.Second, 5*time.Millisecond, "message %d never came", n)
	return f.messages(chat)[n-1]
}

// quiet asserts that nothing beyond n messages arrives.
func (f *fakeBot) quiet(chat int64, n int) {
	f.t.Helper()
	time.Sleep(300 * time.Millisecond)
	assert.Len(f.t, f.messages(chat), n)
}

func run(t *testing.T, h *enginetest.Harness, f *fakeBot) (*Bridge, context.CancelFunc) {
	t.Helper()
	b := New(Config{Token: testToken, BaseURL: f.srv.URL, Engine: h.Engine, Store: h.Store, Broker: h.Broker, Clock: h.Clock, Logger: h.Log,
		ValidToken: func(id, tok string) bool { return httpapi.ValidChatToken(enginetest.Secret, id, tok) },
		ChatToken:  func(id string) string { return httpapi.ChatToken(enginetest.Secret, id) },
		SweepEvery: 50 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	require.Eventually(t, func() bool { return b.LinkURL("00000000-0000-0000-0000-000000000000") != "" }, 5*time.Second, 5*time.Millisecond)
	return b, stop
}

func startCmd(t *testing.T, b *Bridge, conv string) string {
	t.Helper()
	link := b.LinkURL(conv)
	payload, ok := strings.CutPrefix(link, "https://t.me/ndr_test_bot?start=")
	require.True(t, ok, link)
	require.LessOrEqual(t, len(payload), 64, "Telegram's limit")
	require.Regexp(t, `^[A-Za-z0-9_-]+$`, payload)
	return "/start " + payload
}

func TestConversationOverTelegram(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	f := newFakeBot(t)
	b, stop := run(t, h, f)
	const chat = 7001
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, opener := h.Start(n.AWB)

	f.write(chat, startCmd(t, b, id))
	first := f.wait(chat, 1)
	assert.Contains(t, opener[0].Text, strings.SplitN(first.Text, "\n", 2)[0], "the opener follows the customer")
	require.NotEmpty(t, first.Buttons)

	f.write(chat, first.Buttons[1]) // tomorrow, tapped
	f.wait(chat, 2)
	up := f.write(chat, "evening")
	f.wait(chat, 3)
	f.mu.Lock()
	replay := map[string]any{"update_id": f.nextID + 1, "message": up["message"]}
	f.nextID++
	f.pending = append(f.pending, replay) // Telegram delivers the same message twice
	f.mu.Unlock()
	f.write(chat, "yes")
	done := f.wait(chat, 4)
	assert.Contains(t, done.Text, "Done")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))

	// A person takes over: the customer sees who writes.
	_, err := h.Engine.Takeover(t.Context(), id, "fatima")
	require.NoError(t, err)
	_, err = h.Engine.OpsReply(t.Context(), id, "fatima", "We are looking into it.")
	require.NoError(t, err)
	assert.Contains(t, f.wait(chat, 5).Text, "We are looking into it.")

	// A restart repeats nothing.
	stop()
	b, _ = run(t, h, f)
	f.quiet(chat, 5)

	// STOP: one confirmation, then silence, also after opening the link again.
	f.write(chat, "/stop")
	f.wait(chat, 6)
	f.write(chat, "hello?")
	f.write(chat, startCmd(t, b, id))
	f.quiet(chat, 6)
	assert.NotContains(t, h.Logs.String(), testToken)
}

// A deploy stops the server at any moment, also right after Telegram took a
// message and before it said so. The next start must not send it again.
func TestShutdownWhileSendingRepeatsNothing(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	f := newFakeBot(t)
	b, stop := run(t, h, f)
	id, _ := h.Start(h.NewNDR(tms.ReasonCustomerNotReachable, "en").AWB)
	f.mu.Lock()
	f.onSend = func() {
		go stop()
		time.Sleep(50 * time.Millisecond) // the shutdown comes before the answer
	}
	f.mu.Unlock()
	f.write(5, startCmd(t, b, id))
	f.wait(5, 1)
	stop()

	f.mu.Lock()
	f.onSend = nil
	f.mu.Unlock()
	run(t, h, f)
	f.quiet(5, 1)
	h.Send(id, "tomorrow evening")
	f.wait(5, 2) // and nothing is skipped
}

// After a restart Telegram delivers a /start again that was not confirmed
// yet. That repeats nothing; opening the link again asks again.
func TestStartDeliveredTwice(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	f := newFakeBot(t)
	b, _ := run(t, h, f)
	id, _ := h.Start(h.NewNDR(tms.ReasonCustomerNotReachable, "en").AWB)
	up := f.write(6, startCmd(t, b, id))
	first := f.wait(6, 1)
	f.mu.Lock()
	f.nextID++
	f.pending = append(f.pending, map[string]any{"update_id": f.nextID, "message": up["message"]})
	f.mu.Unlock()
	f.quiet(6, 1)

	f.write(6, startCmd(t, b, id))
	assert.Equal(t, first, f.wait(6, 2), "the open question, for a customer who lost the chat")
	f.quiet(6, 2)
}

func TestLinksAreChecked(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	f := newFakeBot(t)
	b, _ := run(t, h, f)
	id, _ := h.Start(h.NewNDR(tms.ReasonCustomerNotReachable, "en").AWB)
	other, _ := h.Start(h.NewNDR(tms.ReasonAddressIssue, "en").AWB)
	good := startCmd(t, b, id)

	forged := "/start " + startCmd(t, b, other)[7:29] + good[29:] // the other conversation with this one's token
	for i, text := range []string{"hello", "/start", "/start abc", forged} {
		chat := int64(8000 + i)
		f.write(chat, text)
		assert.Equal(t, noLink, f.wait(chat, 1).Text, text)
	}

	// The newest link wins; the chat that had it before hears nothing more.
	f.write(1, good)
	f.wait(1, 1)
	f.write(2, good)
	f.wait(2, 1)
	h.Send(id, "tomorrow evening") // written in the web chat
	f.wait(2, 2)
	f.quiet(1, 1)
}

func TestCustomerBlocksTheBot(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	f := newFakeBot(t)
	b, _ := run(t, h, f)
	id, _ := h.Start(h.NewNDR(tms.ReasonCustomerNotReachable, "en").AWB)
	f.write(9, startCmd(t, b, id))
	f.wait(9, 1)
	f.mu.Lock()
	f.blocked = true
	f.mu.Unlock()
	h.Send(id, "tomorrow evening")
	require.Eventually(t, func() bool {
		l, err := store.TelegramPending(t.Context(), h.Pool, id)
		return err == nil && len(l) == 0
	}, 5*time.Second, 10*time.Millisecond, "a blocked chat is given up")
}

func TestErrorsNeverContainTheToken(t *testing.T) {
	c := &client{base: "http://127.0.0.1:1", token: testToken, hc: &http.Client{Timeout: time.Second}}
	err := c.send(t.Context(), 1, "x", nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), testToken)

	f := newFakeBot(t)
	c = &client{base: f.srv.URL, token: "wrong", hc: http.DefaultClient}
	_, err = c.username(t.Context())
	var ae *APIError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, http.StatusUnauthorized, ae.Code)
	assert.NotContains(t, err.Error(), "wrong")
}

func TestPayloadRoundTrip(t *testing.T) {
	const id = "0a1b2c3d-4e5f-6071-8293-a4b5c6d7e8f9"
	p, err := startPayload(id, "tok")
	require.NoError(t, err)
	got, tok, ok := parsePayload(p)
	assert.True(t, ok)
	assert.Equal(t, id, got)
	assert.Equal(t, "tok", tok)
	_, err = startPayload("not-a-uuid", "tok")
	assert.Error(t, err)
}
