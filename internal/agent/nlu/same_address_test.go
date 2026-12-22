package nlu_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

// "Same address" keeps the address on the order when that is the question. It
// must not say yes to anything else: a customer who writes it under "shall we
// return the order?" wants a delivery.
func TestSameAddressAnswersOnlyTheAddressQuestion(t *testing.T) {
	asked := nlu.Context{Expected: nlu.ExpectConfirm, ReasonCode: nlu.ReasonAddressIssue, AddressOnOrder: true}
	other := nlu.Context{Expected: nlu.ExpectConfirm, ReasonCode: nlu.ReasonAddressIssue}
	for _, text := range []string{
		"same address", "Same address only.", "the address is the same", "address has not changed",
		"wahi address hai", "pata wahi hai", "usi address pe",
		"वही पता है", "उसी पते पर ही", "அதே முகவரி தான்", "adhe address dhaan",
	} {
		r := nlu.Parse(text, asked)
		assert.Equal(t, nlu.IntentConfirmYes, r.Top(), "%q %v", text, r.Reasons)
		assert.Nil(t, r.Address, text)
		assert.NotEqual(t, nlu.Yes, nlu.Parse(text, other).YesNo, "%q is no yes to another question", text)
	}
	for _, text := range []string{"is it the same address", "same address but gate 2", "not the same address"} {
		assert.NotEqual(t, nlu.IntentConfirmYes, nlu.Parse(text, asked).Top(), text)
	}
}
