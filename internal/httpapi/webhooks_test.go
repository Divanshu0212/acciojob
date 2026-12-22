package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/httpapi"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/jobs/jobstest"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

type recIngester struct {
	mu   sync.Mutex
	ndrs []tms.NDR
}

func (r *recIngester) HandleWebhook(_ context.Context, ndrs []tms.NDR) (ingest.IngestResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ndrs = append(r.ndrs, ndrs...)
	return ingest.IngestResult{Received: len(ndrs), New: len(ndrs)}, nil
}

func webhookServer(t *testing.T, ing httpapi.WebhookIngester, secret string, logs io.Writer) *httptest.Server {
	t.Helper()
	if logs == nil {
		logs = io.Discard
	}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	h := httpapi.NewRouter(httpapi.Deps{Logger: log, Modules: []httpapi.Module{
		&httpapi.WebhookModule{Ingester: ing, Secret: secret, Logger: log},
	}})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, url string, body any, hdr map[string]string) (int, map[string]any) {
	t.Helper()
	var b []byte
	switch v := body.(type) {
	case string:
		b = []byte(v)
	default:
		b, _ = json.Marshal(v)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

var sampleNDR = map[string]any{
	"ndr_id": "NDR0001", "awb": "DLVTEST0001", "brand": "Plum", "reason_code": "COD_NOT_READY",
	"courier_remark": "no cash", "attempt_no": 2, "attempted_at": "2026-12-21T20:30:00Z", "payment_mode": "COD",
	"cod_amount": 999, "customer": map[string]any{"name": "Secret Person", "phone": "9876543210", "preferred_language": nil},
	"address": map[string]any{"line1": "12 MG Road", "city": "Pune", "pincode": "411001"}, "items": []any{},
}

func TestWebhookSecret(t *testing.T) {
	const secret = "s3cret-s3cret-s3cret"
	ing := &recIngester{}
	srv := webhookServer(t, ing, secret, nil)
	url := srv.URL + "/webhooks/tms"

	code, _ := post(t, url, sampleNDR, nil)
	assert.Equal(t, http.StatusUnauthorized, code)
	code, _ = post(t, url, sampleNDR, map[string]string{"X-Webhook-Secret": "wrong"})
	assert.Equal(t, http.StatusUnauthorized, code)
	code, _ = post(t, url+"?token=wrong", sampleNDR, nil)
	assert.Equal(t, http.StatusUnauthorized, code)
	assert.Empty(t, ing.ndrs)

	code, _ = post(t, url, sampleNDR, map[string]string{"X-Webhook-Secret": secret})
	assert.Equal(t, http.StatusOK, code)
	code, _ = post(t, url, sampleNDR, map[string]string{"Authorization": "Bearer " + secret})
	assert.Equal(t, http.StatusOK, code)
	code, _ = post(t, httpapi.WebhookURL(srv.URL+"/", secret), sampleNDR, nil)
	assert.Equal(t, http.StatusOK, code, "the registered URL carries ?token=")
	assert.Len(t, ing.ndrs, 3)

	// No secret configured: open.
	open := webhookServer(t, &recIngester{}, "", nil)
	code, _ = post(t, open.URL+"/webhooks/tms", sampleNDR, nil)
	assert.Equal(t, http.StatusOK, code)
}

func TestWebhookShapes(t *testing.T) {
	ing := &recIngester{}
	var logs bytes.Buffer
	var mu sync.Mutex
	srv := webhookServer(t, ing, "", writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logs.Write(p)
	}))
	url := srv.URL + "/webhooks/tms"

	code, out := post(t, url, map[string]any{"event": "ndr.created", "data": sampleNDR}, nil)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "ndr.created", out["event"])
	assert.EqualValues(t, 1, out["accepted"])
	code, _ = post(t, url, sampleNDR, nil)
	assert.Equal(t, http.StatusOK, code)
	code, out = post(t, url, map[string]any{"type": "ndr.created", "data": []any{sampleNDR, sampleNDR}}, nil)
	assert.Equal(t, http.StatusOK, code)
	assert.EqualValues(t, 2, out["accepted"])
	code, _ = post(t, url, map[string]any{"event": "ndr.created", "payload": map[string]any{"ndr": sampleNDR}}, nil)
	assert.Equal(t, http.StatusOK, code)
	code, _ = post(t, url, []any{sampleNDR}, nil)
	assert.Equal(t, http.StatusOK, code)
	require.Len(t, ing.ndrs, 6)
	n := ing.ndrs[0]
	assert.Equal(t, "NDR0001", n.NDRID)
	assert.Equal(t, 999, n.CODAmount)
	assert.Equal(t, 2, n.AttemptNo)
	assert.Equal(t, time.Date(2026, 12, 21, 20, 30, 0, 0, time.UTC), n.AttemptedAt.UTC())

	// Unknown shape: acknowledged, logged by keys only (no values).
	code, out = post(t, url, map[string]any{"event": "shipment.updated", "data": map[string]any{"awb": "X1", "phone": "9876543210", "name": "Secret Person"}}, nil)
	assert.Equal(t, http.StatusAccepted, code)
	assert.Equal(t, true, out["ignored"])
	mu.Lock()
	l := logs.String()
	mu.Unlock()
	assert.Contains(t, l, "unrecognised payload")
	assert.Contains(t, l, "phone:string")
	assert.NotContains(t, l, "9876543210")
	assert.NotContains(t, l, "Secret Person")

	code, _ = post(t, url, "{not json", nil)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = post(t, url, map[string]any{"ndr_id": "X", "awb": "Y", "attempted_at": "not-a-time"}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	assert.Len(t, ing.ndrs, 6)
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestWebhookDisabledMountsNothing(t *testing.T) {
	h := httpapi.NewRouter(httpapi.Deps{Modules: []httpapi.Module{httpapi.NewWebhookModule(nil, "", nil)}})
	srv := httptest.NewServer(h)
	defer srv.Close()
	code, _ := post(t, srv.URL+"/webhooks/tms", sampleNDR, nil)
	assert.Equal(t, http.StatusNotFound, code)
}

func TestWebhookDedupesWithPolling(t *testing.T) {
	env := jobstest.New(t, jobstest.Options{NDRsPerTenant: 10})
	ing, err := ingest.New(ingest.Config{
		Store: env.Store, Registry: env.Registry, Tenants: env.Tenants, APIKey: env.Tenant.APIKey, Secret: jobstest.Secret,
		Window: config.ContactWindow{Start: 8 * time.Hour, End: 21 * time.Hour}, PagePause: -1, Clock: env.Clock, Logger: env.Log,
	})
	require.NoError(t, err)
	srv := webhookServer(t, ing, "", nil)
	url := srv.URL + "/webhooks/tms"
	feed := env.FeedNDRs()

	code, out := post(t, url, map[string]any{"event": "ndr.created", "data": feed[0]}, nil)
	require.Equal(t, http.StatusOK, code)
	assert.EqualValues(t, 1, out["new"])
	code, out = post(t, url, map[string]any{"event": "ndr.created", "data": feed[0]}, nil)
	require.Equal(t, http.StatusOK, code)
	assert.EqualValues(t, 0, out["new"], "redelivery is a no-op")
	assert.EqualValues(t, 1, out["updated"])

	res, err := ing.Poll(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 9, res.New)
	assert.Equal(t, 1, res.Updated)
	assert.Equal(t, 10, env.CountRows(`SELECT count(*) FROM ndr_events`))
	assert.Equal(t, 1, env.CountRows(`SELECT count(*) FROM ndr_events WHERE ndr_id = $1 AND source = 'webhook'`, feed[0].NDRID))

	// The webhook after the poll is still one row.
	code, out = post(t, url, feed[1], nil)
	require.Equal(t, http.StatusOK, code)
	assert.EqualValues(t, 0, out["new"])
	assert.Equal(t, 10, env.CountRows(`SELECT count(*) FROM ndr_events`))
	assert.False(t, strings.Contains(env.Logs.String(), feed[0].Customer.Phone))
}

// Hosting platforms generate base64 secrets: "+" in a query string means a
// space, so the registered URL must escape the secret.
func TestWebhookURLEscapesSecret(t *testing.T) {
	const secret = "a+b/c==0123456789"
	u, err := url.Parse(httpapi.WebhookURL("https://ndr.example.org/", secret))
	require.NoError(t, err)
	assert.Equal(t, "/webhooks/tms", u.Path)
	assert.Equal(t, secret, u.Query().Get("token"))
}
