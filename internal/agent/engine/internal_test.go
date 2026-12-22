package engine

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/clock"
)

func TestLangHelpers(t *testing.T) {
	assert.Equal(t, "ta", langHintFor("600020"))
	assert.Equal(t, "hi", langHintFor("110016"))
	assert.Equal(t, "hi", langHintFor("226010"))
	assert.Equal(t, "hi", langHintFor("800012"))
	assert.Equal(t, "", langHintFor("400021"))
	assert.Equal(t, "en", replyLang("English"))
	assert.Equal(t, "", replyLang("fr"))

	for _, tc := range []struct {
		text string
		want string
		ok   bool
	}{
		{"STOP", "", false},
		{"ok", "", false},
		{"👍", "", false},
		{"411021", "", false},
		{"Kal shaam ko bhej do", "hinglish", true},
		{"कल शाम", "hi", true},
		{"நாளை மாலை", "ta", true},
		{"band karo", "hinglish", true},
		{"Please come tomorrow evening", "en", true},
	} {
		got, ok := followable(nlu.Parse(tc.text, nlu.Context{Expected: nlu.ExpectDateSlot}))
		assert.Equal(t, tc.ok, ok, tc.text)
		if tc.ok {
			assert.Equal(t, tc.want, got, tc.text)
		}
	}
	assert.Equal(t, "pincode", remarkKind("Pincode mismatch"))
	assert.Equal(t, "house", remarkKind("House number missing"))
	assert.Equal(t, "landmark", remarkKind("Landmark needed"))
	assert.Equal(t, "generic", remarkKind("Phone switched off"))
}

func TestKeyedMutex(t *testing.T) {
	km := newKeyedMutex()
	var inside, maxInside atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := km.lock(context.Background(), "a")
			require.NoError(t, err)
			n := inside.Add(1)
			if n > maxInside.Load() {
				maxInside.Store(n)
			}
			time.Sleep(time.Millisecond)
			inside.Add(-1)
			unlock()
		}()
	}
	wg.Wait()
	assert.Equal(t, int32(1), maxInside.Load())

	unlock, err := km.lock(context.Background(), "b")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = km.lock(ctx, "b")
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	unlock()
	km.mu.Lock()
	assert.Empty(t, km.m, "entries are released")
	km.mu.Unlock()
}

func TestProposalPayload(t *testing.T) {
	p := Proposal{Action: ActionAddressUpdate, Line1: "1, A Road", Pincode: "560001", City: "Bengaluru"}
	assert.Equal(t, "address_update", string(p.Payload().Action()))
	assert.Nil(t, Proposal{Action: "refund"}.Payload())
	s := Slots{Date: "2026-12-23", Proposal: &p, Written: []string{"reattempt"}}
	back := decodeSlots(s.encode())
	assert.Equal(t, s, back)
	assert.Equal(t, "reattempt", back.lastWritten())
}

// Tapping a chip sends its label, so each label must read as what it offers,
// in every language, and must not move the conversation to another language.
func TestChipLabelsParseBack(t *testing.T) {
	want := map[string]nlu.IntentName{"deliver": nlu.IntentWantIt, "return": nlu.IntentRefuseDontWant, "online": nlu.IntentSwitchPrepaid,
		"cash": nlu.IntentCashLater, "yes": nlu.IntentConfirmYes, "human": nlu.IntentHuman}
	for key := range chipText {
		for _, lang := range templates.Languages {
			c := chip(key, lang)
			assert.Equal(t, chipText[key][lang], c.Value, "%s has its own %s chip", lang, key)
			in := nlu.Parse(c.Value, nlu.Context{Expected: nlu.ExpectWantOrReturn, ReasonCode: nlu.ReasonRefused})
			assert.Equal(t, want[key], in.Top(), "%s %s: %v", lang, c.Value, in.Reasons)
			if l, ok := followable(in); ok && l != lang {
				assert.True(t, keepLanguage(lang, true, in, l), "%s chip %q moves the conversation to %s", lang, c.Value, l)
			}
		}
	}
	for _, lang := range templates.Languages {
		day := time.Date(2026, 12, 21, 0, 0, 0, 0, clock.IST)
		var labels []string
		for d := range 7 {
			labels = append(labels, templates.FormatDate(day.AddDate(0, 0, d), lang))
		}
		for _, c := range slotChips(lang, datewin.Slots) {
			labels = append(labels, c.Value, labels[2]+" "+c.Value)
		}
		for _, label := range labels {
			in := nlu.Parse(label, nlu.Context{Expected: nlu.ExpectDateSlot, ReasonCode: nlu.ReasonNotReachable})
			assert.Equal(t, nlu.IntentReschedule, in.Top(), "%s %q: %v", lang, label, in.Reasons)
			if l, ok := followable(in); ok && l != lang {
				assert.True(t, keepLanguage(lang, true, in, l), "%s chip %q moves the conversation to %s", lang, label, l)
			}
		}
	}
}
