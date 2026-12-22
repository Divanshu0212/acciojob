package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Shared plain net/http plumbing for the Gemini and Groq REST providers.

const maxResponseBytes = 1 << 20

// postJSON POSTs body as JSON and decodes a 2xx response into out. Non-2xx
// responses become *ProviderError with a masked, truncated body excerpt.
func postJSON(ctx context.Context, hc *http.Client, provider, url string, headers map[string]string, body, out any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("llm: %s: encode request: %w", provider, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return fmt.Errorf("llm: %s: build request: %w", provider, err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("llm: %s: %w", provider, ctx.Err())
		}
		// *url.Error includes the URL; ours carry no secrets (keys go in headers).
		return &ProviderError{Provider: provider, Retryable: true, Err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return &ProviderError{Provider: provider, StatusCode: resp.StatusCode, Retryable: true, Err: err}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return httpError(provider, resp, raw, headers)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: %s: decode response: %v", ErrBadOutput, provider, err)
	}
	return nil
}

// getJSON GETs url and decodes a 2xx response into out (model listings).
func getJSON(ctx context.Context, hc *http.Client, provider, url string, headers map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("llm: %s: build request: %w", provider, err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("llm: %s: %w", provider, ctx.Err())
		}
		return &ProviderError{Provider: provider, Retryable: true, Err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*maxResponseBytes))
	if err != nil {
		return &ProviderError{Provider: provider, StatusCode: resp.StatusCode, Retryable: true, Err: err}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return httpError(provider, resp, raw, headers)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: %s: decode response: %v", ErrBadOutput, provider, err)
	}
	return nil
}

// httpError builds the *ProviderError for a non-2xx response: a truncated
// body excerpt with any secret header value scrubbed, the retry hint
// (Retry-After, Gemini RetryInfo.retryDelay, Groq "try again in" /
// x-ratelimit-reset-*), and the per-day-quota / invalid-key flags.
func httpError(provider string, resp *http.Response, raw []byte, headers map[string]string) *ProviderError {
	excerpt := scrubSecrets(strings.TrimSpace(string(raw)), headers)
	if len(excerpt) > 300 {
		excerpt = excerpt[:300]
	}
	pe := &ProviderError{
		Provider:   provider,
		StatusCode: resp.StatusCode,
		Retryable:  retryableStatus(resp.StatusCode),
		RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		Err:        errors.New(excerpt),
	}
	hint := parseErrorBody(raw)
	pe.RetryAfter = max(pe.RetryAfter, hint.retryAfter)
	if resp.StatusCode == http.StatusTooManyRequests {
		pe.DailyQuota = hint.daily
		if pe.RetryAfter == 0 {
			pe.RetryAfter = groqResetHint(resp.Header)
		}
	}
	pe.InvalidKey = resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || hint.invalidKey
	return pe
}

// scrubSecrets removes header values (API keys) from s, in case a provider
// ever echoes one back.
func scrubSecrets(s string, headers map[string]string) string {
	for _, v := range headers {
		for _, secret := range []string{v, strings.TrimPrefix(v, "Bearer ")} {
			if len(secret) >= 8 {
				s = strings.ReplaceAll(s, secret, "[redacted]")
			}
		}
	}
	return s
}

type errorHint struct {
	retryAfter time.Duration
	daily      bool
	invalidKey bool
}

var tryAgainRe = regexp.MustCompile(`(?i)try again in ([0-9hms.]+?)\.?(?:\s|$)`)

// parseErrorBody reads the Gemini (google.rpc.Status) and Groq (OpenAI
// style) error envelopes.
func parseErrorBody(raw []byte) errorHint {
	var h errorHint
	var env struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
			Code    any    `json:"code"`
			Type    string `json:"type"`
			Details []struct {
				Type       string `json:"@type"`
				RetryDelay string `json:"retryDelay"`
				Reason     string `json:"reason"`
				Violations []struct {
					QuotaID     string `json:"quotaId"`
					QuotaMetric string `json:"quotaMetric"`
				} `json:"violations"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return h
	}
	e := env.Error
	for _, d := range e.Details {
		if d.RetryDelay != "" {
			if dur, err := time.ParseDuration(d.RetryDelay); err == nil && dur > 0 {
				h.retryAfter = max(h.retryAfter, dur)
			}
		}
		if d.Reason == "API_KEY_INVALID" {
			h.invalidKey = true
		}
		for _, v := range d.Violations {
			if strings.Contains(strings.ToLower(v.QuotaID), "perday") {
				h.daily = true
			}
		}
	}
	msg := strings.ToLower(e.Message)
	if code, _ := e.Code.(string); code == "invalid_api_key" {
		h.invalidKey = true
	}
	if strings.Contains(msg, "api key not valid") || strings.Contains(msg, "invalid api key") {
		h.invalidKey = true
	}
	if strings.Contains(msg, "per day") || strings.Contains(msg, "(rpd)") || strings.Contains(msg, "(tpd)") {
		h.daily = true
	}
	if m := tryAgainRe.FindStringSubmatch(e.Message); m != nil {
		if dur, err := time.ParseDuration(strings.TrimSuffix(m[1], ".")); err == nil && dur > 0 {
			h.retryAfter = max(h.retryAfter, dur)
		}
	}
	return h
}

// groqResetHint reads Groq's x-ratelimit-reset-{requests,tokens} for the
// exhausted bucket (e.g. "2m59.56s").
func groqResetHint(h http.Header) time.Duration {
	var d time.Duration
	for _, kind := range []string{"requests", "tokens"} {
		if h.Get("x-ratelimit-remaining-"+kind) != "0" {
			continue
		}
		if v, err := time.ParseDuration(strings.TrimSpace(h.Get("x-ratelimit-reset-" + kind))); err == nil {
			d = max(d, v)
		}
	}
	return d
}

// parseRetryAfter reads a Retry-After header in seconds (fractions allowed)
// or as an HTTP date. 0 when absent or unparsable.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
		return time.Duration(f * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func defaultHTTPClient(hc *http.Client) *http.Client {
	if hc != nil {
		return hc
	}
	// No client-level timeout: the Guard's context deadline bounds every call.
	return &http.Client{}
}
