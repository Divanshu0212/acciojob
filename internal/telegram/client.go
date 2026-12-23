package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultBaseURL is the Bot API.
const DefaultBaseURL = "https://api.telegram.org"

// APIError is a refused Bot API call. It never contains the token.
type APIError struct {
	Method      string
	Code        int
	Description string
	RetryAfter  time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram: %s: %d %s", e.Method, e.Code, e.Description)
}

// client is the small part of the Bot API we need. The token is part of
// every URL, so errors are stripped of URLs before they leave this file.
type client struct {
	base, token string
	hc          *http.Client
}

type update struct {
	ID      int64 `json:"update_id"`
	Message *struct {
		ID   int64 `json:"message_id"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		Text    string `json:"text"`
		Caption string `json:"caption"`
	} `json:"message"`
}

type keyButton struct {
	Text string `json:"text"`
}

func (c *client) call(ctx context.Context, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("telegram: %s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.base, "/")+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("telegram: %s: bad base URL", method)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		var ue *url.Error // its text contains the URL, and so the token
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("telegram: %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Code        int             `json:"error_code"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&r); err != nil {
		return &APIError{Method: method, Code: resp.StatusCode, Description: "unreadable answer"}
	}
	if !r.OK {
		return &APIError{Method: method, Code: r.Code, Description: r.Description, RetryAfter: time.Duration(r.Parameters.RetryAfter) * time.Second}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(r.Result, out); err != nil {
		return fmt.Errorf("telegram: %s: unexpected result: %w", method, err)
	}
	return nil
}

func (c *client) username(ctx context.Context) (string, error) {
	var me struct {
		Username string `json:"username"`
	}
	err := c.call(ctx, "getMe", struct{}{}, &me)
	return me.Username, err
}

// updates long-polls for new messages after offset.
func (c *client) updates(ctx context.Context, offset int64, wait time.Duration) ([]update, error) {
	var out []update
	err := c.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": int(wait.Seconds()), "allowed_updates": []string{"message"}}, &out)
	return out, err
}

// send delivers plain text (no parse_mode: nothing in it is markup). Buttons
// become a one-time keyboard; without any the old keyboard goes away.
func (c *client) send(ctx context.Context, chat int64, text string, buttons []string) error {
	var markup any = map[string]any{"remove_keyboard": true}
	if len(buttons) > 0 {
		rows := make([][]keyButton, 0, len(buttons))
		for _, b := range buttons {
			rows = append(rows, []keyButton{{b}})
		}
		markup = map[string]any{"keyboard": rows, "one_time_keyboard": true, "resize_keyboard": true}
	}
	return c.call(ctx, "sendMessage", map[string]any{"chat_id": chat, "text": text, "reply_markup": markup,
		"link_preview_options": map[string]any{"is_disabled": true}}, nil)
}
