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
	assert.Contains(t, titles, "Check night attempts in 560001 (Bengaluru)")
	assert.Contains(t, titles, "Ask for a landmark at checkout in Pune")
	assert.Contains(t, titles, "Nudge prepaid for orders over ₹1200")
	assert.Contains(t, titles, "Raise disputed attempts with the courier")
	// highest impact first: prepaid (8 × 175)
	assert.Equal(t, "Nudge prepaid for orders over ₹1200", r[0].Title)
	assert.InDelta(t, 1400, *r[0].ImpactINR, 0.01)
	assert.EqualValues(t, 8, r[0].Shipments, "the figure is shipments × RTO cost, and both are shown")
}

// A card must not put a price on a problem nobody reported.
func TestRecommendNoDisputesNoMoney(t *testing.T) {
	r := Recommend(Data{RTOCost: 175, Ghost: Ghost{
		ByHour:    []store.GhostHour{{Hour: 23, NDRs: 6}},
		ByPincode: []store.GhostPincode{{Pincode: "560001", City: "Bengaluru", NDRs: 6, NightShare: 1}},
	}})
	require.Len(t, r, 1)
	assert.Nil(t, r[0].ImpactINR)
	assert.Contains(t, r[0].Detail, "nobody has confirmed or disputed")
}

func TestGhostFindingSaysOnlyWhatTheDataShows(t *testing.T) {
	day := func(ndrs, replied, disputed int64) store.GhostHour {
		return store.GhostHour{Hour: 14, NDRs: ndrs, Replied: replied, Disputed: disputed}
	}
	night := func(ndrs, replied, disputed int64) store.GhostHour {
		return store.GhostHour{Hour: 2, NDRs: ndrs, Replied: replied, Disputed: disputed}
	}
	const more, less, chance = "more often", "less often", "within chance"
	for name, c := range map[string]struct {
		hours     []store.GhostHour
		want, not []string
	}{
		"no data":               {nil, []string{"No customer has replied yet"}, []string{more, less, "%"}},
		"nobody replied":        {[]store.GhostHour{day(500, 0, 0), night(400, 0, 0)}, []string{"No customer has replied yet"}, []string{more, "No disputes"}},
		"no disputes":           {[]store.GhostHour{day(500, 7, 0), night(400, 1, 0)}, []string{"No disputes yet", "8 customers replied"}, []string{more, less, "%"}},
		"small sample":          {[]store.GhostHour{day(500, 40, 2), night(400, 5, 5)}, []string{"7 of 45", "Too few"}, []string{more, less}},
		"night is worse":        {[]store.GhostHour{day(500, 100, 5), night(400, 60, 24)}, []string{more, "40% (24 of 60)", "5% (5 of 100)"}, []string{less, chance}},
		"night is better":       {[]store.GhostHour{day(500, 100, 40), night(400, 60, 3)}, []string{less}, []string{more, chance}},
		"no real difference":    {[]store.GhostHour{day(500, 100, 10), night(400, 60, 7)}, []string{chance, "17 of 160"}, []string{more, less}},
		"everybody disputed":    {[]store.GhostHour{day(50, 30, 30), night(50, 30, 30)}, []string{chance}, []string{more, less}},
		"22:00 and 05:00 count": {[]store.GhostHour{{Hour: 22, Replied: 30, Disputed: 20}, {Hour: 5, Replied: 30, Disputed: 20}, {Hour: 6, Replied: 60, Disputed: 2}}, []string{more, "40 of 60", "2 of 60"}, nil},
	} {
		got := GhostFinding(c.hours)
		for _, w := range c.want {
			assert.Contains(t, got, w, name)
		}
		for _, n := range c.not {
			assert.NotContains(t, got, n, name)
		}
	}
}
