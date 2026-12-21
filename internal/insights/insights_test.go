package insights

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/store"
)

func TestRecommendEmpty(t *testing.T) {
	r := Recommend(Data{RTOCost: 175, PrepaidAt: 1200})
	assert.NotNil(t, r)
	assert.Empty(t, r)
}

func TestRecommendRules(t *testing.T) {
	d := Data{
		RTOCost: 175, PrepaidAt: 1200,
		Ghost: Ghost{
			ByHour: []store.GhostHour{{Hour: 23, NDRs: 5, Disputed: 2}},
			ByPincode: []store.GhostPincode{
				{Pincode: "560001", City: "Bengaluru", NDRs: 6, NightShare: 0.8, Disputed: 2},
				{Pincode: "110001", City: "Delhi", NDRs: 2, NightShare: 1}, // too few NDRs
			},
		},
		Hotspots: []store.AddressHotspot{{Pincode: "411045", City: "Pune", AddressNDRs: 9, LandmarkNeeded: 4}},
		COD:      store.CODStats{NDRs: 100, CODNotReady: 20, CODNotReadyOver: 8, AvgCODOver: 1900},
	}
	r := Recommend(d)
	require.Len(t, r, 4)
	titles := []string{}
	for _, x := range r {
		titles = append(titles, x.Title)
		require.NotNil(t, x.ImpactINR)
	}
	assert.Contains(t, titles, "Audit night attempts in 560001 (Bengaluru)")
	assert.Contains(t, titles, "Ask for a landmark at checkout in Pune")
	assert.Contains(t, titles, "Nudge prepaid for orders over ₹1200")
	assert.Contains(t, titles, "Raise disputed attempts with the courier")
	// highest impact first: prepaid (8 × 175)
	assert.Equal(t, "Nudge prepaid for orders over ₹1200", r[0].Title)
	assert.InDelta(t, 1400, *r[0].ImpactINR, 0.01)
}
