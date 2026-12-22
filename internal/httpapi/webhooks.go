package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// WebhookIngester is the slice of *ingest.Ingestor the webhook needs.
type WebhookIngester interface {
	HandleWebhook(ctx context.Context, ndrs []tms.NDR) (ingest.IngestResult, error)
}

// WebhookModule mounts POST /webhooks/tms (ndr.created ingestion,
// docs/PLANNING.md §5.1). It feeds the same idempotent upsert as the
// poller, so a webhook and a poll of the same NDR are one row. Nil
// Ingester → nothing is mounted (ingestion disabled → JSON 404).
//
// The payload shape is not documented, so it accepts {event, data: NDR},
// {event, data: [NDR...]}, {ndr: NDR}, a bare NDR or an array of NDRs.
// Anything else is acknowledged (202) and logged by its keys only.
type WebhookModule struct {
	Ingester WebhookIngester
	// Secret, when set, must arrive as X-Webhook-Secret, Authorization:
	// Bearer <secret>, or ?token=<secret> (the form we register, since the
	// TMS takes only a URL). Query strings are never logged.
	Secret string
	Logger *slog.Logger
}

// NewWebhookModule builds the module; a nil ingestor (INGEST_ENABLED=false)
// mounts nothing.
func NewWebhookModule(ing *ingest.Ingestor, secret string, log *slog.Logger) *WebhookModule {
	m := &WebhookModule{Secret: secret, Logger: log}
	if ing != nil {
		m.Ingester = ing
	}
	return m
}

// WebhookURL is the URL to register with the TMS for base (PUBLIC_BASE_URL).
func WebhookURL(base, secret string) string {
	u := strings.TrimRight(base, "/") + "/webhooks/tms"
	if secret != "" {
		u += "?token=" + url.QueryEscape(secret)
	}
	return u
}

// maxWebhookBody bounds one delivery.
const maxWebhookBody = 2 << 20

// Mount implements Module.
func (m *WebhookModule) Mount(r chi.Router) {
	if m.Ingester == nil {
		return
	}
	if m.Logger == nil {
		m.Logger = slog.New(slog.DiscardHandler)
	}
	r.Route("/webhooks", func(r chi.Router) {
		r.Post("/tms", m.tms)
	})
}

func (m *WebhookModule) authorized(r *http.Request) bool {
	if m.Secret == "" {
		return true
	}
	cands := []string{r.Header.Get("X-Webhook-Secret"), r.URL.Query().Get("token")}
	if a := r.Header.Get("Authorization"); len(a) > 7 && strings.EqualFold(a[:7], "bearer ") {
		cands = append(cands, strings.TrimSpace(a[7:]))
	}
	ok := false
	for _, c := range cands {
		if c != "" && subtle.ConstantTimeCompare([]byte(c), []byte(m.Secret)) == 1 {
			ok = true
		}
	}
	return ok
}

type webhookResp struct {
	Accepted int    `json:"accepted"`
	New      int    `json:"new"`
	Updated  int    `json:"updated"`
	Invalid  int    `json:"invalid,omitempty"`
	Ignored  bool   `json:"ignored,omitempty"`
	Event    string `json:"event,omitempty"`
}

func (m *WebhookModule) tms(w http.ResponseWriter, r *http.Request) {
	if !m.authorized(r) {
		m.Logger.Warn("webhook rejected: bad or missing secret")
		WriteError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid webhook secret")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "webhook body too large")
		return
	}
	var raw any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_json", "invalid JSON body")
		return
	}
	event, objs := extractNDRs(raw)
	if len(objs) == 0 {
		m.Logger.Warn("webhook: unrecognised payload, ignored", "event", event, "shape", safety.LogMasker()(shapeOf(raw, 2)))
		WriteJSON(w, http.StatusAccepted, webhookResp{Ignored: true, Event: event})
		return
	}
	ndrs := make([]tms.NDR, 0, len(objs))
	invalid := 0
	for _, o := range objs {
		b, _ := json.Marshal(o)
		var n tms.NDR
		if err := json.Unmarshal(b, &n); err != nil || n.NDRID == "" || n.AWB == "" {
			invalid++
			continue
		}
		ndrs = append(ndrs, n)
	}
	if len(ndrs) == 0 {
		m.Logger.Warn("webhook: NDR payload could not be decoded", "event", event, "invalid", invalid,
			"shape", safety.LogMasker()(shapeOf(raw, 2)))
		WriteError(w, http.StatusUnprocessableEntity, "bad_ndr", "payload has no decodable NDR")
		return
	}
	res, err := m.Ingester.HandleWebhook(r.Context(), ndrs)
	if err != nil {
		m.Logger.Error("webhook ingest failed", "event", event, "ndrs", len(ndrs), "err", safety.LogMasker()(err.Error()))
		WriteError(w, http.StatusServiceUnavailable, "ingest_failed", "could not store the NDR; retry later")
		return
	}
	WriteJSON(w, http.StatusOK, webhookResp{Accepted: len(ndrs), New: res.New, Updated: res.Updated,
		Invalid: invalid + res.Invalid, Event: event})
}

// extractNDRs finds NDR objects in a webhook payload. event is the
// event/type field when present (truncated; not PII).
func extractNDRs(v any) (event string, out []map[string]any) {
	isNDR := func(x any) (map[string]any, bool) {
		o, ok := x.(map[string]any)
		if !ok {
			return nil, false
		}
		_, has := o["ndr_id"]
		return o, has
	}
	var walk func(x any, depth int)
	walk = func(x any, depth int) {
		if depth > 3 {
			return
		}
		if o, ok := isNDR(x); ok {
			out = append(out, o)
			return
		}
		switch t := x.(type) {
		case []any:
			for _, e := range t {
				walk(e, depth+1)
			}
		case map[string]any:
			if event == "" {
				for _, k := range []string{"event", "type", "event_type"} {
					if s, ok := t[k].(string); ok {
						event = s
						if len(event) > 64 {
							event = event[:64]
						}
						break
					}
				}
			}
			for _, k := range []string{"data", "ndr", "payload", "object", "ndrs", "items"} {
				if c, ok := t[k]; ok {
					walk(c, depth+1)
				}
			}
		}
	}
	walk(v, 0)
	return event, out
}

// shapeOf renders the structure of a JSON value (keys and types, no
// values) for logging unknown payloads.
func shapeOf(v any, depth int) string {
	switch t := v.(type) {
	case map[string]any:
		if depth <= 0 {
			return "{…}"
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			if len(k) > 40 {
				k = k[:40]
			}
			parts = append(parts, k+":"+shapeOf(t[k], depth-1))
		}
		return "{" + strings.Join(parts, ",") + "}"
	case []any:
		if len(t) == 0 {
			return "[]"
		}
		return "[" + shapeOf(t[0], depth-1) + "]"
	case string:
		return "string"
	case json.Number:
		return "number"
	case bool:
		return "bool"
	case nil:
		return "null"
	}
	return "?"
}
