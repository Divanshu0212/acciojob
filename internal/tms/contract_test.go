package tms_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/tms"
)

// fixture mirrors cmd/probe's output format.
type fixture struct {
	Name           string          `json:"name"`
	Kind           string          `json:"kind"`
	Method         string          `json:"method"`
	Path           string          `json:"path"`
	IdempotencyKey string          `json:"idempotency_key"`
	RequestBody    json.RawMessage `json:"request_body"`
	Status         int             `json:"status"`
	RetryAfter     string          `json:"retry_after"`
	Attempts       int             `json:"attempts"`
	Body           json.RawMessage `json:"body"`
	Note           string          `json:"note"`
}

func loadFixtures(t *testing.T) []fixture {
	t.Helper()
	paths, err := filepath.Glob("testdata/fixtures/*.json")
	require.NoError(t, err)
	require.NotEmpty(t, paths, "run go run ./cmd/probe -writes to record fixtures")
	var out []fixture
	for _, p := range paths {
		b, err := os.ReadFile(p)
		require.NoError(t, err)
		var f fixture
		require.NoError(t, json.Unmarshal(b, &f), p)
		out = append(out, f)
	}
	return out
}

func strictDecode(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// Every recorded body decodes into our types with no unknown fields.
func TestFixturesDecodeStrictly(t *testing.T) {
	for _, f := range loadFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			var err error
			switch f.Kind {
			case "ndr_page":
				var v tms.NDRPage
				err = strictDecode(f.Body, &v)
			case "ndr":
				var v tms.NDR
				err = strictDecode(f.Body, &v)
			case "shipment":
				var v tms.Shipment
				err = strictDecode(f.Body, &v)
			case "write":
				var v tms.WriteResult
				err = strictDecode(f.Body, &v)
			case "pincode":
				var v tms.PincodeResult
				err = strictDecode(f.Body, &v)
			case "tenant":
				var v tms.Tenant
				err = strictDecode(f.Body, &v)
			case "webhook":
				var v tms.WebhookRegistration
				err = strictDecode(f.Body, &v)
			case "error":
				var v struct {
					Error struct {
						Code    string `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
				}
				err = strictDecode(f.Body, &v)
				assert.NotEmpty(t, v.Error.Code)
			default:
				t.Fatalf("unknown kind %q", f.Kind)
			}
			require.NoError(t, err)
		})
	}
}

// No fixture leaks PII or a key.
func TestFixturesRedacted(t *testing.T) {
	phone := regexp.MustCompile(`"phone":\s*"(\d+)"`)
	for _, f := range loadFixtures(t) {
		var compact bytes.Buffer
		require.NoError(t, json.Compact(&compact, f.Body))
		body := compact.String()
		for _, m := range phone.FindAllStringSubmatch(body, -1) {
			assert.Equal(t, "9000000000", m[1], f.Name)
		}
		assert.NotContains(t, body, "sk_", f.Name)
		var anyBody any
		_ = json.Unmarshal(f.Body, &anyBody)
		walkCustomers(anyBody, func(name string) { assert.Equal(t, "Test Customer", name, f.Name) })
		if f.Kind == "tenant" {
			assert.Contains(t, body, `"api_key":"REDACTED"`)
		}
	}
}

func walkCustomers(v any, fn func(string)) {
	switch t := v.(type) {
	case map[string]any:
		for k, c := range t {
			if k == "customer" {
				if m, ok := c.(map[string]any); ok {
					if n, ok := m["name"].(string); ok {
						fn(n)
					}
				}
			}
			walkCustomers(c, fn)
		}
	case []any:
		for _, c := range t {
			walkCustomers(c, fn)
		}
	}
}

// Replays each recorded response through the real client method and checks
// the result type / error class.
func TestFixturesReplayThroughClient(t *testing.T) {
	for _, f := range loadFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			var gotMethod, gotURI, gotKey string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod, gotURI, gotKey = r.Method, r.URL.RequestURI(), r.Header.Get("Idempotency-Key")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(f.Status)
				_, _ = w.Write(f.Body)
			}))
			defer srv.Close()
			pol := fastPolicy
			pol.MaxAttempts = 1
			c := tms.New(srv.URL, "replay-key", tms.WithRPM(60000), tms.WithBurst(100), tms.WithRetryPolicy(pol))
			defer c.Close()
			ctx := context.Background()

			u, err := url.Parse(f.Path)
			require.NoError(t, err)
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			awb := ""
			if len(parts) >= 3 && parts[1] == "shipments" {
				awb = parts[2]
			}
			key := f.IdempotencyKey
			if key == "" {
				key = "replay"
			}

			var callErr error
			var got any
			switch {
			case f.Kind == "tenant":
				_, callErr = tms.CreateTenant(ctx, srv.URL, "x")
			case u.Path == "/v1/ndr" && u.Query().Get("awb") != "":
				got, callErr = c.GetNDRByAWB(ctx, tms.P0, u.Query().Get("awb"))
			case u.Path == "/v1/ndr":
				q := u.Query()
				got, callErr = c.ListNDR(ctx, tms.P2, q.Get("status"), atoi(q.Get("page")), atoi(q.Get("per_page")))
			case strings.HasPrefix(u.Path, "/v1/pincodes/"):
				got, callErr = c.Pincode(ctx, tms.P0, parts[2])
			case u.Path == "/v1/sandbox/ndr":
				got, callErr = c.CreateSandboxNDR(ctx, tms.P0, tms.SandboxNDRReq{ReasonCode: "ADDRESS_ISSUE", Language: "hi", CustomerName: "Test Customer"})
			case u.Path == "/v1/webhooks":
				callErr = c.RegisterWebhook(ctx, tms.P1, "https://example.com/webhooks/tms")
			case len(parts) == 3:
				got, callErr = c.GetShipment(ctx, tms.P0, awb)
			case len(parts) == 4:
				var req map[string]any
				_ = json.Unmarshal(f.RequestBody, &req)
				switch parts[3] {
				case "reattempt":
					got, callErr = c.Reattempt(ctx, tms.P1, awb, tms.ReattemptReq{Date: str(req["date"]), Slot: str(req["slot"]), Note: str(req["note"])}, key)
				case "address":
					ar := tms.AddressReq{Line1: str(req["line1"]), City: str(req["city"]), Pincode: str(req["pincode"])}
					if lm, ok := req["landmark"].(string); ok {
						ar.Landmark = &lm
					}
					got, callErr = c.UpdateAddress(ctx, tms.P1, awb, ar, key)
				case "payment-mode":
					got, callErr = c.SwitchPrepaid(ctx, tms.P1, awb, key)
				case "rto":
					got, callErr = c.ConfirmRTO(ctx, tms.P1, awb, tms.RTOReq{Reason: str(req["reason"])}, key)
				case "opt-out":
					got, callErr = c.OptOut(ctx, tms.P1, awb, key)
				default:
					t.Fatalf("unmapped write %s", f.Path)
				}
			default:
				t.Fatalf("unmapped fixture path %s", f.Path)
			}

			if f.Name == "no_auth_401" {
				// Recorded without a key; the client always sends one.
				require.ErrorIs(t, callErr, tms.ErrUnauthorized)
				return
			}
			// The client answers non-6-digit pincodes locally.
			if strings.HasPrefix(u.Path, "/v1/pincodes/") && len(parts[2]) != 6 {
				require.NoError(t, callErr)
				assert.Equal(t, tms.PincodeResult{Pincode: parts[2]}, got)
				return
			}
			if f.Kind != "tenant" {
				assert.Equal(t, f.Method, gotMethod)
				gu, _ := url.Parse(gotURI)
				assert.Equal(t, u.Path, gu.Path)
				assert.Equal(t, u.Query(), gu.Query())
				if f.Method == http.MethodPost && len(parts) == 4 {
					assert.Equal(t, key, gotKey, "writes always carry the key")
				}
			}

			switch {
			case f.Status == 401:
				assert.ErrorIs(t, callErr, tms.ErrUnauthorized)
			case f.Status == 404:
				assert.ErrorIs(t, callErr, tms.ErrNotFound)
			case f.Status == 409:
				assert.ErrorIs(t, callErr, tms.ErrOptedOut)
			case f.Status == 422:
				var ve *tms.ValidationError
				require.ErrorAs(t, callErr, &ve)
				var eb struct {
					Error struct{ Code, Message string }
				}
				_ = json.Unmarshal(f.Body, &eb)
				assert.Equal(t, eb.Error.Code, ve.Code)
				assert.Equal(t, eb.Error.Message, ve.Message)
				if ve.Code == tms.CodeBadDate {
					_, _, ok := ve.DateWindow()
					assert.True(t, ok)
				}
			case f.Status/100 == 2:
				var pg tms.NDRPage
				_ = json.Unmarshal(f.Body, &pg)
				if u.Path == "/v1/ndr" && u.Query().Get("awb") != "" && len(pg.Data) == 0 {
					assert.ErrorIs(t, callErr, tms.ErrNotFound)
					return
				}
				require.NoError(t, callErr)
				if got != nil {
					assertRoundTrip(t, f, got)
				}
			default:
				t.Fatalf("unexpected recorded status %d", f.Status)
			}
		})
	}
}

// assertRoundTrip checks key fields survived decoding.
func assertRoundTrip(t *testing.T, f fixture, got any) {
	t.Helper()
	switch v := got.(type) {
	case tms.Shipment:
		assert.NotEmpty(t, v.AWB)
		assert.NotEmpty(t, v.Timeline)
		assert.False(t, v.Timeline[0].At.IsZero())
	case tms.WriteResult:
		assert.NotEmpty(t, v.AWB)
		assert.NotEmpty(t, v.Status)
	case tms.NDR:
		assert.NotEmpty(t, v.NDRID)
		assert.False(t, v.AttemptedAt.IsZero())
	case tms.NDRPage:
		assert.Positive(t, v.Page)
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}
