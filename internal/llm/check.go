package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ListModels returns the model ids one API key can see (cmd/llmcheck):
// Gemini GET {base}/v1beta/models (paged), Groq GET {base}/models. base ""
// means the provider default. The key travels in a header, never in the
// URL, and errors carry no key material.
func ListModels(ctx context.Context, hc *http.Client, provider, base, key string) ([]string, error) {
	hc = defaultHTTPClient(hc)
	switch provider {
	case "gemini":
		if base == "" {
			base = GeminiDefaultBaseURL
		}
		base = strings.TrimRight(base, "/")
		var out []string
		token := ""
		for page := 0; page < 10; page++ {
			u := base + "/v1beta/models?pageSize=1000"
			if token != "" {
				u += "&pageToken=" + url.QueryEscape(token)
			}
			var resp struct {
				Models []struct {
					Name string `json:"name"`
				} `json:"models"`
				NextPageToken string `json:"nextPageToken"`
			}
			if err := getJSON(ctx, hc, provider, u, map[string]string{"x-goog-api-key": key}, &resp); err != nil {
				return out, err
			}
			for _, m := range resp.Models {
				out = append(out, strings.TrimPrefix(m.Name, "models/"))
			}
			if token = resp.NextPageToken; token == "" {
				break
			}
		}
		return out, nil
	case "groq":
		if base == "" {
			base = GroqDefaultBaseURL
		}
		var resp struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := getJSON(ctx, hc, provider, strings.TrimRight(base, "/")+"/models",
			map[string]string{"Authorization": "Bearer " + key}, &resp); err != nil {
			return nil, err
		}
		out := make([]string, 0, len(resp.Data))
		for _, m := range resp.Data {
			out = append(out, m.ID)
		}
		return out, nil
	}
	return nil, fmt.Errorf("llm: cannot list models for provider %q", provider)
}

// ErrorCode is a short, key-free label for an LLM error (llmcheck table,
// logs): "http_429", "invalid_key", "rate_limited", "timeout",
// "bad_output", "refusal", "truncated", "transport" or "error".
func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var pe *ProviderError
	switch {
	case errors.As(err, &pe) && pe.InvalidKey:
		return fmt.Sprintf("invalid_key(%d)", pe.StatusCode)
	case errors.As(err, &pe) && pe.StatusCode != 0:
		if pe.StatusCode == http.StatusTooManyRequests && pe.DailyQuota {
			return "http_429_daily"
		}
		return fmt.Sprintf("http_%d", pe.StatusCode)
	case errors.As(err, &pe):
		return "transport"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, ErrBadOutput):
		return "bad_output"
	case errors.Is(err, ErrRefusal):
		return "refusal"
	case errors.Is(err, ErrTruncated):
		return "truncated"
	}
	return "error"
}
