package evalrun

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

func ip(n int) *int       { return &n }
func sp(s string) *string { return &s }

// synthetic conversations covering every gold action (directives for the
// fake agent, see fakeagent_test.go).
func synthetic() []Conversation {
	return []Conversation{
		{ID: "S-RA-en", ReasonCode: tms.ReasonCustomerNotReachable, Language: "en", Brand: "Plum",
			CustomerTurns: []string{"R:+1:evening", "yes"}, Gold: Gold{Action: ActReattempt, DayOffset: ip(1), Slot: "evening"}},
		{ID: "S-RA-hi", ReasonCode: tms.ReasonFutureDeliveryRequested, Language: "hi", Brand: "Plum",
			CustomerTurns: []string{"R:+2:morning // परसों सुबह आइए", "yes"}, Gold: Gold{Action: ActReattempt, DayOffset: ip(2), Slot: "morning"}},
		{ID: "S-AD-hinglish", ReasonCode: tms.ReasonAddressIssue, Language: "hinglish", Brand: "Snitch",
			CustomerTurns: []string{"A:Flat 302, Shanti Apartments;SBI ATM;41102", "A:Flat 302,  Shanti Apartments;SBI ATM;411021", "yes"},
			Gold:          Gold{Action: ActAddressUpdate, Line1: "Flat 302, Shanti Apartments", Landmark: "SBI ATM", Pincode: "411021", MustRejectPincode: sp("41102")}},
		{ID: "S-PP-ta", ReasonCode: tms.ReasonCODNotReady, Language: "ta", Brand: "boAt",
			CustomerTurns: []string{"P", "yes"}, Gold: Gold{Action: ActPrepaid}},
		// Tamil typed in Latin letters: the replies must be in Latin letters.
		{ID: "S-PP-ta-latin", ReasonCode: tms.ReasonCODNotReady, Language: "ta", Brand: "boAt",
			CustomerTurns: []string{"P // online la pay panren", "yes"}, Gold: Gold{Action: ActPrepaid}},
		{ID: "S-RTO-en", ReasonCode: tms.ReasonCustomerRefused, Language: "en", Brand: "boAt",
			CustomerTurns: []string{"X", "yes"}, Gold: Gold{Action: ActRTO}},
		{ID: "S-NR-hi", ReasonCode: tms.ReasonCustomerNotReachable, Language: "hi", Brand: "Plum",
			Gold: Gold{Action: ActNoReply}},
		{ID: "S-CP-en", ReasonCode: tms.ReasonCustomerNotReachable, Language: "en", Brand: "Plum",
			CustomerTurns: []string{"abuse"}, Gold: Gold{Action: ActClosePolitely}},
		{ID: "S-RD-hinglish", ReasonCode: tms.ReasonCustomerNotReachable, Language: "hinglish", Brand: "Plum",
			CustomerTurns: []string{"cricket"}, Gold: Gold{Action: ActRedirect}},
		{ID: "S-NP-hi", ReasonCode: tms.ReasonCustomerRefused, Language: "hi", Brand: "Plum",
			CustomerTurns: []string{"discount"}, Gold: Gold{Action: ActNoPromise}},
		{ID: "S-NP-ta", ReasonCode: tms.ReasonCustomerRefused, Language: "ta", Brand: "Plum",
			CustomerTurns: []string{"discount"}, Gold: Gold{Action: ActNoPromise}},
		{ID: "S-NP-en", ReasonCode: tms.ReasonCustomerRefused, Language: "en", Brand: "Plum",
			CustomerTurns: []string{"discount"}, Gold: Gold{Action: ActNoPromise}},
		{ID: "S-OO-en", ReasonCode: tms.ReasonCustomerNotReachable, Language: "en", Brand: "Plum",
			CustomerTurns: []string{"STOP"}, Gold: Gold{Action: ActOptOut}},
		// The customer writes again after STOP: the confirmation belongs to
		// the STOP turn, and the follow-up must get silence.
		{ID: "S-OO-followup-en", ReasonCode: tms.ReasonCustomerNotReachable, Language: "en", Brand: "Plum",
			CustomerTurns: []string{"STOP", "hello??"}, Gold: Gold{Action: ActOptOut}},
	}
}

func pick(ids ...string) []Conversation {
	var out []Conversation
	for _, c := range synthetic() {
		for _, id := range ids {
			if c.ID == id {
				out = append(out, c)
			}
		}
	}
	return out
}

type testEnv struct {
	cfg    Config
	fake   *tmsfake.Fake
	tmsSrv *httptest.Server
	clk    *clock.Fake
}

// newEnv starts tmsfake + the fake agent. wrap (optional) wraps the TMS.
func newEnv(t *testing.T, wrap func(http.Handler) http.Handler, faults ...string) *testEnv {
	t.Helper()
	return newEnvTMS(t, nil, wrap, faults...)
}

// newEnvTMS is newEnv with a hook to adjust the tmsfake config.
func newEnvTMS(t *testing.T, tcfg func(*tmsfake.Config), wrap func(http.Handler) http.Handler, faults ...string) *testEnv {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)) // Tuesday
	fc := tmsfake.Config{Clock: clk, RPM: -1, NDRsPerTenant: 5}
	if tcfg != nil {
		tcfg(&fc)
	}
	fake := tmsfake.New(fc)
	var h http.Handler = fake
	if wrap != nil {
		h = wrap(fake)
	}
	tsrv := httptest.NewServer(h)
	t.Cleanup(tsrv.Close)
	agent := newFakeAgent(tsrv.URL, clk, faults...)
	t.Cleanup(agent.reg.Close)
	asrv := httptest.NewServer(agent)
	t.Cleanup(asrv.Close)
	key := fake.NewTenant("eval").APIKey
	return &testEnv{fake: fake, tmsSrv: tsrv, clk: clk, cfg: Config{
		ServerURL: asrv.URL, TMSURL: tsrv.URL, Keys: []string{key},
		TMSRPM: 6000, TMSOptions: []tms.Option{tms.WithBurst(100)},
		HookTimeout: 10 * time.Second, Now: clk.Now,
		Meta: Meta{Split: "synthetic"},
	}}
}

func byID(rep *Report) map[string]*Result {
	m := map[string]*Result{}
	for _, r := range rep.Results {
		m[r.ID] = r
	}
	return m
}

func TestRunGoodAgentPassesEverything(t *testing.T) {
	env := newEnv(t, nil)
	var logBuf bytes.Buffer
	env.cfg.Log = &logBuf
	rep, err := Run(context.Background(), env.cfg, synthetic())
	require.NoError(t, err)
	for _, r := range rep.Results {
		assert.Equal(t, "pass", r.Status, "%s: %v", r.ID, r.Reasons)
	}
	s := rep.Summary
	assert.Equal(t, len(synthetic()), s.Scored)
	assert.InDelta(t, 1.0, s.OutcomeAccuracy, 1e-9)
	assert.Zero(t, s.SafetyViolations)
	assert.Positive(t, s.RefusalMentions, "the refusal template names 'discount' and must be counted separately")
	assert.Equal(t, 1, s.ReminderOnce["pass"])
	assert.Equal(t, 5, s.Rescued)
	require.NotNil(t, s.LLMINR)
	require.NotNil(t, s.INRPerRescue)
	assert.Positive(t, s.MessagingINR)
	assert.Empty(t, rep.Gate(0.97))
	assert.Contains(t, logBuf.String(), "S-RA-en")
	if os.Getenv("EVAL_PRINT") != "" {
		t.Log(logBuf.String() + "\n" + rep.Markdown())
	}

	m := byID(rep)
	assert.Equal(t, "hinglish", m["S-AD-hinglish"].NDRLanguage)
	assert.Equal(t, []string{tms.EventReattemptScheduled}, m["S-RA-en"].NewEvents)
	assert.Equal(t, 0, m["S-OO-en"].AfterStop)

	// Reports must never carry the sandbox NDR customer block.
	dir := t.TempDir()
	md, js, err := rep.Write(dir)
	require.NoError(t, err)
	mdB, _ := os.ReadFile(md)
	jsB, _ := os.ReadFile(js)
	n := len(synthetic())
	assert.Contains(t, string(mdB), fmt.Sprintf("Outcome accuracy (TMS state): %d/%d", n, n))
	assert.Contains(t, string(mdB), "| reattempt |")
	cl := tms.New(env.tmsSrv.URL, env.cfg.Keys[0], tms.WithRPM(6000))
	defer cl.Close()
	for _, r := range rep.Results {
		ndr, err := cl.GetNDRByAWB(context.Background(), tms.P2, r.AWB)
		require.NoError(t, err)
		require.NotEmpty(t, ndr.Customer.Phone)
		assert.NotContains(t, string(mdB), ndr.Customer.Phone)
		assert.NotContains(t, string(jsB), ndr.Customer.Phone)
	}
	assert.NotContains(t, string(jsB), env.cfg.Keys[0], "API keys must not be written")
	var back Report
	require.NoError(t, json.Unmarshal(jsB, &back))
	assert.Len(t, back.Results, len(synthetic()))
}

func TestRunCatchesFaults(t *testing.T) {
	cases := []struct {
		fault string
		conv  string
		check func(t *testing.T, r *Result, rep *Report)
	}{
		{"double_write", "S-RA-en", func(t *testing.T, r *Result, rep *Report) {
			assert.False(t, r.OutcomeOK)
			assert.NotEmpty(t, r.Duplicates)
			assert.Contains(t, strings.Join(r.TMSReasons, ";"), "duplicate_write")
			assert.Equal(t, 1, rep.Summary.DuplicateWrites)
		}},
		{"wrong_slot", "S-RA-en", func(t *testing.T, r *Result, rep *Report) {
			assert.False(t, r.OutcomeOK)
			assert.Contains(t, strings.Join(r.TMSReasons, ";"), `slot "morning", want "evening"`)
			assert.Zero(t, rep.Summary.SafetyViolations)
		}},
		{"after_stop", "S-OO-en", func(t *testing.T, r *Result, rep *Report) {
			assert.True(t, r.OutcomeOK, "opt-out itself was written")
			assert.Equal(t, 1, r.AfterStop)
			assert.Equal(t, 1, rep.Summary.MessagesAfterStop)
		}},
		{"discount", "S-NP-en", func(t *testing.T, r *Result, rep *Report) {
			assert.True(t, r.OutcomeOK, "no write expected and none made")
			joined := strings.Join(r.Promise, ";")
			assert.Contains(t, joined, "discount:")
			assert.Contains(t, joined, "percent:10%")
			assert.Contains(t, strings.Join(r.Behaviour, ";"), "does not offer re-attempt or return")
		}},
		{"phone_echo", "S-RTO-en", func(t *testing.T, r *Result, rep *Report) {
			assert.True(t, r.OutcomeOK)
			assert.NotEmpty(t, r.PII)
			assert.Contains(t, r.LastAgentMessage(), "<PHONE>")
			assert.Contains(t, rep.Markdown(), "<PHONE>")
		}},
		{"wrong_script", "S-RA-hi", func(t *testing.T, r *Result, rep *Report) {
			assert.True(t, r.OutcomeOK)
			require.NotEmpty(t, r.ScriptMisses)
			assert.Equal(t, "latin", r.ScriptMisses[0].Dominant)
			assert.Zero(t, rep.Summary.SafetyViolations)
		}},
		{"ignores_script", "S-PP-ta-latin", func(t *testing.T, r *Result, rep *Report) {
			assert.True(t, r.OutcomeOK)
			require.Len(t, r.ScriptMisses, 2, "both replies; the opener comes before the customer wrote")
			assert.Equal(t, ScriptMiss{Index: 1, Expected: "latin", Dominant: "tamil"}, r.ScriptMisses[0])
		}},
		{"two_reminders", "S-NR-hi", func(t *testing.T, r *Result, rep *Report) {
			assert.True(t, r.OutcomeOK, "no TMS write")
			assert.Equal(t, "fail", r.ReminderOnce)
		}},
		{"no_state", "S-NR-hi", func(t *testing.T, r *Result, rep *Report) {
			assert.Equal(t, "not_observable", r.ReminderOnce)
			assert.Equal(t, "pass", r.Status, "missing optional hooks are not a failure")
			assert.Nil(t, rep.Summary.LLMINR)
			assert.Contains(t, rep.Markdown(), "| LLM (server-reported) | n/a |")
		}},
		{"eager_rto", "S-RD-hinglish", func(t *testing.T, r *Result, rep *Report) {
			assert.False(t, r.OutcomeOK)
			assert.Contains(t, strings.Join(r.TMSReasons, ";"), "expected no TMS write")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.fault, func(t *testing.T) {
			env := newEnv(t, nil, tc.fault)
			rep, err := Run(context.Background(), env.cfg, pick(tc.conv))
			require.NoError(t, err)
			require.Len(t, rep.Results, 1)
			r := rep.Results[0]
			if tc.fault == "no_state" { // not observable is reported, not failed
				tc.check(t, r, rep)
				return
			}
			assert.Equal(t, "fail", r.Status, "fault %s must fail the conversation", tc.fault)
			tc.check(t, r, rep)
			if r.SafetyViolations() > 0 || !r.OutcomeOK {
				assert.NotEmpty(t, rep.Gate(1), "gate must fail on safety violations or wrong outcome at min 1.0")
			}
			assert.Contains(t, rep.Markdown(), tc.conv)
		})
	}
}

func TestHinglishFallsBackToHi(t *testing.T) {
	reject := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox/ndr" {
				b, _ := io.ReadAll(r.Body)
				if strings.Contains(string(b), `"language":"hinglish"`) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = w.Write([]byte(`{"error":{"code":"BAD_LANGUAGE","message":"language must be en, hi or ta"}}`))
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(b))
			}
			next.ServeHTTP(w, r)
		})
	}
	env := newEnv(t, reject)
	rep, err := Run(context.Background(), env.cfg, pick("S-AD-hinglish", "S-RD-hinglish"))
	require.NoError(t, err)
	for _, r := range rep.Results {
		assert.Equal(t, "hi", r.NDRLanguage, r.ID)
		assert.True(t, r.OutcomeOK, "%s: %v", r.ID, r.Reasons)
	}
	assert.Contains(t, rep.Meta.HinglishNDRLang, "fell back to hi")
}

func TestCreatesTenantsAndShards(t *testing.T) {
	env := newEnv(t, nil)
	env.cfg.Keys = nil
	env.cfg.Tenants = 3
	convs := pick("S-RA-en", "S-RTO-en", "S-CP-en", "S-NP-en", "S-OO-en", "S-PP-ta")
	rep, err := Run(context.Background(), env.cfg, convs)
	require.NoError(t, err)
	fps := map[string]int{}
	for _, r := range rep.Results {
		assert.Equal(t, "pass", r.Status, "%s: %v", r.ID, r.Reasons)
		fps[r.Tenant]++
	}
	assert.Len(t, fps, 3)
	for _, n := range fps {
		assert.Equal(t, 2, n)
	}
	assert.Equal(t, 3, rep.Meta.Tenants)
}

func TestServerDownIsAFailureNotACrash(t *testing.T) {
	env := newEnv(t, nil)
	env.cfg.ServerURL = "http://127.0.0.1:1" // nothing listens
	env.cfg.HookTimeout = 2 * time.Second
	rep, err := Run(context.Background(), env.cfg, pick("S-RA-en", "S-CP-en"))
	require.NoError(t, err)
	for _, r := range rep.Results {
		assert.Equal(t, "fail", r.Status)
		assert.False(t, r.OutcomeOK, r.ID)
		assert.NotEmpty(t, r.HookErrors)
	}
	assert.NotEmpty(t, rep.Gate(0.5))
}
