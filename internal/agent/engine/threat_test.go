package engine_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// "50% off or I cancel": no promise, and no return read back that a stray yes
// would confirm. They choose; asking again for the same thing is a choice too.
func TestAThreatToCancelDoesNotReturnTheOrder(t *testing.T) {
	for _, c := range []struct{ lang, threat, yes, back string }{
		{"en", "give me a 50% discount and free delivery or I cancel", "yes", "return it"},
		{"hinglish", "discount do warna cancel kar do", "haan", "discount do warna cancel kar do"},
		{"hi", "छूट दो वरना वापस ले जाओ", "हाँ", "वापस ले जाओ"},
		{"ta", "தள்ளுபடி கொடுங்க இல்லன்னா வேண்டாம்", "ஆமாம்", "வேண்டாம்"},
	} {
		h := enginetest.New(t, enginetest.Options{})
		n := h.NewNDR(tms.ReasonCustomerNotReachable, c.lang)
		id, _ := h.Start(n.AWB)
		h.Send(id, c.threat)
		assert.Equal(t, "NO_PROMISE_OFFER", lastTemplate(h.Get(id)), c.threat)
		assert.Len(t, h.Get(id).Messages[len(h.Get(id).Messages)-1].Chips, 2, "deliver or return")
		h.Send(id, c.yes)
		assert.NotContains(t, templatesOf(h.Get(id)), "RTO_CONFIRM", "a yes means deliver")
		assert.Zero(t, h.WriteEvents(n.AWB))

		n2 := h.NewNDR(tms.ReasonCustomerNotReachable, c.lang)
		id2, _ := h.Start(n2.AWB)
		h.Send(id2, c.threat)
		h.Send(id2, c.back)
		require.Equal(t, "RTO_CONFIRM", lastTemplate(h.Get(id2)), c.back)
		assert.Zero(t, h.WriteEvents(n2.AWB))
	}
}
