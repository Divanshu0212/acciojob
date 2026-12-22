package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Divanshu0212/acciojob/internal/llm"
)

const (
	goodGemini = "AIzaFAKE-good-gemini-key-000000"
	badGemini  = "AIzaFAKE-bad-gemini-key-1111111"
	goodGroq   = "gsk_FAKE-good-groq-key-22222222"
)

const extractionJSON = `{"language":"hinglish","intent":"reschedule","date":{"offset":1,"iso":null,"weekday":null},"slot":"evening","address":null,"yes_no":"none","confidence":0.9,"reason":"tomorrow evening"}`

func fakeGemini(t *testing.T, calls *atomic.Int32) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("key") != "" {
			t.Error("key must not travel in the URL")
		}
		if r.Header.Get("x-goog-api-key") != goodGemini {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"API_KEY_INVALID"}]}}`)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/models":
			_, _ = io.WriteString(w, `{"models":[{"name":"models/gemini-2.5-flash"},{"name":"models/gemini-2.5-flash-lite"}]}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":generateContent"):
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), "kal shaam ko bhej do") || !strings.Contains(string(raw), "responseSchema") {
				t.Errorf("unexpected request: %s", raw)
			}
			tb, _ := json.Marshal(extractionJSON)
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":`+string(tb)+`}]},"finishReason":"STOP"}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fakeGroq(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+goodGroq {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"error":{"message":"Invalid API Key","code":"invalid_api_key"}}`)
			return
		}
		switch r.URL.Path {
		case "/openai/v1/models":
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"openai/gpt-oss-20b"}]}`)
		case "/openai/v1/chat/completions":
			tb, _ := json.Marshal(extractionJSON)
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":`+string(tb)+`},"finish_reason":"stop"}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestLLMCheckTableNeverPrintsKeys(t *testing.T) {
	var calls atomic.Int32
	gem, groq := fakeGemini(t, &calls), fakeGroq(t)
	dir := t.TempDir()
	envPath := filepath.Join(dir, "test.env")
	content := "# comment\nexport LLM_PROVIDER=gemini,groq\nGEMINI_API_KEYS=\"" + goodGemini + "," + badGemini + "\"\n" +
		"GROQ_API_KEY=" + goodGroq + " # inline comment\nGEMINI_MODEL=gemini-2.5-flash-lite\nGROQ_MODEL=llama-3.3-70b-versatile\n"
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := run([]string{"-env", envPath, "-gemini-base", gem.URL, "-groq-base", groq.URL + "/openai/v1"},
		map[string]string{}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out.String(), errOut.String())
	}
	s := out.String() + errOut.String()
	for _, k := range []string{goodGemini, badGemini, goodGroq} {
		if strings.Contains(s, k) {
			t.Fatalf("key printed:\n%s", s)
		}
		if !strings.Contains(s, llm.KeyFingerprint(k)) {
			t.Fatalf("missing fingerprint row:\n%s", s)
		}
	}
	lines := strings.Split(s, "\n")
	find := func(fp string) string {
		for _, l := range lines {
			if strings.Contains(l, fp) {
				return l
			}
		}
		return ""
	}
	if l := find(llm.KeyFingerprint(goodGemini)); !strings.Contains(l, "yes (2)") || !strings.Contains(l, "yes (reschedule)") {
		t.Fatalf("good gemini row: %q", l)
	}
	if l := find(llm.KeyFingerprint(badGemini)); !strings.Contains(l, "invalid_key(400)") || !strings.Contains(l, "skipped") {
		t.Fatalf("bad gemini row: %q", l)
	}
	// llama-3.3 is not in the fake groq model list, but extraction still works.
	if l := find(llm.KeyFingerprint(goodGroq)); !strings.Contains(l, "groq") || !strings.Contains(l, " no ") || !strings.Contains(l, "yes (reschedule)") {
		t.Fatalf("groq row: %q", l)
	}
	if !strings.Contains(s, "2 of 3 keys passed") {
		t.Fatalf("summary:\n%s", s)
	}
	// One models call + one extraction for the good key, one models call for the bad one.
	if calls.Load() != 3 {
		t.Fatalf("gemini calls = %d", calls.Load())
	}
}

func TestLLMCheckExitsNonZeroWhenNoKeyWorks(t *testing.T) {
	var calls atomic.Int32
	gem := fakeGemini(t, &calls)
	var out, errOut bytes.Buffer
	code := run([]string{"-env", filepath.Join(t.TempDir(), "missing.env")}, map[string]string{}, &out, &errOut)
	if code != 2 {
		t.Fatalf("missing explicit env file: exit %d", code)
	}
	out.Reset()
	code = run([]string{"-gemini-base", gem.URL}, map[string]string{"GEMINI_API_KEY": badGemini}, &out, &errOut)
	if code != 1 || strings.Contains(out.String(), badGemini) {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	out.Reset()
	if code := run(nil, map[string]string{}, &out, &errOut); code != 1 || !strings.Contains(out.String(), "no Gemini or Groq keys") {
		t.Fatalf("no keys: exit %d %s", code, out.String())
	}
}
