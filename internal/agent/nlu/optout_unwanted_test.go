package nlu_test

// "I don't want messages" refuses the messages, not the order. It is an
// opt-out only when a message word is what is not wanted.

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func TestUnwantedMessagesAreAnOptOut(t *testing.T) {
	for _, text := range []string{
		"I don't want messages",
		"dont want any more texts from you people",
		"i do not want to receive these sms",
		"I don't need your WhatsApp messages",
		"not interested in getting messages",
		"mujhe message nahi chahiye",
		"aapke msgs nhi chaiye mujhe",
		"sms ki zarurat nahi hai",
		"मुझे मैसेज नहीं चाहिए",
		"आपके संदेश नहीं चाहिए",
		"मैसेज की ज़रूरत नहीं है",
		"எனக்கு மெசேஜ் வேண்டாம்",
		"உங்க மெசேஜ் எல்லாம் தேவையில்லை",
		"unga msg theva illa",
	} {
		for _, ctx := range []nlu.Context{nr, adr, ref, pay} {
			r := nlu.Parse(text, ctx)
			assert.Equal(t, nlu.IntentStop, r.Top(), "%q in %s: %v", text, ctx.ReasonCode, r.Reasons)
			assert.True(t, r.Flags.Stop, "%q in %s", text, ctx.ReasonCode)
		}
	}
}

func TestUnwantedOrderIsNotAnOptOut(t *testing.T) {
	for _, text := range []string{
		"got your message, I don't want it",
		"saw the msg dont want the parcel",
		"I don't want this order, text me when it is cancelled",
		"message dekha, nahi chahiye",
		"message mila tha par order nahi chahiye",
		"मैसेज देखा, ऑर्डर नहीं चाहिए",
		"மெசேஜ் பார்த்தேன், ஆர்டர் வேண்டாம்",
		"message paathen, order vendaam",
	} {
		r := nlu.Parse(text, ref)
		assert.False(t, r.Flags.Stop, "%q: %v", text, r.Reasons)
		assert.Equal(t, nlu.IntentRefuseDontWant, r.Top(), "%q: %v", text, r.Reasons)
	}
	for _, text := range []string{"no need to message before coming, just deliver tomorrow evening", "I don't want to miss your message, come tomorrow morning"} {
		assert.False(t, nlu.Parse(text, nr).Flags.Stop, text)
	}
}
