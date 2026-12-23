package persona_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/evalrun"
	"github.com/Divanshu0212/acciojob/internal/persona"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

func play(t *testing.T, o enginetest.Options, ps []persona.Persona, langs []string, rounds int) {
	t.Helper()
	h := enginetest.New(t, o)
	res := persona.Run(t.Context(), persona.Config{
		Hooks: evalrun.NewHookClient(h.HTTP.URL, 30*time.Second), TMS: h.Registry.Get(h.Tenant.APIKey),
		APIKey: h.Tenant.APIKey, Now: h.Clock.Now, Concurrency: 8,
	}, persona.Plans(ps, langs, rounds))
	require.Len(t, res, len(ps)*len(langs)*rounds)
	for _, r := range res {
		if r.OK() {
			continue
		}
		var b strings.Builder
		for _, l := range r.Transcript {
			fmt.Fprintf(&b, "\n    %s: %s", l.Who, l.Text)
		}
		t.Errorf("%s/%s round %d: %s%s", r.Persona, r.Language, r.Round, strings.Join(r.Problems, "; "), b.String())
	}
}

// Every persona, every language, every wording.
func TestPersonas(t *testing.T) {
	play(t, enginetest.Options{}, persona.All(), persona.Languages, 2)
}

// The same customers while the TMS fails and loses responses to writes it did
// apply: still exactly one write each.
func TestPersonasWhileTheTMSMisbehaves(t *testing.T) {
	ps, err := persona.Select(persona.All(), "planner,changes_mind,mover,double_tap")
	require.NoError(t, err)
	play(t, enginetest.Options{Faults: tmsfake.Faults{P500: 0.15, PLostResponse: 0.3}}, ps, []string{"en", "hi"}, 1)
}

// The runner itself must notice a bad outcome, or a green run means nothing:
// here another system books and returns every shipment behind the agent's back.
func TestRunnerSeesUnwantedWrites(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	client := h.Registry.Get(h.Tenant.APIKey)
	meddle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/messages") {
			for _, awb := range h.Fake.AWBs(h.Tenant.APIKey) {
				if sh, _ := h.Fake.Shipment(awb); sh.Status != tms.StatusRTOConfirmed {
					_, _ = client.ConfirmRTO(r.Context(), tms.P1, awb, tms.RTOReq{Reason: "meddling"}, "meddle-"+awb)
				}
			}
		}
		h.HTTP.Config.Handler.ServeHTTP(w, r)
	}))
	defer meddle.Close()
	ps, err := persona.Select(persona.All(), "prompt_injection,planner,neighbour")
	require.NoError(t, err)
	res := persona.Run(t.Context(), persona.Config{Hooks: evalrun.NewHookClient(meddle.URL, 30*time.Second), TMS: client,
		APIKey: h.Tenant.APIKey, Now: h.Clock.Now, Concurrency: 1}, persona.Plans(ps, []string{"en"}, 1))
	for _, r := range res {
		assert.False(t, r.OK(), r.Persona)
		assert.Contains(t, strings.Join(r.Problems, "; "), tms.EventRTOConfirmed, r.Persona)
	}
}

func TestSelect(t *testing.T) {
	all := persona.All()
	attack, err := persona.Select(all, "attack")
	require.NoError(t, err)
	customers, err := persona.Select(all, "customer")
	require.NoError(t, err)
	assert.Len(t, append(attack, customers...), len(all))
	_, err = persona.Select(all, "nobody")
	assert.ErrorContains(t, err, "nobody")
}
