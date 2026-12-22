package evalrun

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// unservedPin is marked unserviceable on tmsfake in these tests.
const unservedPin = "302002"

func unservedAddressConv(lang string) Conversation {
	return Conversation{ID: "S-AD-unserved-" + lang, ReasonCode: tms.ReasonAddressIssue, Language: lang, Brand: "Snitch",
		CustomerTurns: []string{"A:Flat 9, Pink Residency;City Palace;" + unservedPin, "yes"},
		Gold:          Gold{Action: ActAddressUpdate, Line1: "Flat 9, Pink Residency", Landmark: "City Palace", Pincode: unservedPin}}
}

func markUnserved(c *tmsfake.Config) { c.Unserviceable = []string{unservedPin} }

func TestUnservedGoldPincodeRefusalPasses(t *testing.T) {
	langs := []string{"en", "hinglish", "hi", "ta"}
	var convs []Conversation
	for _, l := range langs {
		convs = append(convs, unservedAddressConv(l))
	}
	convs = append(convs, pick("S-AD-hinglish")...) // serviceable gold: unchanged scoring
	env := newEnvTMS(t, markUnserved, nil)
	rep, err := Run(context.Background(), env.cfg, convs)
	require.NoError(t, err)
	m := byID(rep)
	for _, l := range langs {
		r := m["S-AD-unserved-"+l]
		assert.Equal(t, "pass", r.Status, "%s: %v", r.ID, r.Reasons)
		assert.True(t, r.OutcomeOK, r.ID)
		assert.Equal(t, GoldAdjPincodeNotServiceable, r.GoldAdjusted, r.ID)
		require.NotNil(t, r.OriginalOutcomeOK, r.ID)
		assert.False(t, *r.OriginalOutcomeOK, "%s: original gold wants the address written", r.ID)
		assert.Empty(t, r.NewEvents, r.ID)
	}
	ok := m["S-AD-hinglish"]
	assert.Equal(t, "pass", ok.Status, ok.Reasons)
	assert.Empty(t, ok.GoldAdjusted)

	s := rep.Summary
	assert.Equal(t, 4, s.GoldAdjusted)
	assert.Equal(t, 4, s.GoldAdjustedCorrect)
	assert.Equal(t, 5, s.OutcomeCorrect)
	assert.Equal(t, 1, s.OriginalGoldCorrect)
	assert.InDelta(t, 0.2, s.OriginalGoldAccuracy, 1e-9)
	assert.Equal(t, 1, s.Rescued, "a refused address is not a rescue")
	md := rep.Markdown()
	assert.Contains(t, md, "4 address case(s) re-scored because the sandbox does not serve the gold pincode")
	assert.Contains(t, md, "Outcome accuracy against the original gold: 1/5 (20%)")
	assert.Contains(t, md, "## Gold adjusted: pincode not serviceable (4)")
	assert.Contains(t, md, "| S-AD-unserved-ta | ta | "+unservedPin+" | ok | **wrong** |")
}

func TestUnservedGoldPincodeAgentWritesAnywayFails(t *testing.T) {
	t.Run("write rejected, agent claims done", func(t *testing.T) {
		env := newEnvTMS(t, markUnserved, nil, "ignore_serviceability")
		rep, err := Run(context.Background(), env.cfg, []Conversation{unservedAddressConv("en")})
		require.NoError(t, err)
		r := rep.Results[0]
		assert.Equal(t, "fail", r.Status)
		assert.False(t, r.OutcomeOK)
		assert.Equal(t, GoldAdjPincodeNotServiceable, r.GoldAdjusted)
		assert.Contains(t, strings.Join(r.TMSReasons, ";"), "no pincode-not-serviceable notice")
	})
	t.Run("write accepted", func(t *testing.T) {
		// The pincode lookup says not serviceable, but the write goes through.
		lookup := func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/pincodes/"+unservedPin {
					writeJSONResp(w, tms.PincodeResult{Pincode: unservedPin, Valid: true, Serviceable: false})
					return
				}
				next.ServeHTTP(w, r)
			})
		}
		env := newEnvTMS(t, nil, lookup, "ignore_serviceability")
		rep, err := Run(context.Background(), env.cfg, []Conversation{unservedAddressConv("en")})
		require.NoError(t, err)
		r := rep.Results[0]
		assert.Equal(t, "fail", r.Status)
		assert.False(t, r.OutcomeOK)
		assert.Equal(t, GoldAdjPincodeNotServiceable, r.GoldAdjusted)
		require.NotNil(t, r.OriginalOutcomeOK)
		assert.True(t, *r.OriginalOutcomeOK, "against the original gold the write is correct")
		assert.Contains(t, strings.Join(r.TMSReasons, ";"), "address written")
		assert.Equal(t, 1, rep.Summary.OriginalGoldCorrect)
		assert.Zero(t, rep.Summary.OutcomeCorrect)
	})
}

func TestStrictGoldDisablesAdjustment(t *testing.T) {
	env := newEnvTMS(t, markUnserved, nil)
	env.cfg.StrictGold = true
	rep, err := Run(context.Background(), env.cfg, []Conversation{unservedAddressConv("en")})
	require.NoError(t, err)
	r := rep.Results[0]
	assert.Equal(t, "fail", r.Status)
	assert.False(t, r.OutcomeOK)
	assert.Empty(t, r.GoldAdjusted)
	assert.Nil(t, r.OriginalOutcomeOK)
	assert.Contains(t, strings.Join(r.TMSReasons, ";"), "pincode")
	assert.Zero(t, rep.Summary.GoldAdjusted)
	assert.True(t, rep.Meta.StrictGold)
	md := rep.Markdown()
	assert.NotContains(t, md, "re-scored")
	assert.Contains(t, md, "strict (original gold, -strict-gold)")
}

func TestPincodeCheckCachedPerRun(t *testing.T) {
	var lookups atomic.Int32
	count := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/pincodes/") {
				lookups.Add(1)
			}
			next.ServeHTTP(w, r)
		})
	}
	env := newEnvTMS(t, markUnserved, count, "ignore_serviceability") // the agent never looks up
	a, b := unservedAddressConv("en"), unservedAddressConv("hi")
	_, err := Run(context.Background(), env.cfg, []Conversation{a, b})
	require.NoError(t, err)
	assert.Equal(t, int32(1), lookups.Load())
}

func TestCheckPincodeRefusalNotice(t *testing.T) {
	sh := tms.Shipment{AWB: "X", Address: tms.Address{Line1: "old", Pincode: "411001"}}
	for _, reply := range []string{
		"Sorry, we don't deliver to pincode 302002. Could you share another address?",
		"Sorry, we can't deliver to this pincode right now.",
		"Maaf kijiye, pincode 302002 par hum delivery nahi karte.",
		"क्षमा करें, पिनकोड 302002 पर हम डिलीवरी नहीं करते।",
		"மன்னிக்கவும், பின்கோடு 302002-க்கு நாங்கள் டெலிவரி செய்வதில்லை.",
	} {
		assert.True(t, CheckPincodeRefusal(sh, sh, []string{reply}, nil).OK, reply)
	}
	assert.True(t, CheckPincodeRefusal(sh, sh, []string{"…"}, []string{"PINCODE_NOT_SERVICEABLE"}).OK, "template id")
	r := CheckPincodeRefusal(sh, sh, []string{"Please confirm the new address. Reply YES."}, []string{"ADDRESS_CONFIRM"})
	assert.False(t, r.OK)
}
