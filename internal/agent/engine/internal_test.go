package engine

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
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
