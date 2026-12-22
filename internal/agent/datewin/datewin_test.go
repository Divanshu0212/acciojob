package datewin

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/clock"
)

// Calendar used below (December 2026): Mon 21, Tue 22, Wed 23, Thu 24,
// Fri 25, Sat 26, Sun 27, Mon 28, Tue 29.

func ist(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, clock.IST)
}

func day(d int) time.Time { return ist(2026, time.December, d, 0, 0) }

func off(n int) nlu.DateExpr { return nlu.DateExpr{Offset: &n, Raw: "test"} }

func wd(w time.Weekday) nlu.DateExpr { return nlu.DateExpr{Weekday: &w, Raw: w.String()} }

func TestResolve(t *testing.T) {
	cases := []struct {
		name string
		expr nlu.DateExpr
		now  time.Time
		want time.Time
	}{
		{"today", off(0), ist(2026, 12, 22, 10, 0), day(22)},
		{"kal = tomorrow", off(1), ist(2026, 12, 22, 10, 0), day(23)},
		{"parso = day after tomorrow", off(2), ist(2026, 12, 22, 10, 0), day(24)},
		{"kal at 00:30 IST is the next calendar day", off(1), ist(2026, 12, 23, 0, 30), day(24)},
		{"kal at 23:59 IST", off(1), ist(2026, 12, 22, 23, 59), day(23)},
		{"UTC evening is already the next IST day", off(1), time.Date(2026, 12, 21, 19, 0, 0, 0, time.UTC), day(23)},
		{"UTC 18:29 is still the same IST day", off(0), time.Date(2026, 12, 21, 18, 29, 0, 0, time.UTC), day(21)},
		{"UTC 18:30 is IST midnight", off(0), time.Date(2026, 12, 21, 18, 30, 0, 0, time.UTC), day(22)},
		{"Saturday + day after tomorrow = Monday (calendar days)", off(2), ist(2026, 12, 26, 11, 0), day(28)},
		{"Friday + day after tomorrow = Sunday (validator objects)", off(2), ist(2026, 12, 25, 11, 0), day(27)},
		{"month rollover", off(3), ist(2026, 12, 30, 9, 0), ist(2027, 1, 2, 0, 0)},
		{"Monday on a Tuesday = next Monday", wd(time.Monday), ist(2026, 12, 22, 10, 0), day(28)},
		{"Tuesday on a Tuesday = today", wd(time.Tuesday), ist(2026, 12, 22, 10, 0), day(22)},
		{"Wednesday on a Tuesday = tomorrow", wd(time.Wednesday), ist(2026, 12, 22, 10, 0), day(23)},
		{"Sunday on a Tuesday", wd(time.Sunday), ist(2026, 12, 22, 10, 0), day(27)},
		{"weekday uses IST day", wd(time.Wednesday), time.Date(2026, 12, 22, 19, 0, 0, 0, time.UTC), day(23)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Resolve(c.expr, c.now)
			require.NoError(t, err)
			assert.True(t, got.Equal(c.want), "got %s want %s", got, c.want)
			assert.Equal(t, clock.IST.String(), got.Location().String())
		})
	}
	_, err := Resolve(nlu.DateExpr{Raw: "?"}, ist(2026, 12, 22, 10, 0))
	assert.ErrorIs(t, err, ErrNoDate)
}

func offsets(opts []Option) []int {
	out := make([]int, 0, len(opts))
	for _, o := range opts {
		out = append(out, o.Offset)
	}
	return out
}

func TestValidate(t *testing.T) {
	r := DefaultRules()
	tue10 := ist(2026, 12, 22, 10, 0)
	cases := []struct {
		name     string
		date     time.Time
		slot     string
		now      time.Time
		kind     ProblemKind // "" = ok
		suggests []int       // expected suggestion offsets (nil = don't check)
	}{
		{"tomorrow evening ok", day(23), nlu.SlotEvening, tue10, "", nil},
		{"today afternoon ok at 10:00", day(22), nlu.SlotAfternoon, tue10, "", nil},
		{"last day of window ok", day(25), nlu.SlotMorning, tue10, "", nil},
		{"day only ok", day(24), "", tue10, "", nil},
		{"yesterday", day(21), nlu.SlotMorning, tue10, ProblemBeforeToday, []int{0, 1, 2}},
		{"4 days out", day(26), nlu.SlotMorning, tue10, ProblemBeyondWindow, []int{3, 2, 1}},
		{"next week", day(29), "", tue10, ProblemBeyondWindow, []int{3, 2, 1}},
		{"sunday inside window", day(27), nlu.SlotMorning, ist(2026, 12, 25, 11, 0), ProblemSunday, []int{1, 3, 0}},
		{"saturday + tomorrow = sunday", day(27), nlu.SlotEvening, ist(2026, 12, 26, 9, 0), ProblemSunday, []int{0, 2, 3}},
		{"night slot", day(23), nlu.SlotUnsupported, tue10, ProblemSlotUnsupported, []int{1, 0, 2}},
		{"unknown slot string", day(23), "midnight", tue10, ProblemSlotUnsupported, nil},
		{"morning at 11:59 ok", day(22), nlu.SlotMorning, ist(2026, 12, 22, 11, 59), "", nil},
		{"morning at 12:00 passed", day(22), nlu.SlotMorning, ist(2026, 12, 22, 12, 0), ProblemSlotPassed, []int{0, 1, 2}},
		{"afternoon at 16:00 passed", day(22), nlu.SlotAfternoon, ist(2026, 12, 22, 16, 0), ProblemSlotPassed, []int{0, 1, 2}},
		{"evening at 19:59 ok", day(22), nlu.SlotEvening, ist(2026, 12, 22, 19, 59), "", nil},
		{"evening at 20:00 passed, today not offered", day(22), nlu.SlotEvening, ist(2026, 12, 22, 20, 0), ProblemSlotPassed, []int{1, 2, 3}},
		{"today with no slot left", day(22), "", ist(2026, 12, 22, 21, 0), ProblemSlotPassed, []int{1, 2, 3}},
		{"UTC now: 2026-12-21T19:00Z is 22nd IST, so 21st is past", day(21), nlu.SlotMorning, time.Date(2026, 12, 21, 19, 0, 0, 0, time.UTC), ProblemBeforeToday, nil},
		{"UTC now: early IST morning, today morning open", day(22), nlu.SlotMorning, time.Date(2026, 12, 21, 19, 0, 0, 0, time.UTC), "", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := Validate(c.date, c.slot, c.now, r)
			if c.kind == "" {
				assert.Nil(t, p)
				return
			}
			require.NotNil(t, p)
			assert.Equal(t, c.kind, p.Kind)
			assert.LessOrEqual(t, len(p.Suggestions), 3)
			for _, s := range p.Suggestions {
				assert.NotEqual(t, time.Sunday, s.Date.Weekday(), "never suggest Sunday")
				assert.NotEmpty(t, s.Slots)
				assert.LessOrEqual(t, s.Offset, r.MaxDays)
			}
			if c.suggests != nil {
				assert.Equal(t, c.suggests, offsets(p.Suggestions))
			}
			assert.Contains(t, p.Error(), string(c.kind))
		})
	}
}

func TestValidateSlotPassedOffersRemainingSlotsToday(t *testing.T) {
	p := Validate(day(22), nlu.SlotMorning, ist(2026, 12, 22, 13, 0), DefaultRules())
	require.NotNil(t, p)
	require.Equal(t, ProblemSlotPassed, p.Kind)
	assert.Equal(t, 0, p.Suggestions[0].Offset)
	assert.Equal(t, []string{nlu.SlotAfternoon, nlu.SlotEvening}, p.Suggestions[0].Slots)
	assert.Equal(t, Slots, p.Suggestions[1].Slots)
}

func TestPropose(t *testing.T) {
	def := DefaultRules()
	short := Rules{MaxDays: 1}
	cases := []struct {
		name string
		date time.Time
		slot string
		now  time.Time
		r    Rules
		want Choice // zero Date = no single alternative
	}{
		{"friday, day after tomorrow", day(27), nlu.SlotEvening, ist(2026, 12, 25, 10, 30), def, Choice{day(28), nlu.SlotEvening}},
		{"saturday, tomorrow", day(27), nlu.SlotMorning, ist(2026, 12, 26, 21, 30), def, Choice{day(28), nlu.SlotMorning}},
		{"sunday itself", day(27), "", ist(2026, 12, 27, 10, 30), def, Choice{day(28), ""}},
		{"sunday is the last window day: the day before", day(27), nlu.SlotMorning, ist(2026, 12, 24, 10, 0), def, Choice{day(26), nlu.SlotMorning}},
		{"sunday, only today left and its slot is open", day(27), nlu.SlotEvening, ist(2026, 12, 26, 10, 0), short, Choice{day(26), nlu.SlotEvening}},
		{"sunday, only today left and its slot is over", day(27), nlu.SlotMorning, ist(2026, 12, 26, 13, 0), short, Choice{}},
		{"beyond the window: the last day", day(29), nlu.SlotAfternoon, ist(2026, 12, 22, 10, 0), def, Choice{day(25), nlu.SlotAfternoon}},
		{"beyond the window, last day is a sunday", day(31), "", ist(2026, 12, 24, 10, 0), def, Choice{day(26), ""}},
		{"before today: the earliest day", day(21), nlu.SlotEvening, ist(2026, 12, 22, 10, 0), def, Choice{day(22), nlu.SlotEvening}},
		{"before today, slot over today", day(21), nlu.SlotMorning, ist(2026, 12, 22, 13, 0), def, Choice{day(23), nlu.SlotMorning}},
		{"morning is over: afternoon today", day(22), nlu.SlotMorning, ist(2026, 12, 22, 12, 0), def, Choice{day(22), nlu.SlotAfternoon}},
		{"morning and afternoon are over: evening today", day(22), nlu.SlotMorning, ist(2026, 12, 22, 17, 0), def, Choice{day(22), nlu.SlotEvening}},
		{"evening is over: evening tomorrow", day(22), nlu.SlotEvening, ist(2026, 12, 22, 21, 30), def, Choice{day(23), nlu.SlotEvening}},
		{"saturday evening is over: monday evening", day(26), nlu.SlotEvening, ist(2026, 12, 26, 21, 30), def, Choice{day(28), nlu.SlotEvening}},
		{"today is over, no slot named", day(22), "", ist(2026, 12, 22, 21, 30), def, Choice{day(23), ""}},
		{"nothing left in the window", day(26), nlu.SlotEvening, ist(2026, 12, 26, 21, 30), short, Choice{}},
		{"unsupported slot", day(23), nlu.SlotUnsupported, ist(2026, 12, 22, 10, 0), def, Choice{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := Validate(c.date, c.slot, c.now, c.r)
			require.NotNil(t, p)
			got, ok := c.r.Propose(p, c.now)
			assert.Equal(t, !c.want.Date.IsZero(), ok)
			assert.True(t, c.want.Date.Equal(got.Date), "got %s", got.Date)
			assert.Equal(t, c.want.Slot, got.Slot)
		})
	}
}

// Whatever the customer asks for, whenever they ask, the default rules have
// exactly one alternative to an unbookable day or slot, and it is bookable.
func TestProposeAlwaysBookable(t *testing.T) {
	r := DefaultRules()
	for hour := range 24 * 7 {
		now := ist(2026, 12, 21, 0, 30).Add(time.Duration(hour) * time.Hour)
		for off := -2; off <= 10; off++ {
			for _, slot := range append([]string{""}, Slots...) {
				p := Validate(AddDays(Today(now), off), slot, now, r)
				if p == nil {
					continue
				}
				c, ok := r.Propose(p, now)
				if !assert.True(t, ok, "%s %+d %q", now, off, slot) {
					continue
				}
				assert.Nil(t, Validate(c.Date, c.Slot, now, r), "%s %+d %q: proposed %v", now, off, slot, c)
				if p.Kind != ProblemSlotPassed {
					assert.Equal(t, slot, c.Slot, "the slot is kept")
				}
			}
		}
	}
}

func TestValidDays(t *testing.T) {
	cases := []struct {
		name string
		now  time.Time
		n    int
		want []int
	}{
		{"tuesday morning", ist(2026, 12, 22, 10, 0), 3, []int{0, 1, 2, 3}},
		{"tuesday after evening cut-off", ist(2026, 12, 22, 20, 30), 3, []int{1, 2, 3}},
		{"saturday skips sunday", ist(2026, 12, 26, 10, 0), 3, []int{0, 2, 3}},
		{"saturday night", ist(2026, 12, 26, 22, 0), 3, []int{2, 3}},
		{"sunday itself", ist(2026, 12, 27, 10, 0), 3, []int{1, 2, 3}},
		{"window of 1", ist(2026, 12, 22, 10, 0), 1, []int{0, 1}},
		{"UTC late evening = IST next morning", time.Date(2026, 12, 25, 20, 0, 0, 0, time.UTC), 3, []int{0, 2, 3}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ValidDays(c.now, c.n)
			assert.Equal(t, c.want, offsets(got))
			for _, o := range got {
				assert.Equal(t, o.Date.Weekday(), o.Weekday)
				assert.True(t, o.Date.Equal(AddDays(Today(c.now), o.Offset)))
			}
		})
	}
	// partial today: only the slots still open
	got := ValidDays(ist(2026, 12, 22, 14, 0), 3)
	assert.Equal(t, []string{nlu.SlotAfternoon, nlu.SlotEvening}, got[0].Slots)
}

func TestCustomRules(t *testing.T) {
	r := Rules{MaxDays: 5, SlotCutoff: map[string]time.Duration{
		nlu.SlotMorning: 10 * time.Hour, nlu.SlotAfternoon: 14 * time.Hour, nlu.SlotEvening: 18 * time.Hour,
	}}
	now := ist(2026, 12, 22, 10, 30)
	assert.Nil(t, Validate(day(26), nlu.SlotMorning, now, r), "5-day window allows Saturday")
	p := Validate(day(22), nlu.SlotMorning, now, r)
	require.NotNil(t, p)
	assert.Equal(t, ProblemSlotPassed, p.Kind)
	assert.Nil(t, Validate(day(22), nlu.SlotAfternoon, now, r))
	assert.Equal(t, []int{0, 1, 2, 3, 4}, offsets(r.ValidDays(now)), "Sunday (offset 5) excluded")
	// missing cut-off entries fall back to defaults; MaxDays<=0 means default
	r2 := Rules{}
	assert.Nil(t, Validate(day(22), nlu.SlotEvening, ist(2026, 12, 22, 19, 0), r2))
	assert.NotNil(t, Validate(day(26), nlu.SlotEvening, ist(2026, 12, 22, 19, 0), r2))
}

func TestDaysBetween(t *testing.T) {
	assert.Equal(t, 0, DaysBetween(ist(2026, 12, 22, 0, 0), ist(2026, 12, 22, 23, 59)))
	assert.Equal(t, 1, DaysBetween(ist(2026, 12, 22, 23, 59), ist(2026, 12, 23, 0, 0)))
	assert.Equal(t, -1, DaysBetween(day(23), day(22)))
	assert.Equal(t, 10, DaysBetween(day(28), ist(2027, 1, 7, 5, 0)))
	assert.Equal(t, 1, DaysBetween(time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC), time.Date(2026, 12, 21, 19, 0, 0, 0, time.UTC)))
}

// End to end with the NLU: what the engine does with a parsed message.
func TestWithNLU(t *testing.T) {
	r := DefaultRules()
	cases := []struct {
		msg  string
		now  time.Time
		want time.Time
		slot string
		kind ProblemKind
	}{
		{"parso subah aa jao", ist(2026, 12, 22, 10, 0), day(24), nlu.SlotMorning, ""},
		{"कल शाम को भेज दीजिए", ist(2026, 12, 23, 0, 30), day(24), nlu.SlotEvening, ""},
		{"நாளை மறுநாள் மாலை வாருங்கள்", ist(2026, 12, 22, 10, 0), day(24), nlu.SlotEvening, ""},
		{"Deliver day after tomorrow in the evening", ist(2026, 12, 25, 10, 0), day(27), nlu.SlotEvening, ProblemSunday},
		{"kal raat ko aana", ist(2026, 12, 22, 10, 0), day(23), nlu.SlotUnsupported, ProblemSlotUnsupported},
		{"next week please, morning", ist(2026, 12, 22, 10, 0), day(29), nlu.SlotMorning, ProblemBeyondWindow},
		{"aaj subah", ist(2026, 12, 22, 12, 30), day(22), nlu.SlotMorning, ProblemSlotPassed},
		{"Monday evening", ist(2026, 12, 26, 10, 0), day(28), nlu.SlotEvening, ""},
	}
	for _, c := range cases {
		t.Run(c.msg, func(t *testing.T) {
			res := nlu.Parse(c.msg, nlu.Context{Expected: nlu.ExpectDateSlot})
			require.NotNil(t, res.Date, res.Reasons)
			require.NotNil(t, res.Slot, res.Reasons)
			d, err := Resolve(*res.Date, c.now)
			require.NoError(t, err)
			assert.True(t, d.Equal(c.want), "got %s want %s", d, c.want)
			assert.Equal(t, c.slot, *res.Slot)
			p := Validate(d, *res.Slot, c.now, r)
			if c.kind == "" {
				assert.Nil(t, p)
			} else {
				require.NotNil(t, p)
				assert.Equal(t, c.kind, p.Kind)
			}
		})
	}
}
