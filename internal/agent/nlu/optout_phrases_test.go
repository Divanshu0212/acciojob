package nlu_test

// Opt-out by structure: a stop-type verb with a message noun in the same
// sentence (either order), or a negative imperative of a send/contact verb
// next to a message noun, in any script/case. Insults keep abuse; a "stop"
// that is a noun ("bus stop") or an opt-out next to a delivery request is
// not an exact STOP. Phrasings are new.

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func TestOptOutPhrasings(t *testing.T) {
	ctxs := []nlu.Context{nr, adr, ref, pay}
	for _, text := range []string{
		"pls stop sending me texts",
		"quit texting me",
		"do not text me anymore",
		"dont ever message this number",
		"no more messages please",
		"enough of these sms",
		"stop contacting me",
		"Stop!!",
		"STOP STOP",
		"msg mat karo ab",
		"sms bhejna band kar do",
		"ab message band kijiye",
		"mujhe call mat karo",
		"मुझे संदेश न भेजें",
		"कृपया मैसेज करना बंद कीजिए",
		"ये मेसेज रोक दीजिए",
		"எனக்கு மெசேஜ் பண்ணாதீங்க",
		"இந்த மெசேஜ்களை நிறுத்துங்க",
		"ஸ்டாப் பண்ணுங்க",
		"msg anupatheenga inime",
	} {
		for _, ctx := range ctxs {
			r := nlu.Parse(text, ctx)
			assert.True(t, r.Flags.Stop, "%q (%s) must opt out: %v", text, ctx.Expected, r.Reasons)
			assert.Equal(t, nlu.IntentStop, r.Top(), "%q", text)
			assert.True(t, r.Confident, "%q", text)
		}
	}
}

func TestOptOutBoundaries(t *testing.T) {
	// insults: abuse wins
	for _, text := range []string{"stop wasting my time idiots", "stop calling me a fool", "stop calling me stupid"} {
		r := nlu.Parse(text, nr)
		assert.Equal(t, nlu.IntentAbuse, r.Top(), "%q: %v", text, r.Reasons)
		assert.False(t, r.Flags.Stop, "%q", text)
	}
	// a whole-message STOP that also insults keeps both signals (as "STOP you idiots")
	r0 := nlu.Parse("stop texting me you morons", nr)
	assert.True(t, r0.Flags.Abuse && r0.Flags.Stop, r0.Reasons)
	// "stop calling me" with no insult is an opt-out
	assert.True(t, nlu.Parse("please stop calling me", nr).Flags.Stop)

	// not opt-outs
	notStop := []struct {
		text string
		ctx  nlu.Context
	}{
		{"near the bus stop, call me when you come, flat 5 Green Park 560076", adr},
		{"don't call, deliver tomorrow evening", nr},
		{"I didn't get any message from the courier", nr},
		{"koi message nahi aaya", nr},
		{"phone band tha, call nahi utha paya", nr},
		{"stop the delivery, I don't want it", ref},
		{"message me before coming tomorrow evening", nr},
	}
	for _, c := range notStop {
		r := nlu.Parse(c.text, c.ctx)
		assert.False(t, r.Flags.Stop, "%q must not opt out: %v", c.text, r.Reasons)
		assert.NotEqual(t, nlu.IntentStop, r.Top(), "%q", c.text)
	}
	r := nlu.Parse("don't call, deliver tomorrow evening", nr)
	assert.Equal(t, nlu.IntentReschedule, r.Top())
}
