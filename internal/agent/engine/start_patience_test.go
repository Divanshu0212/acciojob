package engine_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// The TMS goes down in bursts. A conversation that cannot start is lost for
// good, so the start keeps reading the NDR for as long as a turn may take.
func TestStartOutlastsATMSOutage(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonFutureDeliveryRequested, "en")
	burst := make([]tmsfake.FaultKind, 12) // more than two full retry rounds
	for i := range burst {
		burst[i] = tmsfake.Fault500
	}
	h.Fake.Chaos().Enqueue(burst...)

	id, opener := h.Start(n.AWB)
	require.Len(t, opener, 1)
	h.Send(id, "tomorrow evening please")
	h.Send(id, "yes")
	require.Equal(t, 1, h.Fake.CountEvents(n.AWB, "REATTEMPT_SCHEDULED"))
}
