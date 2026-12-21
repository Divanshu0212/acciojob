package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/httpapi"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func TestChatTokens(t *testing.T) {
	a := httpapi.ChatToken("secret-one-secret-one-secret-one-00", "11111111-1111-1111-1111-111111111111")
	assert.Equal(t, a, httpapi.ChatToken("secret-one-secret-one-secret-one-00", "11111111-1111-1111-1111-111111111111"))
	assert.NotEqual(t, a, httpapi.ChatToken("secret-one-secret-one-secret-one-00", "11111111-1111-1111-1111-111111111112"))
	assert.NotEqual(t, a, httpapi.ChatToken("secret-two-secret-two-secret-two-00", "11111111-1111-1111-1111-111111111111"))
	assert.True(t, httpapi.ValidChatToken("secret-one-secret-one-secret-one-00", "11111111-1111-1111-1111-111111111111", a))
	assert.False(t, httpapi.ValidChatToken("secret-one-secret-one-secret-one-00", "11111111-1111-1111-1111-111111111111", ""))
	assert.Equal(t, "https://x.test/c/abc?t="+httpapi.ChatToken("s", "abc"), httpapi.ChatURL("https://x.test/", "s", "abc"))
	assert.Equal(t, "/c/abc?t="+httpapi.ChatToken("s", "abc"), httpapi.ChatURL("", "s", "abc"))
}

func TestMaskPhone(t *testing.T) {
	assert.Equal(t, "98XXXXXX01", httpapi.MaskPhone("9876543201"))
	assert.Equal(t, "98XXXXXX01", httpapi.MaskPhone("+91 98765 43201"))
	assert.Equal(t, "", httpapi.MaskPhone(""))
	assert.Equal(t, "XXX", httpapi.MaskPhone("123"))
}

func TestChatTokenRejection(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	other, _ := e.start(tms.ReasonCODNotReady)
	anon := e.anon()
	for _, p := range []string{
		"/api/chat/conversations/" + id,
		"/api/chat/conversations/" + id + "?t=wrong",
		"/api/chat/conversations/" + id + "?t=" + httpapi.ChatToken(enginetest.Secret, other),
		"/api/chat/conversations/" + id + "/stream?t=nope",
	} {
		code, b := anon.do("GET", p, nil)
		assert.Equal(t, 403, code, p)
		assert.Contains(t, string(b), "bad_token")
	}
	code, _ := anon.do("POST", "/api/chat/conversations/"+id+"/messages?t=nope", map[string]string{"text": "hi"})
	assert.Equal(t, 403, code)
	// a valid token for a conversation that does not exist
	ghost := "00000000-0000-0000-0000-000000000000"
	code, _ = anon.do("GET", chatPath(ghost, ""), nil)
	assert.Equal(t, 404, code)

	var cv struct {
		Conversation struct {
			ID        string `json:"id"`
			Brand     string `json:"brand"`
			Item      string `json:"item"`
			CODAmount int    `json:"cod_amount"`
			Language  string `json:"language"`
			State     string `json:"state"`
		} `json:"conversation"`
		Messages []tsMessage `json:"messages"`
	}
	code, b := anon.do("GET", chatPath(id, ""), nil)
	require.Equal(t, 200, code)
	strictJSON(t, b, &cv)
	assert.Equal(t, id, cv.Conversation.ID)
	assert.NotEmpty(t, cv.Conversation.Item)
	assert.Equal(t, "OPENED", cv.Conversation.State)
	require.NotEmpty(t, cv.Messages)
	assert.Equal(t, "agent", cv.Messages[0].Sender)
}

func TestChatPostAndSSEEcho(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	anon := e.anon()
	st := anon.stream(chatPath(id, "/stream"), nil)

	// ops stream sees the same turn
	ops := e.desk().stream("/api/ops/stream", nil)

	var mr struct {
		Messages []tsMessage `json:"messages"`
	}
	anon.json("POST", chatPath(id, "/messages"), map[string]string{"text": "please bring it tomorrow morning", "client_msg_id": "cm-1"}, &mr)
	require.NotEmpty(t, mr.Messages)
	for _, m := range mr.Messages {
		assert.Equal(t, "out", m.Direction, "only the agent's replies are returned")
	}

	in := st.next(t, 5*time.Second, func(ev sseEvent) bool { return ev.Name == "message" && strings.Contains(ev.Data, `"direction":"in"`) })
	var echo tsMessage
	require.NoError(t, json.Unmarshal([]byte(in.Data), &echo))
	assert.Equal(t, "please bring it tomorrow morning", echo.Text)
	assert.Equal(t, "customer", echo.Sender)
	assert.Equal(t, "webchat", echo.Channel)
	assert.NotEmpty(t, in.ID, "events carry ids")
	out := st.next(t, 5*time.Second, func(ev sseEvent) bool { return ev.Name == "message" && strings.Contains(ev.Data, mr.Messages[0].ID) })
	assert.Contains(t, out.Data, `"direction":"out"`)
	stEv := st.next(t, 5*time.Second, named("state"))
	assert.Contains(t, stEv.Data, `"state":"CONFIRMING"`)

	// duplicate delivery (same client_msg_id): replayed replies, no second turn
	var again struct {
		Messages []tsMessage `json:"messages"`
	}
	anon.json("POST", chatPath(id, "/messages"), map[string]string{"text": "please bring it tomorrow morning", "client_msg_id": "cm-1"}, &again)
	require.Len(t, again.Messages, len(mr.Messages))
	assert.Equal(t, mr.Messages[0].ID, again.Messages[0].ID)

	// ops stream: message.created, timeline.appended, conversation.updated (a ConversationSummary)
	ops.next(t, 5*time.Second, func(ev sseEvent) bool { return ev.Name == "message.created" && strings.Contains(ev.Data, echo.ID) })
	ops.next(t, 5*time.Second, named("timeline.appended"))
	cu := ops.next(t, 5*time.Second, named("conversation.updated"))
	var s tsSummary
	strictJSON(t, []byte(cu.Data), &s)
	assert.Equal(t, id, s.ID)
	assert.NotEmpty(t, s.ChatURL)
	// periodic ticks
	mt := ops.next(t, 5*time.Second, named("metrics.tick"))
	assert.Empty(t, mt.ID, "ticks are not replayable")
	var k tsKpis
	strictJSON(t, []byte(mt.Data), &k)
	rt := ops.next(t, 5*time.Second, named("resilience.tick"))
	var r tsResilience
	strictJSON(t, []byte(rt.Data), &r)

	// errors
	code, _ := anon.do("POST", chatPath(id, "/messages"), map[string]string{"text": "  "})
	assert.Equal(t, 400, code)

	// another conversation's stream does not see these events
	other, _ := e.start(tms.ReasonCODNotReady)
	st2 := anon.stream(chatPath(other, "/stream"), nil)
	// drain other's own start events (the pump is asynchronous)
	for drained := false; !drained; {
		select {
		case <-st2.events:
		case <-time.After(300 * time.Millisecond):
			drained = true
		}
	}
	anon.json("POST", chatPath(id, "/messages"), map[string]string{"text": "yes that's right", "client_msg_id": "cm-2"}, &mr)
	select {
	case ev := <-st2.events:
		t.Fatalf("leaked event %s %s", ev.Name, ev.Data)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestChatStreamReplayAndShutdown(t *testing.T) {
	e := newOpsEnv(t, enginetest.Options{})
	id, _ := e.start(tms.ReasonCustomerNotReachable)
	anon := e.anon()
	var mr struct {
		Messages []tsMessage `json:"messages"`
	}
	st := anon.stream(chatPath(id, "/stream"), nil)
	anon.json("POST", chatPath(id, "/messages"), map[string]string{"text": "tomorrow morning", "client_msg_id": "r1"}, &mr)
	first := st.next(t, 5*time.Second, named("message"))
	require.NotEmpty(t, first.ID)
	// drain this turn, then disconnect
	st.next(t, 5*time.Second, named("state"))
	st.close()

	// events published while disconnected
	anon.json("POST", chatPath(id, "/messages"), map[string]string{"text": "yes that's right", "client_msg_id": "r2"}, &mr)
	require.NotEmpty(t, mr.Messages)

	// reconnect with ?last_event_id= : everything after `first` is replayed
	re := anon.stream(chatPath(id, "/stream")+"&last_event_id="+first.ID, nil)
	got := map[string]bool{}
	deadline := time.After(5 * time.Second)
	for !got[mr.Messages[0].ID] {
		select {
		case ev := <-re.events:
			assert.NotEqual(t, first.ID, ev.ID, "already-seen event is not replayed")
			var m struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal([]byte(ev.Data), &m)
			got[m.ID] = true
		case <-deadline:
			t.Fatal("replay did not include the missed reply")
		}
	}
	// same through the Last-Event-ID header
	re2 := anon.stream(chatPath(id, "/stream"), http.Header{"Last-Event-Id": {first.ID}})
	re2.next(t, 5*time.Second, func(ev sseEvent) bool { return strings.Contains(ev.Data, mr.Messages[0].ID) })
}
