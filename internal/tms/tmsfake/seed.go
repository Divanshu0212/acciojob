package tmsfake

import (
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Small synthetic generator. Deliberately NOT read from data/pilot: names
// and phones here are fake and obviously so.
var (
	seedBrands  = []string{"Wakefit", "Plum", "boAt", "Sugar Cosmetics", "Mamaearth", "Bewakoof", "Lenskart", "Snitch"}
	seedFirst   = []string{"Aarav", "Diya", "Kabir", "Meera", "Rohan", "Ananya", "Vikram", "Lakshmi", "Arjun", "Fatima"}
	seedLast    = []string{"Testwala", "Sampleson", "Fakeshetty", "Mockrao", "Demoji"}
	seedStreets = []string{"MG Road", "Civil Lines", "Gandhi Nagar", "Anna Salai", "Sector 12", "Park Street", "Indiranagar 2nd Stage"}
	seedItems   = []struct{ sku, name string }{{"SKU1001", "Kurta"}, {"SKU1002", "Trimmer"}, {"SKU1003", "Earbuds"}, {"SKU1004", "Face Wash"}, {"SKU1005", "Mattress"}}
	seedLangs   = []*string{nil, nil, ptr("hi"), ptr("ta"), ptr("en")}
	seedCODs    = []int{299, 399, 499, 649, 749, 999, 1299, 2499}
	// The 10 pilot pincode prefixes, with their cities.
	seedPlaces = []struct{ prefix, city string }{
		{"500", "Hyderabad"}, {"110", "Delhi"}, {"560", "Bengaluru"}, {"411", "Pune"}, {"226", "Lucknow"},
		{"800", "Patna"}, {"400", "Mumbai"}, {"600", "Chennai"}, {"641", "Coimbatore"}, {"302", "Jaipur"},
	}
	seedRemarks = map[string]string{
		tms.ReasonCustomerNotReachable:    "Phone switched off, no answer at door",
		tms.ReasonAddressIssue:            "Address incomplete, could not locate",
		tms.ReasonFutureDeliveryRequested: "Customer asked to deliver later",
		tms.ReasonCustomerRefused:         "Customer refused to accept",
		tms.ReasonCODNotReady:             "Customer did not have cash ready",
	}
)

func ptr[T any](v T) *T { return &v }

func pick[T any](r *rand.Rand, xs []T) T { return xs[r.IntN(len(xs))] }

// generate builds n NDRs for a tenant whose AWB/NDR prefix is hex4.
func generate(r *rand.Rand, hex4 string, n int, now time.Time) []tms.NDR {
	out := make([]tms.NDR, n)
	for i := range out {
		reason := pick(r, tms.ReasonCodes)
		place := pick(r, seedPlaces)
		it := pick(r, seedItems)
		out[i] = tms.NDR{
			NDRID:         fmt.Sprintf("NDR%s%05d", hex4, i+1),
			AWB:           fmt.Sprintf("DLV%s%d", hex4, 100000+i),
			Brand:         pick(r, seedBrands),
			ReasonCode:    reason,
			CourierRemark: seedRemarks[reason],
			AttemptNo:     1 + r.IntN(3),
			AttemptedAt:   now.Add(-time.Duration(24+r.IntN(72)) * time.Hour).Add(-time.Duration(r.IntN(3600)) * time.Second).UTC().Truncate(time.Millisecond),
			PaymentMode:   tms.PaymentCOD,
			CODAmount:     pick(r, seedCODs),
			Customer: tms.Customer{
				Name:              pick(r, seedFirst) + " " + pick(r, seedLast),
				Phone:             fmt.Sprintf("90000%05d", r.IntN(100000)),
				PreferredLanguage: pick(r, seedLangs),
			},
			Address: tms.Address{
				Line1:   fmt.Sprintf("%d, %s", 1+r.IntN(400), pick(r, seedStreets)),
				City:    place.city,
				Pincode: fmt.Sprintf("%s%03d", place.prefix, 1+r.IntN(99)),
			},
			Items: []tms.Item{{SKU: it.sku, Name: it.name, Qty: 1}},
		}
	}
	return out
}
